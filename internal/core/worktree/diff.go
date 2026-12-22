package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The diff view (SPEC 3.4): what a task's worktree holds against its base,
// read-only, computed with the local git. Tracked changes come from
// `git diff <base>` (the branch's commits plus uncommitted tracked edits);
// untracked, non-ignored files are shown as added — the dependency links
// stay out through info/exclude. A file whose diff passes 5000 lines, or
// once the whole diff passes 2 MiB, is not shown (文件太大); binary files
// are marked, never dumped.

// MaxFileLines bounds one file's diff; MaxTotalBytes the whole diff.
const (
	MaxFileLines  = 5000
	MaxTotalBytes = 2 << 20
)

// FileDiff is one changed file.
type FileDiff struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"` // rename source
	// Status is added, modified, deleted or renamed.
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary,omitempty"`
	TooBig  bool   `json:"tooBig,omitempty"`
	Text    string `json:"text,omitempty"` // the file's unified diff
}

// Diff is the worktree's whole diff against Info.Base.
type Diff struct {
	Files       []FileDiff `json:"files"`
	BaseShort   string     `json:"baseShort"`
	Uncommitted bool       `json:"uncommitted"` // uncommitted tracked edits or untracked files
}

// Diff computes the worktree's diff. A missing worktree folder is a clear
// error, as launching reports it.
func DiffWorktree(info *Info) (*Diff, error) {
	if st, err := os.Stat(info.Path); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("任务的 worktree 文件夹已不存在：%s", info.Path)
	}
	return readDiff(info, func(args ...string) ([]byte, error) { return gitBytes(info.Path, args...) })
}

// DiffLinked reads a task checkout only through its registered repository.
// The task controls the checkout's .git file, including while the reads run.
func DiffLinked(info *Info, repoRoot string) (*Diff, error) {
	if st, err := os.Lstat(info.Path); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("任务的 worktree 文件夹已不存在：%s", info.Path)
	}
	if !isHex(info.Base) {
		return nil, fmt.Errorf("副本基线无效")
	}
	return readDiff(info, func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd, err := checkedGitCommand(ctx, info, repoRoot, args)
		if err != nil {
			return nil, err
		}
		out, err := cmd.Output()
		if err != nil && ctx.Err() != nil {
			return nil, errors.New("读取 Git 改动超时，请重试")
		}
		return out, err
	})
}

func readDiff(info *Info, read func(...string) ([]byte, error)) (*Diff, error) {
	var raw, short, status, names []byte
	var err, shortErr, namesErr, statusErr error
	together(
		func() {
			raw, err = read("diff", "--no-ext-diff", "--no-textconv", "--no-color", "--find-renames", info.Base, "--")
		},
		func() { short, shortErr = read("rev-parse", "--short", info.Base) },
		func() { status, statusErr = read("--no-optional-locks", "status", "--porcelain") },
		func() { names, namesErr = read("ls-files", "--others", "--exclude-standard", "-z") },
	)
	for _, e := range []error{err, namesErr, statusErr} {
		if e != nil {
			return nil, e
		}
	}
	out := &Diff{}
	if shortErr == nil {
		out.BaseShort = strings.TrimSpace(string(short))
	} else {
		out.BaseShort = info.Base
	}
	out.Uncommitted = len(status) != 0
	total := 0
	for _, f := range ParseGitDiff(string(raw)) {
		account(&f, &total)
		out.Files = append(out.Files, f)
	}
	// Untracked, non-ignored files show as added.
	if len(names) != 0 {
		root, err := os.OpenRoot(info.Path)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		for _, name := range strings.Split(string(names), "\x00") {
			if name == "" {
				continue
			}
			f := untrackedDiff(root, name)
			account(&f, &total)
			out.Files = append(out.Files, f)
		}
	}
	return out, nil
}

// account applies the size limits to one file.
func account(f *FileDiff, total *int) {
	if f.Binary {
		f.Text = ""
	}
	*total += len(f.Text)
	if f.Binary {
		return
	}
	if f.Added+f.Removed > MaxFileLines || *total > MaxTotalBytes {
		f.Text = ""
		f.TooBig = true
	}
}

// gitBytes is git without the output trimming, for diffs.
func gitBytes(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", gitArgs(args)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// ParseGitDiff splits a multi-file unified diff into per-file entries.
func ParseGitDiff(raw string) []FileDiff {
	var out []FileDiff
	chunks := strings.Split("\n"+raw, "\ndiff --git ")
	for _, ch := range chunks[1:] {
		ch = strings.TrimSuffix(ch, "\n")
		f := FileDiff{Status: "modified"}
		lines := strings.Split(ch, "\n")
		// The first line is the a/ b/ pair the split dropped.
		head := "diff --git " + lines[0]
		for _, l := range lines {
			switch {
			case strings.HasPrefix(l, "new file mode"):
				f.Status = "added"
			case strings.HasPrefix(l, "deleted file mode"):
				f.Status = "deleted"
			case strings.HasPrefix(l, "rename from "):
				f.Status = "renamed"
				f.OldPath = strings.TrimPrefix(l, "rename from ")
			case strings.HasPrefix(l, "rename to "):
				f.Path = strings.TrimPrefix(l, "rename to ")
			case strings.HasPrefix(l, "Binary files"):
				f.Binary = true
			case strings.HasPrefix(l, "+++ b/"):
				if f.Path == "" {
					f.Path = strings.TrimPrefix(l, "+++ b/")
				}
			case strings.HasPrefix(l, "+++"):
				// +++ /dev/null of a deletion: no path here
			case strings.HasPrefix(l, "---"):
				// the --- header is not a removed line
			case strings.HasPrefix(l, "+"):
				f.Added++
			case strings.HasPrefix(l, "-"):
				f.Removed++
			}
		}
		if f.Path == "" {
			// Binary or a diff without hunks: take the b/ side of the header.
			if parts := strings.Fields(head); len(parts) >= 4 {
				f.Path = strings.TrimPrefix(parts[3], "b/")
			}
		}
		if f.Status == "renamed" && f.OldPath == f.Path {
			f.OldPath = ""
		}
		f.Text = head + "\n" + strings.Join(lines[1:], "\n")
		out = append(out, f)
	}
	return out
}

// untrackedDiff builds the added-file diff of one untracked file itself, so
// it works the same on every platform.
func untrackedDiff(root *os.Root, name string) FileDiff {
	f := FileDiff{Path: name, Status: "added"}
	path := filepath.FromSlash(name)
	st, err := root.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return f
	}
	file, err := root.Open(path)
	if err != nil {
		return f
	}
	defer file.Close()
	if st.Size() > MaxTotalBytes {
		return bigUntracked(f, file)
	}
	raw, err := io.ReadAll(io.LimitReader(file, MaxTotalBytes+1))
	if err != nil {
		return f
	}
	probe := raw
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	for _, b := range probe {
		if b == 0 {
			f.Binary = true
			return f
		}
	}
	text := string(raw)
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(raw) == 0 {
		lines = nil
	}
	f.Added = len(lines)
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", name, name, name, len(lines))
	for _, l := range lines {
		b.WriteString("+" + l + "\n")
	}
	f.Text = strings.TrimSuffix(b.String(), "\n")
	return f
}

// bigUntracked is untrackedDiff for a file past MaxTotalBytes.
func bigUntracked(f FileDiff, file *os.File) FileDiff {
	buf := make([]byte, 64<<10)
	first, last := true, byte('\n')
	for {
		n, err := file.Read(buf)
		if first && n > 0 {
			first = false
			if bytes.IndexByte(buf[:min(n, 8192)], 0) >= 0 {
				f.Binary = true
				return f
			}
		}
		if n > 0 {
			f.Added += bytes.Count(buf[:n], []byte{'\n'})
			last = buf[n-1]
		}
		if err != nil {
			break
		}
	}
	if last != '\n' {
		f.Added++
	}
	f.TooBig = true
	return f
}

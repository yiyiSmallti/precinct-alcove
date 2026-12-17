package worktree

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Viewer holds only the index. DiffWorktree's bounded export format is
// deliberately independent of what a local reader chooses to open.
type Viewer struct {
	Diff
	root, original, base string
}

const maxViewerBytes = 32 << 20

// ErrViewerLarge asks the caller to wait for an explicit load.
var ErrViewerLarge = errors.New("文件较大，请手动加载")

func viewerLimitError(limit int64) error {
	if limit < maxViewerBytes {
		return ErrViewerLarge
	}
	return errors.New("内容超过 32 MiB，无法预览")
}

// gitOutput keeps diagnostics out of file contents, including CRLF warnings.
func gitOutput(dir string, noIndex bool, args ...string) ([]byte, error) {
	return gitOutputLimit(dir, noIndex, maxViewerBytes, args...)
}

func gitOutputLimit(dir string, noIndex bool, limit int64, args ...string) ([]byte, error) {
	cmd := exec.Command("git", gitArgs(args)...)
	cmd.Dir = dir
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var diag bytes.Buffer
	cmd.Stderr = &diag
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(pipe, limit+1))
	pipe.Close()
	err = cmd.Wait()
	if readErr != nil {
		return nil, readErr
	}
	if int64(len(data)) > limit {
		return nil, viewerLimitError(limit)
	}
	if err != nil && !(noIndex && cmd.ProcessState.ExitCode() == 1) {
		return nil, fmt.Errorf("%w：%s", err, strings.TrimSpace(diag.String()))
	}
	return data, nil
}

func OpenViewer(info Info) (*Viewer, error) {
	if st, err := os.Stat(info.Path); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("任务的 worktree 文件夹已不存在：%s", info.Path)
	}
	root, err := git(info.Path, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	base, err := git(root, "rev-parse", "--verify", "--end-of-options", info.Base+"^{commit}")
	if err != nil {
		return nil, err
	}
	v := &Viewer{root: root, base: base}
	var stats, names, status []byte
	var diffErr, namesErr error
	together(func() {
		stats, diffErr = gitOutput(root, false, "diff", "--no-ext-diff", "--no-textconv", "--find-renames", "--raw", "--numstat", "-z", base, "--")
	},
		func() { names, namesErr = gitOutput(root, false, "ls-files", "--others", "--exclude-standard", "-z") },
		func() { status, _ = gitOutput(root, false, "status", "--porcelain", "-z") },
		func() { v.BaseShort, _ = git(root, "rev-parse", "--short", base) })
	if diffErr != nil {
		return nil, diffErr
	}
	if namesErr != nil {
		return nil, namesErr
	}
	v.Uncommitted = len(status) > 0
	v.Files, err = parseViewerIndex(string(stats))
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(string(names), "\x00") {
		if name == "" {
			continue
		}
		f := FileDiff{Path: name, Status: "added"}
		if p, e := viewerPath(root, name); e == nil {
			f = bigUntracked(f, p)
			f.TooBig = false
		}
		v.Files = append(v.Files, f)
	}
	return v, nil
}

// --raw and --numstat -z report paths literally, with a second path
// for renames. Never split a filename on spaces, tabs or newlines.
func parseViewerIndex(data string) ([]FileDiff, error) {
	var files []FileDiff
	parts := strings.Split(data, "\x00")
	invalid := errors.New("无法解析 Git 改动列表")
	for len(parts) > 1 && strings.HasPrefix(parts[0], ":") {
		fields := strings.Fields(parts[0])
		if len(fields) < 5 || len(parts) < 3 {
			return nil, invalid
		}
		f := FileDiff{Path: parts[1], Status: "modified"}
		parts = parts[2:]
		switch fields[4][0] {
		case 'A':
			f.Status = "added"
		case 'D':
			f.Status = "deleted"
		case 'R':
			if len(parts) < 2 {
				return nil, invalid
			}
			f.Status, f.OldPath, f.Path = "renamed", f.Path, parts[0]
			parts = parts[1:]
		}
		files = append(files, f)
	}
	for i := range files {
		if len(parts) < 2 {
			return nil, invalid
		}
		fields := strings.SplitN(parts[0], "\t", 3)
		parts = parts[1:]
		if len(fields) != 3 {
			return nil, invalid
		}
		path := fields[2]
		if path == "" {
			if len(parts) < 3 {
				return nil, invalid
			}
			path, parts = parts[1], parts[2:]
		}
		if files[i].Path != path {
			return nil, invalid
		}
		files[i].Binary = fields[0] == "-"
		files[i].Added, _ = strconv.Atoi(fields[0])
		files[i].Removed, _ = strconv.Atoi(fields[1])
	}
	return files, nil
}

// LayerViewer compares a session mount against its workspace. Keep the
// conflict-first order supplied by the layer manager.
func LayerViewer(original, root string, paths []string) (*Viewer, error) {
	v := &Viewer{original: original, root: root}
	v.BaseShort = "工作区"
	for _, name := range paths {
		old, oe := viewerPath(original, name)
		cur, ce := viewerPath(root, name)
		f := FileDiff{Path: name, Status: "modified"}
		if os.IsNotExist(oe) {
			old, f.Status = os.DevNull, "added"
		}
		if os.IsNotExist(ce) {
			cur, f.Status = os.DevNull, "deleted"
		}
		if old == os.DevNull && cur == os.DevNull {
			continue
		}
		// Keep unsupported entries in their original position. Read reports
		// their error on that file only. Never pass a link to git diff.
		if old == "" || cur == "" {
			v.Files = append(v.Files, f)
			continue
		}
		raw, err := gitOutput(root, true, "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--numstat", "--", old, cur)
		// Stats are optional: a file can disappear between Lstat and diff.
		if fields := strings.SplitN(string(raw), "\t", 3); err == nil && len(fields) == 3 {
			f.Binary = fields[0] == "-"
			f.Added, _ = strconv.Atoi(fields[0])
			f.Removed, _ = strconv.Atoi(fields[1])
		}
		v.Files = append(v.Files, f)
	}
	return v, nil
}

func viewerPath(root, name string) (string, error) {
	rel := filepath.FromSlash(name)
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return "", errors.New("文件不在工作区内")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer r.Close()
	st, err := r.Lstat(rel)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("仅支持预览普通文件")
	}
	return filepath.Join(root, rel), nil
}

func viewerRead(root, name string) ([]byte, error) {
	return viewerReadLimit(root, name, maxViewerBytes)
}

func viewerReadLimit(root, name string, limit int64) ([]byte, error) {
	if _, err := viewerPath(root, name); err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := r.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > limit {
		return nil, viewerLimitError(limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, viewerLimitError(limit)
	}
	return data, err
}

// Read loads just the requested pair, pinning HEAD to the commit indexed
// above. A missing side of an addition or deletion stays nil.
func (v *Viewer) Read(i int) (old, cur []byte, err error) {
	return v.read(i, maxViewerBytes)
}

// ReadSmall bounds automatic reads on both sides, including deleted blobs
// where a stat of the current file would tell us nothing.
func (v *Viewer) ReadSmall(i int) ([]byte, []byte, error) {
	return v.read(i, 2<<20)
}

func (v *Viewer) read(i int, limit int64) (old, cur []byte, err error) {
	f := v.Files[i]
	if f.Status != "added" {
		name := f.OldPath
		if name == "" {
			name = f.Path
		}
		if v.original != "" {
			old, err = viewerReadLimit(v.original, name, limit)
		} else {
			old, err = gitOutputLimit(v.root, false, limit, "cat-file", "blob", v.base+":"+name)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	if f.Status != "deleted" {
		cur, err = viewerReadLimit(v.root, f.Path, limit)
	}
	return
}

// Root is the directory used to resolve the paths in Files.
func (v *Viewer) Root() string { return v.root }

// OpenPath resolves a literal repository entry, including a leading ~/,
// with the same regular-file and root checks as Read, at click time.
func (v *Viewer) OpenPath(i int) (string, error) {
	f := v.Files[i]
	if f.Status == "deleted" {
		return "", os.ErrNotExist
	}
	return viewerPath(v.root, f.Path)
}

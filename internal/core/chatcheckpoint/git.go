package chatcheckpoint

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const refPrefix = "refs/alcove/checkpoints/"

func validOID(s string) bool {
	_, err := hex.DecodeString(s)
	return (len(s) == 40 || len(s) == 64) && err == nil
}

func (s Store) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-c", "core.longpaths=true", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = s.Dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "GIT_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return cmd
}

func (s Store) git(ctx context.Context, in io.Reader, args ...string) ([]byte, error) {
	cmd := s.command(ctx, args...)
	cmd.Stdin = in
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s 失败：%w", args[0], err)
	}
	return out, nil
}

// hashGit hashes files as they are on disk: no clean filter, no line ending
// conversion. What it got through before an error is returned with it.
func (s Store) hashGit(ctx context.Context, names []string, save bool) ([]string, error) {
	var in strings.Builder
	for _, name := range names {
		// Relative names would be taken from the top of the work tree.
		in.WriteString(filepath.Join(s.Dir, filepath.FromSlash(name)) + "\n")
	}
	args := []string{"hash-object", "--no-filters", "--stdin-paths"}
	if save {
		args = append(args, "-w")
	}
	out, err := s.git(ctx, strings.NewReader(in.String()), args...)
	hashes := strings.Fields(string(out))
	if n := len(hashes); n > 0 && !strings.HasSuffix(string(out), "\n") {
		hashes = hashes[:n-1]
	}
	for _, h := range hashes {
		if !validOID(h) {
			return nil, errors.New("git hash-object 的输出无效")
		}
	}
	if err == nil && len(hashes) != len(names) || len(hashes) > len(names) {
		return nil, errors.New("git hash-object 的输出不完整")
	}
	return hashes, err
}

// defaultPerm is the permission a git file mode stands for; others are kept
// in the manifest.
func defaultPerm(exec bool) fs.FileMode {
	switch {
	case runtime.GOOS == "windows":
		return 0666
	case exec:
		return 0755
	}
	return 0644
}

// saveGit writes files' tree through an index of its own, so HEAD and the
// user's index play no part, and points the hidden ref at it.
func (s Store) saveGit(ctx context.Context, id string, files tree, skipped map[string]bool) (manifest, error) {
	m := manifest{Modes: map[string]fs.FileMode{}, Skipped: skipped}
	ignored, err := s.git(ctx, nil, "ls-files", "-z", "--others", "--ignored", "--directory", "--exclude-standard", "--", ".")
	if err != nil {
		return m, err
	}
	for p := range strings.SplitSeq(string(ignored), "\x00") {
		if p != "" {
			m.Skipped[strings.TrimSuffix(p, "/")] = true
		}
	}
	tmp, err := os.MkdirTemp(s.base(), "index-")
	if errors.Is(err, fs.ErrNotExist) {
		if err = os.MkdirAll(s.base(), 0700); err == nil {
			tmp, err = os.MkdirTemp(s.base(), "index-")
		}
	}
	if err != nil {
		return m, err
	}
	defer os.RemoveAll(tmp)
	var in strings.Builder
	for name, f := range files {
		mode, exec := "100644", f.Mode&0100 != 0
		if exec {
			mode = "100755"
		}
		if f.Mode != defaultPerm(exec) {
			m.Modes[name] = f.Mode
		}
		fmt.Fprintf(&in, "%s %s 0\t%s\x00", mode, f.Hash, name)
	}
	run := func(in io.Reader, args ...string) (string, error) {
		cmd := s.command(ctx, args...)
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+filepath.Join(tmp, "index"),
			"GIT_AUTHOR_NAME=Alcove", "GIT_AUTHOR_EMAIL=checkpoint@localhost", "GIT_COMMITTER_NAME=Alcove", "GIT_COMMITTER_EMAIL=checkpoint@localhost")
		cmd.Stdin = in
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("git %s 失败：%w", args[0], err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	if _, err := run(strings.NewReader(in.String()), "update-index", "-z", "--index-info"); err != nil {
		return m, err
	}
	root, err := run(nil, "write-tree")
	if err != nil {
		return m, err
	}
	m.Commit, err = run(nil, "-c", "commit.gpgSign=false", "commit-tree", root, "-m", "Alcove checkpoint")
	if err != nil {
		return m, err
	}
	_, err = run(nil, "update-ref", "--no-deref", refPrefix+key(id), m.Commit)
	return m, err
}

func (s Store) checkIndex(ctx context.Context) error {
	lock, err := s.git(ctx, nil, "rev-parse", "--git-path", "index.lock")
	if err != nil {
		return err
	}
	path := strings.TrimSpace(string(lock))
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.Dir, path)
	}
	if _, err = os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("Git 暂存区正忙，请稍后再试")
	}
	return nil
}

// loadGit reads a snapshot's names, modes and hashes.
func (s Store) loadGit(ctx context.Context, id string, m manifest) (tree, error) {
	out, err := s.git(ctx, nil, "rev-parse", "--verify", refPrefix+key(id))
	if err != nil || !validOID(m.Commit) || strings.TrimSpace(string(out)) != m.Commit {
		return nil, errors.New("Git 快照已失效")
	}
	list, err := s.git(ctx, nil, "ls-tree", "-rzl", "--full-tree", m.Commit)
	if err != nil {
		return nil, err
	}
	files := tree{}
	for line := range strings.SplitSeq(string(list), "\x00") {
		if line == "" {
			continue
		}
		info, name, _ := strings.Cut(line, "\t")
		part := strings.Fields(info)
		if len(part) != 4 || part[1] != "blob" || !validOID(part[2]) || !safe(name) || part[0] != "100644" && part[0] != "100755" {
			return nil, errors.New("Git 快照格式无效")
		}
		size, err := strconv.ParseInt(part[3], 10, 64)
		if err != nil || size < 0 {
			return nil, errors.New("Git 快照格式无效")
		}
		mode, ok := m.Modes[name]
		if !ok {
			mode = defaultPerm(part[0] == "100755")
		}
		files[name] = file{Mode: mode.Perm(), Size: size, Hash: part[2]}
	}
	return files, nil
}

// extract writes the named objects into dir, each under its hash.
func (s Store) extract(ctx context.Context, files map[string]file, dir string) error {
	var in strings.Builder
	want := map[string]int64{}
	var order []string
	for _, f := range files {
		if _, ok := want[f.Hash]; !ok {
			want[f.Hash] = f.Size
			order = append(order, f.Hash)
			in.WriteString(f.Hash + "\n")
		}
	}
	if len(order) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := s.command(ctx, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(in.String())
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	read := func() error {
		r := bufio.NewReader(pipe)
		for _, hash := range order {
			head, err := r.ReadString('\n')
			if err != nil || head != fmt.Sprintf("%s blob %d\n", hash, want[hash]) {
				return errors.New("Git 快照内容不完整")
			}
			w, err := os.OpenFile(filepath.Join(dir, hash), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			_, err = io.CopyN(w, r, want[hash])
			if err = errors.Join(err, w.Close()); err != nil {
				return err
			}
			if _, err := r.Discard(1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := read(); err != nil {
		cancel()
		_ = cmd.Wait()
		return err
	}
	return cmd.Wait()
}

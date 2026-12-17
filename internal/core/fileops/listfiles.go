package fileops

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// maxListedFiles is how many files of a workspace are looked at.
const maxListedFiles = 200000

// quickOpenSkips are the folders Quick Open leaves out, as Orca does; files
// like .env and folders like .github stay.
var quickOpenSkips = map[string]bool{
	".git": true, ".jj": true, ".next": true, ".nuxt": true, ".cache": true, ".stably": true,
	".vscode": true, ".idea": true, ".yarn": true, ".pnpm-store": true, ".terraform": true,
	".docker": true, ".husky": true, ".npm": true, ".npm-global": true, ".gvfs": true,
	".venv": true, "__pycache__": true, "node_modules": true,
}

// ListWorkspaceFiles returns the files under root with slashes, without the
// ones Git ignores, and whether there were too many to list them all.
func ListWorkspaceFiles(ctx context.Context, root string) ([]string, bool, error) {
	return listFiles(ctx, root, maxListedFiles, true)
}

// listFiles lists with ripgrep, or Git, or by walking the folders, whichever
// there is first.
func listFiles(ctx context.Context, root string, limit int, quick bool) ([]string, bool, error) {
	l := &fileList{limit: limit, quick: quick}
	if rg := FindRipgrep(); rg != "" {
		if err := l.ripgrep(ctx, rg, root); err == nil || ctx.Err() != nil {
			return l.files, l.cut, ctx.Err()
		}
		l.reset()
	}
	if err := l.git(ctx, root, "", 0); err == nil || ctx.Err() != nil {
		return l.files, l.cut, ctx.Err()
	}
	l.reset()
	err := l.walk(ctx, root)
	return l.files, l.cut, err
}

type fileList struct {
	limit int
	quick bool
	files []string
	cut   bool
}

func (l *fileList) reset() { l.files, l.cut = nil, false }

// add lists a file and reports whether there is room for more.
func (l *fileList) add(rel string) bool {
	if l.quick && skippedPath(rel) {
		return true
	}
	if len(l.files) >= l.limit {
		l.cut = true
		return false
	}
	l.files = append(l.files, rel)
	return true
}

func skippedPath(rel string) bool {
	for {
		dir, rest, ok := strings.Cut(rel, "/")
		if !ok {
			return false
		}
		if quickOpenSkips[dir] {
			return true
		}
		rel = rest
	}
}

// eachRecord runs a command in dir and calls f with every piece of its
// output that ends in a NUL, until f returns false.
func eachRecord(ctx context.Context, dir string, f func(string) bool, name string, args ...string) error {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(run, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.WaitDelay = time.Second
	hideConsoleWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	r := bufio.NewReaderSize(stdout, 64<<10)
	stopped := false
	for {
		rec, rerr := r.ReadString(0)
		if rec = strings.TrimSuffix(rec, "\x00"); rec != "" && !f(rec) {
			stopped = true
			cancel()
			_, _ = io.Copy(io.Discard, r)
			break
		}
		if rerr != nil {
			break
		}
	}
	err = cmd.Wait()
	if stopped {
		return nil
	}
	return err
}

func (l *fileList) ripgrep(ctx context.Context, rg, root string) error {
	err := eachRecord(ctx, root, func(rec string) bool {
		return l.add(strings.TrimPrefix(filepath.ToSlash(rec), "./"))
	}, rg, "--files", "--no-config", "--null", "--hidden", "--glob", "!{.git,.jj}")
	var exit *exec.ExitError
	if errors.As(err, &exit) && (exit.ExitCode() == 1 || exit.ExitCode() == 2 && len(l.files) > 0) {
		// No files, or some folders it could not read.
		return nil
	}
	return err
}

// git lists the files of the repository at root, and of those within it.
func (l *fileList) git(ctx context.Context, root, prefix string, depth int) error {
	gone := map[string]bool{}
	dir := filepath.Join(root, filepath.FromSlash(prefix))
	if err := eachRecord(ctx, dir, func(p string) bool { gone[p] = true; return true }, "git", "ls-files", "-z", "-d"); err != nil {
		return err
	}
	var nested []string
	last := ""
	err := eachRecord(ctx, dir, func(rec string) bool {
		meta, p, ok := strings.Cut(rec, "\t")
		if !ok || p == last || gone[p] {
			return true // a file in conflict is listed once for each side
		}
		last = p
		switch {
		case strings.HasPrefix(meta, "160000"):
			nested = append(nested, p)
			return true
		case strings.HasPrefix(meta, "120000"):
			return true
		}
		return l.add(path.Join(prefix, p))
	}, "git", "ls-files", "-z", "-s")
	if err != nil || l.cut {
		return err
	}
	err = eachRecord(ctx, dir, func(p string) bool {
		if d, ok := strings.CutSuffix(p, "/"); ok {
			nested = append(nested, d)
			return true
		}
		return l.add(path.Join(prefix, p))
	}, "git", "ls-files", "-z", "-o", "--exclude-standard")
	if err != nil {
		return err
	}
	for _, p := range nested {
		sub := path.Join(prefix, p)
		if l.cut || depth >= 5 {
			break
		}
		// A submodule never checked out has no .git; Git would list the
		// repository around it again.
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(sub), ".git")); err != nil {
			continue
		}
		if err := l.git(ctx, root, sub, depth+1); err != nil && ctx.Err() != nil {
			return err
		}
	}
	return nil
}

func (l *fileList) walk(ctx context.Context, root string) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if p == root {
				return err
			}
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && (name == ".git" || name == ".jj" || name == "node_modules" || l.quick && quickOpenSkips[name]) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		if !l.add(filepath.ToSlash(rel)) {
			return filepath.SkipAll
		}
		return nil
	})
}

// isBinaryData reports whether data looks binary: whether it has a NUL in
// its first 8 KB.
func isBinaryData(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0
}

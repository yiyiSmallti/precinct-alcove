package gitops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// Diff returns the index-vs-HEAD or worktree-vs-index patch. Submodules
// include the committed range and local edits. Never follow an added link.
func (s *Snapshot) Diff(ctx context.Context, c Change, staged bool) (string, error) {
	if err := s.validate(); err != nil {
		return "", err
	}
	if !slices.Contains(s.Changes, c) {
		return "", errChanged
	}
	if !staged && c.Work == '?' {
		if err := s.checkFile(c.Path); err != nil {
			return "", err
		}
		root, err := os.OpenRoot(s.Root)
		if err != nil {
			return "", err
		}
		defer root.Close()
		name := filepath.FromSlash(c.Path)
		st, err := root.Lstat(name)
		if err != nil {
			return "", err
		}
		if !st.Mode().IsRegular() || st.Size() > 2<<20 {
			return "", errors.New("文件过大或不是普通文件")
		}
		b, err := root.ReadFile(name)
		if err != nil {
			return "", err
		}
		if !utf8.Valid(b) || slices.Contains(b, 0) {
			return "", errors.New("二进制文件")
		}
		lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
		return fmt.Sprintf("@@ -0,0 +1,%d @@\n+%s\n", len(lines), strings.Join(lines, "\n+")), nil
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv"}
	if s.CanOpenSubmodules() {
		args = append(args, "--submodule=diff", "--ignore-submodules=none")
	} else {
		args = append(args, "--submodule=short", "--ignore-submodules=dirty")
	}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--", c.Path)
	if staged && c.OldPath != "" {
		args = append(args, c.OldPath)
	}
	return s.git(ctx, args...)
}

// StashDiff reads by object ID so a concurrently created entry cannot
// silently change which patch is displayed.
func (s *Snapshot) StashDiff(ctx context.Context, entry Stash) (string, error) {
	if !slices.Contains(s.Stashes, entry) {
		return "", errChanged
	}
	return s.git(ctx, "stash", "show", "--no-ext-diff", "--no-textconv", "-p", "--include-untracked", entry.OID)
}

// CanOpenSubmodules reports whether nested Git configuration is trusted.
// Task checkouts expose gitlink changes but never run Git inside a child.
func (s *Snapshot) CanOpenSubmodules() bool { return !s.linked }

// Submodule loads the child checkout only if its root is exactly the
// selected gitlink. Uninitialized modules must never fall back to their parent.
func (s *Snapshot) Submodule(ctx context.Context, c Change) (*Snapshot, error) {
	if !s.CanOpenSubmodules() {
		return nil, errors.New("无法验证独立工作树内子模块的 Git 配置，请在终端查看内部改动")
	}
	if !c.Submodule || !slices.Contains(s.Changes, c) {
		return nil, errChanged
	}
	dir := filepath.Join(s.Root, filepath.FromSlash(c.Path))
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return nil, errors.New("子模块路径不可用")
	}
	child, err := Load(ctx, dir)
	if err != nil {
		return nil, err
	}
	if child.Root != dir {
		return nil, errors.New("请先初始化子模块")
	}
	return child, nil
}

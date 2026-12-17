package gitops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// LoadWorktree reads a task checkout. workspace must be the original host
// workspace, never a directory supplied by the executor. Git discovery runs
// only there. Even the first Git read inside the task uses pinned directories.
func LoadWorktree(ctx context.Context, workspace string, task worktree.Info) (*Snapshot, error) {
	host, err := discover(ctx, workspace)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(task.Path)
	if err != nil || !filepath.IsAbs(root) {
		return nil, errors.New("独立工作树路径不可用")
	}
	admin, shared, err := worktree.HostGitDirs(root, host.common)
	if err != nil {
		return nil, err
	}
	scope := filepath.Clean(filepath.FromSlash(task.Rel))
	if !filepath.IsLocal(scope) || !sameDir(filepath.Join(host.Root, scope), filepath.Join(host.Root, filepath.FromSlash(host.Scope))) {
		return nil, errors.New("独立工作树和工作区的目录范围不一致")
	}
	s := &Snapshot{Root: root, gitDir: admin, common: shared, Scope: host.Scope, linked: true}
	if err := s.pinHooks(ctx, host); err != nil {
		return nil, err
	}
	return s.read(ctx)
}

func sameDir(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// discover is for host-owned paths only. --show-prefix preserves Git's
// repository-relative spelling even for symlinked workspace directories.
func discover(ctx context.Context, dir string) (*Snapshot, error) {
	s := &Snapshot{Root: dir}
	raw, err := s.git(ctx, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir", "--show-prefix")
	if err != nil {
		return nil, err
	}
	dirs := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(dirs) != 4 {
		return nil, errors.New("无法确定 Git 工作目录")
	}
	s.Root, s.gitDir, s.common = filepath.Clean(dirs[0]), filepath.Clean(dirs[1]), filepath.Clean(dirs[2])
	s.Scope = filepath.ToSlash(filepath.Clean(dirs[3]))
	if s.Scope != "." && !validPath(s.Scope) {
		return nil, errChanged
	}
	return s, nil
}

func (s *Snapshot) reload(ctx context.Context) (*Snapshot, error) {
	if !s.linked {
		return Load(ctx, filepath.Join(s.Root, filepath.FromSlash(s.Scope)))
	}
	next := &Snapshot{Root: s.Root, gitDir: s.gitDir, common: s.common, Scope: s.Scope, hooks: s.hooks, linked: true}
	return next.read(ctx)
}

func (s *Snapshot) validate() error {
	if !s.linked {
		return nil
	}
	admin, shared, err := worktree.HostGitDirs(s.Root, s.common)
	if err != nil {
		return err
	}
	if admin != s.gitDir || shared != s.common {
		return errChanged
	}
	return nil
}

// SharesRepository checks a host workspace against this checkout, including
// other linked checkouts and subdirectories sharing the same branch namespace.
func (s *Snapshot) SharesRepository(ctx context.Context, workspace string) (bool, error) {
	other, err := discover(ctx, workspace)
	if err != nil {
		return false, err
	}
	a, err := os.Stat(s.common)
	if err != nil {
		return false, err
	}
	b, err := os.Stat(other.common)
	return err == nil && os.SameFile(a, b), err
}

func (s *Snapshot) includes(path string) bool {
	return s.Scope == "." || strings.HasPrefix(path, s.Scope+"/")
}

// A merge may conflict outside Scope, where the panel cannot show it.
func (s *Snapshot) checkUnmerged(ctx context.Context) error {
	raw, err := s.git(ctx, "ls-files", "--unmerged", "-z")
	if err != nil {
		return err
	}
	var names []string
	for entry := range strings.SplitSeq(raw, "\x00") {
		if _, name, ok := strings.Cut(entry, "\t"); ok && !slices.Contains(names, name) && len(names) < 5 {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		return errors.New("还有未解决的冲突：" + strings.Join(names, "、"))
	}
	return nil
}

// A commit consumes the whole index. Never silently include staged files
// outside the visible selection, even the other half of a cross-scope rename.
func (s *Snapshot) checkIndexScope(ctx context.Context) error {
	if s.Scope == "." {
		return nil
	}
	raw, err := s.git(ctx, "diff", "--cached", "--name-only", "--no-renames", "-z")
	if err != nil {
		return err
	}
	for name := range strings.SplitSeq(raw, "\x00") {
		if name != "" && !s.includes(name) {
			return errors.New("工作区外还有已暂存的改动，请从仓库根目录处理")
		}
	}
	return nil
}

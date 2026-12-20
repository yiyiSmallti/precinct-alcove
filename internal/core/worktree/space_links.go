package worktree

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// Readlink accepts both symbolic links and Windows mount-point junctions.
// Other reparse points and ordinary directories are not dependency links.
func dependencyLink(root *os.Root, name string) error {
	if !filepath.IsLocal(name) {
		return errors.New("依赖路径无效")
	}
	if _, err := root.Readlink(name); err != nil {
		return fmt.Errorf("依赖链接 %s 已被替换，无法安全清理：%w", name, err)
	}
	return nil
}

// Move just the links out of Git's reach. A refused removal must leave the
// original links (including junctions and dangling links) usable as before.
func removeCheckout(repo string, info *Info, force bool) (err error) {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, info.Path)
	remove := func() error {
		return retryWindows(func() error { _, e := git(repo, args...); return e })
	}
	if len(info.Links) == 0 {
		return remove()
	}
	common, err := commonDir(repo)
	if err != nil {
		return err
	}
	common, admin, err := trustedAdmin(info.Path, common)
	if err != nil {
		return err
	}
	if _, e := os.Lstat(filepath.Join(common, "worktrees", admin, "locked")); !errors.Is(e, os.ErrNotExist) {
		return errors.New("副本已锁定或无法确认锁定状态，已停止清理")
	}

	parent := filepath.Dir(info.Path)
	base := filepath.Base(info.Path)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	stash, err := os.MkdirTemp(parent, ".alcove-links-")
	if err != nil {
		return err
	}
	defer os.Remove(stash) // only when empty
	type move struct{ from, to string }
	var moved []move
	defer func() {
		for _, m := range moved {
			if err == nil {
				// Never recursively delete a dependency target.
				_ = root.Remove(m.to)
				continue
			}
			if _, e := root.Lstat(m.from); !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("无法恢复依赖链接，已保留在 %s", filepath.Join(parent, m.to)))
				continue
			}
			err = errors.Join(err, root.Rename(m.to, m.from))
		}
	}()
	for i, rel := range info.Links {
		if !filepath.IsLocal(rel) {
			return errors.New("依赖路径无效")
		}
		// A parent swapped for a link could lead to another checkout's links.
		if dir := filepath.ToSlash(filepath.Dir(rel)); dir != "." && !safePath(info.Path, dir) {
			return errors.New("共享目录路径已改变")
		}
		from := filepath.Join(base, filepath.FromSlash(rel))
		if _, e := root.Lstat(from); errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e := dependencyLink(root, from); e != nil {
			return e
		}
		to := filepath.Join(filepath.Base(stash), strconv.Itoa(i))
		if e := root.Rename(from, to); e != nil {
			return e
		}
		moved = append(moved, move{from, to})
	}
	return remove()
}

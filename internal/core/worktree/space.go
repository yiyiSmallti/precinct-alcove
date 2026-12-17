package worktree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Space describes the checkout only. Git objects and linked dependencies
// belong to the original repository. Push evidence is local, never a fetch.
type Space struct {
	Bytes             int64
	Modified          time.Time
	Head, Target      string
	Dirty, Ignored    bool
	Unpushed          int
	Merged, Unchanged bool
}

func InspectSpace(info *Info, root string) (Space, error) {
	var s Space
	dir, err := os.Lstat(info.Path)
	if err != nil {
		return s, err
	}
	if !dir.IsDir() || dir.Mode()&os.ModeSymlink != 0 || !isHex(info.Base) {
		return s, errors.New("副本目录或基线无效")
	}
	// Never follow a junction to the workspace's real dependencies.
	links := map[string]bool{}
	for _, link := range info.Links {
		if !filepath.IsLocal(link) {
			return s, errors.New("依赖路径无效")
		}
		links[filepath.Join(info.Path, link)] = true
	}
	err = filepath.WalkDir(info.Path, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := entry.Info()
		if err != nil {
			return err
		}
		if links[path] {
			if st.Mode()&os.ModeSymlink == 0 {
				return errors.New("依赖链接已被替换，无法安全清理")
			}
			return nil
		}
		if st.Mode().IsRegular() {
			s.Bytes += st.Size()
		}
		if st.ModTime().After(s.Modified) {
			s.Modified = st.ModTime()
		}
		return nil
	})
	if err != nil {
		return s, err
	}
	branch, err := worktreeGit(info, root, "symbolic-ref", "HEAD")
	if err != nil || branch != "refs/heads/"+info.Branch {
		return s, errors.New("当前分支与登记的副本不符，或 Git 元数据无效")
	}
	if s.Head, err = worktreeGit(info, root, "rev-parse", "--verify", "HEAD"); err != nil {
		return s, err
	}
	if s.Target, err = git(root, "rev-parse", "--verify", "HEAD"); err != nil {
		return s, err
	}
	if !isHex(s.Head) || !isHex(s.Target) {
		return s, errors.New("无法确认提交")
	}
	status, err := worktreeGit(info, root, "--no-optional-locks", "status", "--porcelain=v1", "--ignore-submodules=none", "--untracked-files=normal")
	if err != nil {
		return s, err
	}
	s.Dirty = status != ""
	ignored, err := worktreeGit(info, root, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return s, err
	}
	for _, name := range strings.Split(ignored, "\x00") {
		if name != "" && !links[filepath.Join(info.Path, name)] {
			s.Ignored = true
			break
		}
	}
	count, err := git(root, "rev-list", "--count", s.Target+".."+s.Head)
	if err != nil {
		return s, err
	}
	n, err := strconv.Atoi(count)
	if err != nil {
		return s, err
	}
	s.Merged = n == 0
	s.Unchanged = s.Head == info.Base
	// Only commits added on this task count. A local base is not task work.
	count, err = git(root, "rev-list", "--count", info.Base+".."+s.Head, "--not", "--remotes")
	if err != nil {
		return s, err
	}
	s.Unpushed, err = strconv.Atoi(count)
	return s, err
}

// Reclaim never forces a checkout or branch away. An unmerged branch
// survives, even when the user explicitly approves removing its checkout.
func Reclaim(info *Info, root string, seen Space) (warning string, err error) {
	now, err := InspectSpace(info, root)
	if err != nil {
		return "", err
	}
	if now != seen || now.Dirty {
		return "", errors.New("副本已变化或仍有未提交文件，请刷新")
	}
	checkout, err := os.OpenRoot(info.Path)
	if err != nil {
		return "", err
	}
	defer checkout.Close()
	for _, name := range info.Links {
		name = filepath.FromSlash(name)
		if st, e := checkout.Lstat(name); errors.Is(e, os.ErrNotExist) {
			continue
		} else if e != nil || st.Mode()&os.ModeSymlink == 0 || !filepath.IsLocal(name) {
			return "", errors.New("依赖链接异常，已停止清理")
		}
		if err := checkout.Remove(name); err != nil {
			return "", err
		}
	}
	checkout.Close()
	err = retryWindows(func() error { _, e := git(root, "worktree", "remove", info.Path); return e })
	if err != nil {
		return "", err
	}
	if now.Merged {
		if _, err = git(root, "branch", "-d", "--", info.Branch); err != nil {
			return fmt.Sprintf("副本已清理，保留了分支 %s：%v", info.Branch, err), nil
		}
	}
	return "", nil
}

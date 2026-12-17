package chatcheckpoint

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type Restore struct {
	store         Store
	dirInfo       fs.FileInfo
	git           bool
	before, after tree
	changes       []string
	Deleted       int
}

func (r *Restore) Changed() int { return len(r.changes) }

// Change describes one path in the sorted preview, including whether
// applying the snapshot would remove it.
func (r *Restore) Change(i int) (name string, remove bool) {
	name = r.changes[i]
	_, keep := r.after[name]
	return name, !keep
}

// Prepare never writes to the workspace. A newly ignored file, symlink,
// nested repository or directory in the way must not be overwritten.
func (s Store) Prepare(ctx context.Context, id string) (*Restore, error) {
	var target tree
	info, err := os.Stat(s.Dir)
	if err != nil {
		return nil, err
	}
	var meta gitMetadata
	git := s.isGit()
	if git {
		if err := fsutil.ReadJSON(s.path(id)+".ref", &meta); err != nil {
			return nil, err
		}
		target, err = s.loadGit(ctx, id, meta)
	} else {
		target, err = unarchive(s.path(id) + ".zip")
	}
	if err != nil {
		return nil, err
	}
	now, err := s.read(ctx, git)
	if err != nil {
		return nil, err
	}
	r := &Restore{store: s, dirInfo: info, git: git, before: now, after: target}
	for name := range now {
		if _, ok := target[name]; !ok && !meta.ignored(name) {
			r.changes = append(r.changes, name)
			r.Deleted++
		}
	}
	for name, f := range target {
		if old, ok := now[name]; !ok || !bytes.Equal(old.data, f.data) || old.mode != f.mode {
			r.changes = append(r.changes, name)
		}
	}
	slices.Sort(r.changes)
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, name := range r.changes {
		if err := check(root, name, now); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func check(root *os.Root, name string, want tree) error {
	p := filepath.FromSlash(name)
	for d := filepath.Dir(p); d != "."; d = filepath.Dir(d) {
		fi, err := root.Lstat(d)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !fi.IsDir() {
			return fmt.Errorf("路径被占用：%s", d)
		}
		if _, err := root.Lstat(filepath.Join(d, ".git")); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("跳过嵌套仓库：%s", d)
		}
	}
	f, exists := want[name]
	fi, err := root.Lstat(p)
	if !exists && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if exists && err == nil && fi.Mode().IsRegular() && fi.Size() == int64(len(f.data)) && fi.Mode().Perm() == f.mode {
		if b, err := root.ReadFile(p); err == nil && bytes.Equal(b, f.data) {
			return nil
		}
	}
	return fmt.Errorf("文件已变化或路径被占用：%s", name)
}

func replace(root *os.Root, name string, files tree) error {
	p := filepath.FromSlash(name)
	f, exists := files[name]
	if !exists {
		return root.Remove(p)
	}
	if err := root.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(p), ".alcove-"+rand.Text())
	w, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = w.Write(f.data)
	if err == nil {
		err = w.Chmod(f.mode)
	}
	if err == nil {
		err = w.Sync()
	}
	if closeErr := w.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, p)
}

// Apply rechecks the preview before each write. If the task transaction
// fails, put back only files still matching our own writes.
func (r *Restore) Apply(commit func() error) error {
	if len(r.changes) == 0 {
		return commit()
	}
	info, err := os.Stat(r.store.Dir)
	if err != nil || !os.SameFile(r.dirInfo, info) || r.store.isGit() != r.git {
		return errors.New("工作目录已变化，请重新预览")
	}
	if r.git {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.store.checkIndex(ctx); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(r.store.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	backup := filepath.Join(r.store.base(), "recovery", time.Now().Format("20060102-150405")+"-"+rand.Text()+".zip")
	originals := tree{}
	for _, name := range r.changes {
		if f, ok := r.before[name]; ok {
			originals[name] = f
		}
	}
	if err := archive(backup, originals); err != nil {
		return fmt.Errorf("备份失败：%w", err)
	}
	done := 0
	for _, name := range r.changes {
		if err = check(root, name, r.before); err != nil {
			break
		}
		if err = replace(root, name, r.after); err != nil {
			break
		}
		done++
	}
	if err == nil {
		err = commit()
	}
	if err == nil {
		return nil
	}
	incomplete := false
	for i := done - 1; i >= 0; i-- {
		name := r.changes[i]
		if check(root, name, r.after) != nil || replace(root, name, r.before) != nil {
			incomplete = true
		}
	}
	if incomplete {
		return fmt.Errorf("%w；部分文件未恢复，备份在 %s", err, backup)
	}
	return err
}

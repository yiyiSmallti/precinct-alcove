package chatcheckpoint

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const recoveryDir = "recovery"

// Restore is what putting a snapshot back would change, for the user to see
// before anything is written.
type Restore struct {
	store         Store
	dirInfo       fs.FileInfo
	git           bool
	before, after tree
	changes       []string
	Deleted       int
	// SkippedLarge is whether the snapshot left out files over the size
	// limit; restoring those is never offered.
	SkippedLarge bool
	// Backup is the folder Apply kept the replaced files in; "" when there
	// were none.
	Backup string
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
	st := s.state()
	st.Lock()
	defer st.Unlock()
	info, err := os.Stat(s.Dir)
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := fsutil.ReadJSON(s.manifest(id), &m); err != nil {
		return nil, errors.New("文件快照已不可用")
	}
	git := s.isGit()
	if git != (m.Commit != "") {
		return nil, errors.New("目录的 Git 状态已变化，快照不再适用")
	}
	target := m.Files
	if git {
		if err := s.checkIndex(ctx); err != nil {
			return nil, err
		}
		if target, err = s.loadGit(ctx, id, m); err != nil {
			return nil, err
		}
	}
	for name, f := range target {
		if !safe(name) || !validOID(f.Hash) {
			return nil, errors.New("文件快照已损坏")
		}
	}
	now, _, large, err := s.scanLarge(ctx, git, false)
	if err != nil {
		return nil, err
	}
	// A file that grew past the limit since is left as it is now.
	grown := false
	for _, name := range large {
		if _, ok := target[name]; ok {
			if !grown {
				target, grown = maps.Clone(target), true
			}
			delete(target, name)
		}
	}
	r := &Restore{store: s, dirInfo: info, git: git, before: now, after: target, SkippedLarge: grown || len(m.Large) > 0}
	for name := range now {
		if _, ok := target[name]; !ok && !m.skipped(name) {
			r.changes = append(r.changes, name)
			r.Deleted++
		}
	}
	for name, f := range target {
		if old, ok := now[name]; !ok || old.Hash != f.Hash || old.Mode != f.Mode {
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

// check is whether name is still what want says: the same size, mode and
// time, or not there.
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
			return fmt.Errorf("里面有另一个仓库：%s", d)
		}
	}
	f, exists := want[name]
	fi, err := root.Lstat(p)
	if !exists && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if exists && err == nil && fi.Mode().IsRegular() && fi.Size() == f.Size && fi.Mode().Perm() == f.Mode && fi.ModTime().UnixNano() == f.Time {
		return nil
	}
	return fmt.Errorf("文件已变化或路径被占用：%s", name)
}

// put makes name what files says, its contents read from src.
func put(root *os.Root, name string, files tree, src string) error {
	p := filepath.FromSlash(name)
	f, exists := files[name]
	if !exists {
		return root.Remove(p)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := root.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	return copyFile(root, in, p, f.Mode)
}

// backup copies what Apply is about to replace into a folder of its own,
// laid out as in the workspace.
func (r *Restore) backup(root *os.Root) (string, error) {
	dir := filepath.Join(r.store.base(), recoveryDir, time.Now().Format("20060102-150405")+"-"+rand.Text()[:6])
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	to, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer to.Close()
	one := func(name string) error {
		in, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer in.Close()
		if err := to.MkdirAll(filepath.Dir(filepath.FromSlash(name)), 0700); err != nil {
			return err
		}
		return copyFile(to, in, filepath.FromSlash(name), 0600)
	}
	for _, name := range r.changes {
		if _, ok := r.before[name]; !ok {
			continue
		}
		// Checked after too: the copy must be of the previewed file.
		err := one(name)
		if err == nil {
			err = check(root, name, r.before)
		}
		if err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
	}
	return dir, nil
}

// Apply puts the snapshot back, then runs commit. It rechecks the preview
// before each write, and if anything fails puts back the files that still
// are as it wrote them.
func (r *Restore) Apply(commit func() error) error {
	if len(r.changes) == 0 {
		return commit()
	}
	st := r.store.state()
	st.Lock()
	defer st.Unlock()
	info, err := os.Stat(r.store.Dir)
	if err != nil || !os.SameFile(r.dirInfo, info) || r.store.isGit() != r.git {
		return errors.New("工作目录已变化，请重新预览")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Everything needed is at hand before the first write.
	content := r.store.blob
	if r.git {
		if err := r.store.checkIndex(ctx); err != nil {
			return err
		}
		tmp, err := os.MkdirTemp(r.store.base(), "restore-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		need := map[string]file{}
		for _, name := range r.changes {
			if f, ok := r.after[name]; ok {
				need[name] = f
			}
		}
		if err := r.store.extract(ctx, need, tmp); err != nil {
			return err
		}
		content = func(hash string) string { return filepath.Join(tmp, hash) }
	} else {
		for _, name := range r.changes {
			if f, ok := r.after[name]; ok && !r.store.kept(false, f.Hash) {
				return errors.New("文件快照不完整")
			}
		}
	}
	root, err := os.OpenRoot(r.store.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	backup, err := r.backup(root)
	if err != nil {
		return fmt.Errorf("备份失败：%w", err)
	}
	var done []string
	written := tree{}
	for _, name := range r.changes {
		if err = check(root, name, r.before); err != nil {
			break
		}
		f, exists := r.after[name]
		src := ""
		if exists {
			src = content(f.Hash)
		}
		if err = put(root, name, r.after, src); err != nil {
			break
		}
		done = append(done, name)
		if exists {
			fi, statErr := root.Lstat(filepath.FromSlash(name))
			if statErr != nil {
				err = statErr
				break
			}
			written[name] = file{Mode: fi.Mode().Perm(), Size: fi.Size(), Time: fi.ModTime().UnixNano()}
		}
	}
	if err == nil {
		err = commit()
	}
	if err == nil {
		r.Backup = backup
		if r.Deleted == 0 && !slices.ContainsFunc(r.changes, func(name string) bool { _, ok := r.before[name]; return ok }) {
			_ = os.RemoveAll(backup) // only brought files back: nothing in it
			r.Backup = ""
		}
		r.store.pruneRecoveries()
		return nil
	}
	incomplete := false
	for _, name := range slices.Backward(done) {
		if check(root, name, written) != nil || put(root, name, r.before, filepath.Join(backup, filepath.FromSlash(name))) != nil {
			incomplete = true
			continue
		}
		if f, ok := r.before[name]; ok {
			at := time.Unix(0, f.Time)
			_ = root.Chtimes(filepath.FromSlash(name), at, at)
		}
	}
	if incomplete {
		return fmt.Errorf("%w；部分文件没能放回，原来的文件备份在 %s", err, backup)
	}
	_ = os.RemoveAll(backup)
	return err
}

// pruneRecoveries keeps the latest copies; their names begin with the time.
func (s Store) pruneRecoveries() {
	dir := filepath.Join(s.base(), recoveryDir)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries[:max(len(entries)-keepRecoveries, 0)] {
		_ = os.RemoveAll(filepath.Join(dir, e.Name()))
	}
}

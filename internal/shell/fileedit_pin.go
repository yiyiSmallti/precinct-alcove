package shell

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
)

// errFileMoved is what reading or saving says when the path no longer leads
// to the place it led to when the file was opened.
var errFileMoved = errors.New("文件位置已改变，或已被替换为链接等非普通文件")

// filePin is the place on disk a path led to when it was opened. A task may
// swap the file, or a folder above it, for a link at any time, so the path
// alone does not say what a later read or save touches.
type filePin struct {
	path   string      // as opened
	target string      // path with its links resolved
	dir    os.FileInfo // target's folder
}

// resolveFile is where path leads now. A file that is gone resolves through
// its folder; a link that leads nowhere does not resolve.
func resolveFile(path string) (string, error) {
	target, err := filepath.EvalSymlinks(path)
	if err == nil {
		return target, nil
	}
	st, lerr := os.Lstat(path)
	switch {
	case lerr == nil && st.Mode().IsRegular():
		// Some Windows volumes cannot be resolved. The folder's identity is
		// still compared on every use.
		return path, nil
	case os.IsNotExist(lerr):
		dir, derr := filepath.EvalSymlinks(filepath.Dir(path))
		if derr != nil {
			return "", derr
		}
		return filepath.Join(dir, filepath.Base(path)), nil
	case lerr != nil:
		return "", lerr
	}
	return "", errFileMoved
}

// pinFile pins path to where it leads now, following links: a link in the
// file tree is edited through to its target.
func pinFile(path string) (*filePin, error) {
	target, err := resolveFile(path)
	if err != nil {
		return nil, err
	}
	dir, err := os.Stat(filepath.Dir(target))
	if err != nil {
		return nil, err
	}
	return &filePin{path: path, target: target, dir: dir}, nil
}

// pinFileIn pins a regular file that must be inside root, by the identity of
// its folder as reached without leaving root.
func pinFileIn(root, path string) (*filePin, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, errFileMoved
	}
	p, err := pinFile(path)
	if err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	dir, err := r.Stat(filepath.Dir(rel))
	if err != nil {
		return nil, err
	}
	st, err := r.Lstat(rel)
	if err != nil {
		return nil, err
	}
	got, err := p.stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || !os.SameFile(dir, p.dir) || !os.SameFile(st, got) {
		return nil, errFileMoved
	}
	return p, nil
}

// open opens the pinned folder, provided the path still leads to the pinned
// file. All further access goes through the folder's handle, so a swap after
// this cannot redirect it.
func (p *filePin) open() (*os.Root, string, error) {
	target, err := resolveFile(p.path)
	if err != nil {
		return nil, "", err
	}
	if target != p.target {
		return nil, "", errFileMoved
	}
	r, err := os.OpenRoot(filepath.Dir(p.target))
	if err != nil {
		return nil, "", err
	}
	if dir, err := r.Stat("."); err != nil || !os.SameFile(dir, p.dir) {
		r.Close()
		return nil, "", errFileMoved
	}
	return r, filepath.Base(p.target), nil
}

// stat describes the pinned file, which must be a regular one.
func (p *filePin) stat() (os.FileInfo, error) {
	r, name, err := p.open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return regularIn(r, name)
}

func regularIn(r *os.Root, name string) (os.FileInfo, error) {
	st, err := r.Lstat(name)
	if err == nil && !st.Mode().IsRegular() {
		return nil, errFileMoved
	}
	return st, err
}

// read is the pinned file's content, of at most limit bytes.
func (p *filePin) read(limit int) ([]byte, error) {
	r, name, err := p.open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	want, err := regularIn(r, name)
	if err != nil {
		return nil, err
	}
	f, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(want, st) {
		return nil, errFileMoved
	}
	return readLimited(f, limit)
}

// write puts data in the pinned file through a temporary file in the same
// folder, synced and renamed into place, so a half-written file is never
// read. It asks still once more right before the rename, which replaces the
// name itself: a link put there meanwhile is never followed.
func (p *filePin) write(data []byte, still func() error) error {
	r, name, err := p.open()
	if err != nil {
		return err
	}
	defer r.Close()
	mode := os.FileMode(0o644)
	old, err := regularIn(r, name)
	if err == nil {
		mode = old.Mode()
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp := ".alcove-" + rand.Text()
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		_ = r.Chmod(tmp, mode)
		err = still()
	}
	if err == nil {
		err = r.Rename(tmp, name)
	}
	if err != nil {
		_ = r.Remove(tmp)
	}
	return err
}

// openViewerFile opens a file of the 查看改动 page, pinned to where it was
// inside root when the user asked for it.
func (s *Shell) openViewerFile(ws, root, path string) error {
	pin, err := pinFileIn(root, path)
	if err != nil {
		return err
	}
	s.openPinned(ws, path, pin)
	return nil
}

// keepEdit brings path's tab to the front as it is when the file is being
// edited there, rather than have a new preview replace the buffer.
func (st *sideState) keepEdit(path string) bool {
	id := fileTabID(path)
	t, fp := st.find(id), st.preview(id)
	if t == nil || fp == nil || fp.edit == nil {
		return false
	}
	st.tab(*t)
	return true
}

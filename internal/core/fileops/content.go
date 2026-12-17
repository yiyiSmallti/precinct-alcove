package fileops

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Reading and writing the files of a Root for someone who may only reach what
// is in it: links are followed inside, never out.

// ErrChanged is returned for a write over a file that is not as the writer
// last saw it.
var ErrChanged = errors.New("文件已被修改")

// ErrTooLarge is returned for a file over the limit asked for.
var ErrTooLarge = errors.New("文件太大")

// Sum names a content, for WriteFile.
func Sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// Inside returns where path really is, every link followed, and the same from
// the root, "." for the root itself. What is outside, or Git's own data, is
// refused.
func (r *Root) Inside(path string) (real, rel string, err error) {
	if !filepath.IsAbs(path) {
		return "", "", ErrOutside
	}
	real, err = filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", "", err
	}
	if real != r.real && !isSubpath(r.real, real) {
		return "", "", ErrOutside
	}
	if err := r.notGit(real); err != nil {
		return "", "", err
	}
	rel, err = filepath.Rel(r.real, real)
	return real, rel, err
}

// ReadFile reads the regular file at path, of at most limit bytes.
func (r *Root) ReadFile(path string, limit int64) ([]byte, error) {
	_, rel, err := r.Inside(path)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(r.real)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, _, err := readIn(root, rel, limit)
	return data, err
}

// readIn reads a file through the root's handle, so that a link put in its
// way meanwhile cannot lead out.
func readIn(root *os.Root, rel string, limit int64) ([]byte, os.FileInfo, error) {
	want, err := root.Lstat(rel)
	if err != nil {
		return nil, nil, err
	}
	if !want.Mode().IsRegular() {
		return nil, nil, errors.New("这不是普通文件，不能打开")
	}
	if want.Size() > limit {
		return nil, nil, fmt.Errorf("%w（超过 %d MiB）", ErrTooLarge, limit>>20)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if got, err := f.Stat(); err != nil {
		return nil, nil, err
	} else if !os.SameFile(want, got) {
		return nil, nil, ErrChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%w（超过 %d MiB）", ErrTooLarge, limit>>20)
	}
	return data, want, err
}

// WriteFile puts data in the file at path, provided its content is still the
// one base names (Sum). With force it writes over whatever is there, and
// makes the file anew when it is gone. A link is written through to its file.
func (r *Root) WriteFile(path string, data []byte, base string, force bool) error {
	_, rel, err := r.Inside(path)
	if errors.Is(err, os.ErrNotExist) && force {
		if _, lerr := os.Lstat(path); lerr == nil {
			return ErrOutside // a link that leads nowhere
		}
		name := filepath.Base(path)
		if err := ValidateEntryName(name); err != nil {
			return err
		}
		var dir string
		if _, dir, err = r.Inside(filepath.Dir(path)); err == nil {
			rel = filepath.Join(dir, name)
		}
	}
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.real)
	if err != nil {
		return err
	}
	defer root.Close()
	// still checks that nothing else wrote the file, and gives its mode.
	still := func() (os.FileMode, error) {
		if force {
			st, err := root.Lstat(rel)
			switch {
			case errors.Is(err, os.ErrNotExist):
				return 0o644, nil
			case err != nil:
				return 0, err
			case !st.Mode().IsRegular():
				return 0, errors.New("这不是普通文件，不能保存")
			}
			return st.Mode().Perm(), nil
		}
		now, st, err := readIn(root, rel, MaxWriteBytes)
		if errors.Is(err, ErrTooLarge) || err == nil && Sum(now) != base {
			return 0, ErrChanged
		}
		if err != nil {
			return 0, err
		}
		return st.Mode().Perm(), nil
	}
	mode, err := still()
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(rel), ".alcove-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		_ = root.Chmod(tmp, mode)
		_, err = still()
	}
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// MaxWriteBytes is the largest file WriteFile compares before writing over.
const MaxWriteBytes = 16 << 20

// GitStatusData is a GitStatusMap to send to another device: without the
// folder, which is elsewhere there.
type GitStatusData struct {
	Prefix  string                   `json:"prefix,omitempty"`
	Files   map[string]GitFileStatus `json:"files,omitempty"`
	Folders map[string]GitFileStatus `json:"folders,omitempty"`
}

// Data is m to send.
func (m *GitStatusMap) Data() *GitStatusData {
	if m == nil {
		return nil
	}
	return &GitStatusData{Prefix: m.prefix, Files: m.files, Folders: m.folders}
}

// Keep drops what keep refuses, by its path from the folder asked about.
func (d *GitStatusData) Keep(keep func(rel string) bool) {
	if d == nil {
		return
	}
	for _, m := range []map[string]GitFileStatus{d.Files, d.Folders} {
		for p := range m {
			if rel, err := filepath.Rel(filepath.FromSlash("/"+d.Prefix), filepath.FromSlash("/"+p)); err != nil || !keep(filepath.ToSlash(rel)) {
				delete(m, p)
			}
		}
	}
}

// Map is d for the folder dir, where its files are shown.
func (d *GitStatusData) Map(dir string) *GitStatusMap {
	if d == nil {
		return nil
	}
	return &GitStatusMap{dir: filepath.Clean(dir), prefix: d.Prefix, files: d.Files, folders: d.Folders}
}

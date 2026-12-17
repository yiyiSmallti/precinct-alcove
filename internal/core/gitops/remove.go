package gitops

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
)

// removeReviewed rechecks the reviewed file after any slow reset/restore.
// Rename into a private sibling directory before unlinking so a concurrent
// atomic save cannot swap a new file into the path we are about to delete.
func (s *Snapshot) removeReviewed(root *os.Root, name string) error {
	if err := s.checkFile(name); err != nil {
		return err
	}
	path := filepath.FromSlash(name)
	want := s.files[name]
	matches := func(path string) bool {
		got, err := root.Lstat(path)
		return err == nil && want != nil && os.SameFile(want, got) &&
			got.Mode() == want.Mode() && got.Size() == want.Size() && got.ModTime().Equal(want.ModTime())
	}
	if !matches(path) {
		return errChanged
	}
	dir := filepath.Join(filepath.Dir(path), ".alcove-discard-"+rand.Text())
	if err := root.Mkdir(dir, 0700); err != nil {
		return err
	}
	defer root.Remove(dir)
	moved := filepath.Join(dir, "file")
	if err := root.Rename(path, moved); err != nil {
		return err
	}
	if matches(moved) {
		if err := root.Remove(moved); err == nil {
			return nil
		}
	}
	// Link never overwrites a new save at the original path.
	if err := root.Link(moved, path); err == nil {
		if err := root.Remove(moved); err == nil {
			return errChanged
		}
	}
	return fmt.Errorf("未能丢弃 %s，文件已保留在 %s", name, moved)
}

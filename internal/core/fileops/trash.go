package fileops

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	"unicode/utf16"
)

const (
	// Where the disk cannot clone, only items this small are copied for undo,
	// and all those of one Root together.
	maxBackupBytes   = 64 << 20
	maxBackupEntries = 2000
)

// Trash moves the item at path to the system's trash with trash. A copy is
// kept aside to put it back, as macOS does not tell where in the Trash the
// item went; Change.Undo is nil when there is none.
func (r *Root) Trash(path string, trash func(string) error) (Change, error) {
	if trash == nil {
		return Change{}, errors.New("这台电脑上不能移到废纸篓")
	}
	src, err := r.resolve(path)
	if err != nil {
		return Change{}, err
	}
	if _, err := os.Lstat(src); err != nil {
		return Change{}, err
	}
	backup := r.backupItem(src)
	forget := func() {
		if backup != "" {
			_ = os.RemoveAll(filepath.Dir(backup))
		}
	}
	began := time.Now()
	if err := trash(src); err != nil {
		forget()
		return Change{}, err
	}
	if _, err := os.Lstat(src); err == nil {
		forget()
		return Change{}, fmt.Errorf("「%s」没有移到废纸篓", filepath.Base(src))
	}
	c := Change{Path: path, Forget: forget}
	if backup == "" && !hasRecycleBin {
		return c, nil
	}
	c.Undo = func() error {
		if _, err := os.Lstat(src); err == nil {
			return fmt.Errorf("原来的位置又有「%s」了，没有放回", filepath.Base(src))
		}
		if _, err := os.Stat(filepath.Dir(src)); err != nil {
			return errors.New("原来的文件夹已经不在了，请从废纸篓里放回")
		}
		if hasRecycleBin {
			if err := restoreRecycled(src, began); err == nil {
				forget()
				return nil
			}
		}
		if backup == "" {
			return errors.New("没有找到删除的内容，请从回收站里还原")
		}
		if err := copyItem(backup, src); err != nil {
			return err
		}
		forget()
		return nil
	}
	return c, nil
}

// backupItem copies the item at src to a folder only the user can read and
// returns the copy, or "" when it could not.
func (r *Root) backupItem(src string) string {
	dir, err := os.MkdirTemp("", "alcove-undo-")
	if err != nil {
		return ""
	}
	dst := filepath.Join(dir, "item")
	if err := clone(src, dst); err == nil {
		return dst
	}
	if !r.smallItem(src) {
		_ = os.RemoveAll(dir)
		return ""
	}
	if _, err := copyEntry(src, dst); err != nil {
		_ = os.RemoveAll(dir)
		return ""
	}
	return dst
}

// smallItem reports whether the item at path may still be copied, and counts
// it when it may.
func (r *Root) smallItem(path string) bool {
	bytes, entries := r.keptBytes, r.keptEntries
	small := true
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			small = false
			return fs.SkipAll
		}
		entries++
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				bytes += info.Size()
			}
		}
		if entries > maxBackupEntries || bytes > maxBackupBytes {
			small = false
			return fs.SkipAll
		}
		return nil
	})
	if small {
		r.keptBytes, r.keptEntries = bytes, entries
	}
	return small
}

// recycledItem reads the record ("$I…") Windows keeps of an item in the
// Recycle Bin: where it was and when it was deleted.
func recycledItem(b []byte) (path string, deleted time.Time, ok bool) {
	if len(b) < 24 {
		return "", time.Time{}, false
	}
	version := binary.LittleEndian.Uint64(b)
	// A FILETIME counts 100 ns from 1601.
	ft := int64(binary.LittleEndian.Uint64(b[16:]))
	deleted = time.Unix(0, (ft-116444736000000000)*100)
	b = b[24:]
	if version == 2 {
		if len(b) < 4 {
			return "", time.Time{}, false
		}
		n := int(binary.LittleEndian.Uint32(b))
		b = b[4:]
		if n < 0 || n > len(b)/2 {
			return "", time.Time{}, false
		}
		b = b[:n*2]
	} else if version != 1 {
		return "", time.Time{}, false
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		c := binary.LittleEndian.Uint16(b[i:])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(utf16.Decode(u)), deleted, len(u) > 0
}

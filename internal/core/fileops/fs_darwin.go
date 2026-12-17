package fileops

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const hasRecycleBin = false

// errOtherDisk is the system's error for a rename from one disk to another.
const errOtherDisk = unix.EXDEV

func restoreRecycled(string, time.Time) error { return errors.ErrUnsupported }

// clone copies src, a file or a whole folder, without copying its data; dst
// must not exist.
func clone(src, dst string) error {
	if err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW); err != nil {
		return &os.LinkError{Op: "clone", Old: src, New: dst, Err: err}
	}
	return nil
}

func renameNoReplace(src, dst string) error {
	err := unix.RenamexNp(src, dst, unix.RENAME_EXCL)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
		return renameChecked(src, dst)
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}

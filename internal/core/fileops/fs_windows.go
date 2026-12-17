package fileops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const hasRecycleBin = true

// errOtherDisk is the system's error for a rename from one disk to another.
// Windows has an error of its own for it, which syscall.EXDEV is not.
const errOtherDisk = windows.ERROR_NOT_SAME_DEVICE

// restoreRecycled puts back the item deleted from path at or after began,
// out of the Recycle Bin of its drive.
func restoreRecycled(path string, began time.Time) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	bin := filepath.Join(filepath.VolumeName(path)+`\`, "$Recycle.Bin", user.User.Sid.String())
	entries, err := os.ReadDir(bin)
	if err != nil {
		return err
	}
	var record, item string
	var newest time.Time
	for _, e := range entries {
		id, ok := strings.CutPrefix(e.Name(), "$I")
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(bin, e.Name()))
		if err != nil {
			continue
		}
		was, at, ok := recycledItem(b)
		if !ok || !strings.EqualFold(was, path) || at.Before(began.Add(-5*time.Second)) || at.Before(newest) {
			continue
		}
		record, item, newest = filepath.Join(bin, e.Name()), filepath.Join(bin, "$R"+id), at
	}
	if item == "" {
		return os.ErrNotExist
	}
	if err := renameNoReplace(item, path); err != nil {
		return err
	}
	_ = os.Remove(record)
	return nil
}

func clone(string, string) error { return errors.ErrUnsupported }

func renameNoReplace(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	// Without MOVEFILE_REPLACE_EXISTING it fails when dst exists.
	if err := windows.MoveFileEx(from, to, 0); err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}

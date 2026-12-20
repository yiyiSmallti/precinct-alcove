//go:build !darwin && !windows

package fileops

import (
	"errors"
	"syscall"
	"time"
)

const hasRecycleBin = false

// errOtherDisk is the system's error for a rename from one disk to another.
const errOtherDisk = syscall.EXDEV

func restoreRecycled(string, time.Time) error { return errors.ErrUnsupported }

func clone(string, string) error { return errors.ErrUnsupported }

func renameNoReplace(src, dst string) error { return renameChecked(src, dst) }

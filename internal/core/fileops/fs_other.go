//go:build !darwin && !windows

package fileops

import (
	"errors"
	"time"
)

const hasRecycleBin = false

func restoreRecycled(string, time.Time) error { return errors.ErrUnsupported }

func clone(string, string) error { return errors.ErrUnsupported }

func renameNoReplace(src, dst string) error { return renameChecked(src, dst) }

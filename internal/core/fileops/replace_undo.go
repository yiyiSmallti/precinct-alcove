package fileops

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// ReplaceUndo takes back a replacement: it keeps what every file it changed
// had before, in a folder only the user can read.
type ReplaceUndo struct {
	root  *Root
	dir   string // where the texts are kept
	made  int    // how many were kept so far, for their names
	files []replacedFile
}

type replacedFile struct {
	path, rel string
	kept      string // the copy of what it had before
	matches   int
	after     [sha256.Size]byte // what the replacement left in it
}

// keep puts data aside before the file it is from is written.
func (u *ReplaceUndo) keep(data []byte) (string, error) {
	if u.dir == "" {
		dir, err := os.MkdirTemp("", "alcove-undo-")
		if err != nil {
			return "", err
		}
		u.dir = dir
	}
	u.made++
	p := filepath.Join(u.dir, fmt.Sprint(u.made))
	if err := os.WriteFile(p, data, 0o600); err != nil {
		_ = os.Remove(p)
		return "", err
	}
	return p, nil
}

// Files is how many files can still be taken back.
func (u *ReplaceUndo) Files() int { return len(u.files) }

// Forget drops what was kept.
func (u *ReplaceUndo) Forget() {
	if u.dir != "" {
		_ = os.RemoveAll(u.dir)
	}
	u.dir, u.files = "", nil
}

// Undo puts back what the files had before the replacement. A file that
// changed since, or is gone, is skipped and given up; one that busy gives a
// reason to leave alone, or that could not be written, is skipped too but can
// be taken back by another Undo.
func (u *ReplaceUndo) Undo(ctx context.Context, busy func(path string) string) ReplaceOutcome {
	var out ReplaceOutcome
	var left []replacedFile
	for _, f := range u.files {
		reason, again := "", false
		if ctx.Err() != nil {
			reason, again = "已停止", true
		} else if busy != nil {
			reason = busy(f.path)
			again = reason != ""
		}
		if reason == "" {
			err := u.restore(f)
			switch {
			case err == nil:
			case errors.Is(err, errEditedSince):
				reason = err.Error()
			case errors.Is(err, os.ErrNotExist):
				reason = "文件已经不在原来的位置"
			default:
				reason, again = err.Error(), true
			}
		}
		if again {
			left = append(left, f)
		}
		if reason != "" {
			out.Skipped = append(out.Skipped, ReplaceSkip{f.rel, reason})
			continue
		}
		_ = os.Remove(f.kept)
		out.Changed = append(out.Changed, f.path)
		out.Matches += f.matches
	}
	if u.files = left; len(left) == 0 {
		u.Forget()
	}
	return out
}

var errEditedSince = errors.New("替换之后文件又改过")

func (u *ReplaceUndo) restore(f replacedFile) error {
	before, err := os.ReadFile(f.kept)
	if err != nil {
		return errors.New("没能读到替换前的内容")
	}
	real, err := u.root.resolve(f.path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(real)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errEditedSince
	}
	now, err := os.ReadFile(real)
	if err != nil {
		return err
	}
	if sha256.Sum256(now) != f.after {
		return errEditedSince
	}
	return rewrite(real, info, before, errEditedSince)
}

// rewrite gives the file at real, which was as info when it was read, the
// text b, or returns changed when something else saved it meanwhile.
func rewrite(real string, info os.FileInfo, b []byte, changed error) error {
	if info.Mode().Perm()&0o200 == 0 {
		return errors.New("文件是只读的")
	}
	if now, err := os.Lstat(real); err != nil || !os.SameFile(info, now) || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime()) {
		return changed
	}
	return fsutil.WriteFile(real, b, info.Mode().Perm())
}

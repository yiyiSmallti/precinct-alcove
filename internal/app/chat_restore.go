package app

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
)

// ErrRestoring is why a remote prompt to a folder whose files are being
// restored is refused.
var ErrRestoring = errors.New("正在还原文件，请稍后再发")

// restoreDirs are the folders whose files a rewind is putting back. Both
// the window and remote prompts consult it.
type restoreDirs struct {
	mu   sync.Mutex
	dirs map[string]int
}

func canonDir(dir string) string {
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	for p := dir; ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			if rel, err := filepath.Rel(p, dir); err == nil {
				return filepath.Join(real, rel)
			}
			break
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return dir
}

// DirsOverlap reports whether a and b are the same folder or one contains
// the other, after resolving links.
func DirsOverlap(a, b string) bool {
	a, b = canonDir(a), canonDir(b)
	if a == "" || b == "" {
		return false
	}
	inside := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
	}
	return inside(a, b) || inside(b, a)
}

// BeginFileRestore marks dir as being restored until the returned function
// runs.
func (a *App) BeginFileRestore(dir string) func() {
	dir = canonDir(dir)
	if a == nil || dir == "" {
		return func() {}
	}
	a.restoring.mu.Lock()
	if a.restoring.dirs == nil {
		a.restoring.dirs = map[string]int{}
	}
	a.restoring.dirs[dir]++
	a.restoring.mu.Unlock()
	return sync.OnceFunc(func() {
		a.restoring.mu.Lock()
		if a.restoring.dirs[dir]--; a.restoring.dirs[dir] <= 0 {
			delete(a.restoring.dirs, dir)
		}
		a.restoring.mu.Unlock()
	})
}

// RestoringFiles reports whether files in dir, or a folder containing it or
// inside it, are being restored.
func (a *App) RestoringFiles(dir string) bool {
	if a == nil {
		return false
	}
	a.restoring.mu.Lock()
	defer a.restoring.mu.Unlock()
	for d := range a.restoring.dirs {
		if DirsOverlap(d, dir) {
			return true
		}
	}
	return false
}

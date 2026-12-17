package fileops

import (
	"path/filepath"
	"sync"
	"time"
)

const (
	watchBatchLeading  = 75 * time.Millisecond
	watchBatchInterval = 100 * time.Millisecond
)

// DirWatcher watches a set of active (expanded) directories and notifies
// onChange with coalesced batches of changed directory paths (using Orca's
// 75ms leading / 100ms cadence window so rapid agent writes don't thrash).
type DirWatcher struct {
	mu       sync.Mutex
	closed   bool
	dirs     map[string]bool
	onChange func(dirs []string)

	// Coalescing state.
	pending   map[string]bool
	timer     *time.Timer
	lastFlush time.Time

	backend dirWatchBackend
}

type dirWatchBackend interface {
	Sync(dirs []string)
	Close()
}

// NewDirWatcher creates a directory watcher invoking onChange whenever any
// watched directory changes.
func NewDirWatcher(onChange func(dirs []string)) *DirWatcher {
	w := &DirWatcher{
		dirs:     map[string]bool{},
		pending:  map[string]bool{},
		onChange: onChange,
	}
	w.backend = newDirWatchBackend(w.emit)
	return w
}

// SetDirs updates the active set of directories to watch.
func (w *DirWatcher) SetDirs(dirs []string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	next := make(map[string]bool, len(dirs))
	cleanList := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if d == "" {
			continue
		}
		c := filepath.Clean(d)
		if !next[c] {
			next[c] = true
			cleanList = append(cleanList, c)
		}
	}
	if sameStringSet(w.dirs, next) {
		w.mu.Unlock()
		return
	}
	w.dirs = next
	b := w.backend
	w.mu.Unlock()
	if b != nil {
		b.Sync(cleanList)
	}
}

// Close stops watching and frees OS resources.
func (w *DirWatcher) Close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	b := w.backend
	w.backend = nil
	w.mu.Unlock()
	if b != nil {
		b.Close()
	}
}

func (w *DirWatcher) emit(dir string) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.pending[filepath.Clean(dir)] = true
	if w.timer == nil {
		delay := watchBatchLeading
		if !w.lastFlush.IsZero() {
			since := time.Since(w.lastFlush)
			if rem := watchBatchInterval - since; rem > delay {
				delay = rem
			}
			if delay > watchBatchInterval {
				delay = watchBatchInterval
			}
		}
		w.timer = time.AfterFunc(delay, w.flush)
	}
	w.mu.Unlock()
}

func (w *DirWatcher) flush() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.timer = nil
	if len(w.pending) == 0 {
		w.mu.Unlock()
		return
	}
	dirs := make([]string, 0, len(w.pending))
	for d := range w.pending {
		dirs = append(dirs, d)
	}
	w.pending = map[string]bool{}
	w.lastFlush = time.Now()
	cb := w.onChange
	w.mu.Unlock()
	if cb != nil {
		cb(dirs)
	}
}

func sameStringSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

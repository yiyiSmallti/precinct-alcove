//go:build windows

package fileops

import (
	"sync"

	"golang.org/x/sys/windows"
)

type winDirWatch struct {
	dir    string
	handle windows.Handle
	stop   windows.Handle
	done   chan struct{}
}

type windowsWatchBackend struct {
	mu      sync.Mutex
	closed  bool
	watches map[string]*winDirWatch
	onEvent func(dir string)
}

func newDirWatchBackend(onEvent func(dir string)) dirWatchBackend {
	return &windowsWatchBackend{
		watches: map[string]*winDirWatch{},
		onEvent: onEvent,
	}
}

func (b *windowsWatchBackend) Sync(dirs []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	want := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		want[d] = true
	}
	for p, w := range b.watches {
		if !want[p] {
			delete(b.watches, p)
			b.stopOne(w)
		}
	}
	for p := range want {
		if _, ok := b.watches[p]; ok {
			continue
		}
		if w := b.startOne(p); w != nil {
			b.watches[p] = w
		}
	}
}

func (b *windowsWatchBackend) startOne(dir string) *winDirWatch {
	const filter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
		windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_LAST_WRITE
	h, err := windows.FindFirstChangeNotification(dir, false, filter)
	if err != nil || h == windows.InvalidHandle {
		return nil
	}
	stopEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.FindCloseChangeNotification(h)
		return nil
	}
	w := &winDirWatch{dir: dir, handle: h, stop: stopEv, done: make(chan struct{})}
	go func() {
		defer close(w.done)
		defer windows.FindCloseChangeNotification(w.handle)
		defer windows.CloseHandle(w.stop)
		handles := []windows.Handle{w.handle, w.stop}
		for {
			ev, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
			if err != nil || ev != windows.WAIT_OBJECT_0 {
				return
			}
			b.onEvent(w.dir)
			if err := windows.FindNextChangeNotification(w.handle); err != nil {
				return
			}
		}
	}()
	return w
}

func (b *windowsWatchBackend) stopOne(w *winDirWatch) {
	_ = windows.SetEvent(w.stop)
	<-w.done
}

func (b *windowsWatchBackend) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	list := make([]*winDirWatch, 0, len(b.watches))
	for p, w := range b.watches {
		delete(b.watches, p)
		list = append(list, w)
	}
	b.mu.Unlock()
	for _, w := range list {
		b.stopOne(w)
	}
}

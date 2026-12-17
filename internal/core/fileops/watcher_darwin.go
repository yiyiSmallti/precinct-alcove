//go:build darwin

package fileops

import (
	"os"
	"sync"
	"syscall"
)

const maxKqueueWatchDirs = 256

type kqueueBackend struct {
	mu      sync.Mutex
	kq      int
	closed  bool
	byPath  map[string]int
	byFD    map[int]string
	onEvent func(dir string)
	done    chan struct{}
}

func newDirWatchBackend(onEvent func(dir string)) dirWatchBackend {
	kq, err := syscall.Kqueue()
	if err != nil {
		return newPollWatchBackend(onEvent)
	}
	b := &kqueueBackend{
		kq:      kq,
		byPath:  map[string]int{},
		byFD:    map[int]string{},
		onEvent: onEvent,
		done:    make(chan struct{}),
	}
	go b.loop()
	return b
}

func (b *kqueueBackend) Sync(dirs []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	want := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		if len(want) >= maxKqueueWatchDirs {
			break
		}
		want[d] = true
	}
	// Close removed directory descriptors (kqueue automatically removes closed fds).
	for p, fd := range b.byPath {
		if !want[p] {
			delete(b.byPath, p)
			delete(b.byFD, fd)
			_ = syscall.Close(fd)
		}
	}
	// Open and register newly watched directories.
	for p := range want {
		if _, ok := b.byPath[p]; ok {
			continue
		}
		fd, err := syscall.Open(p, syscall.O_EVTONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			continue
		}
		ev := syscall.Kevent_t{
			Ident:  uint64(fd),
			Filter: syscall.EVFILT_VNODE,
			Flags:  syscall.EV_ADD | syscall.EV_ENABLE | syscall.EV_CLEAR,
			Fflags: syscall.NOTE_WRITE | syscall.NOTE_RENAME | syscall.NOTE_DELETE | syscall.NOTE_ATTRIB | syscall.NOTE_EXTEND,
		}
		if _, err := syscall.Kevent(b.kq, []syscall.Kevent_t{ev}, nil, nil); err != nil {
			_ = syscall.Close(fd)
			continue
		}
		b.byPath[p] = fd
		b.byFD[fd] = p
	}
}

func (b *kqueueBackend) loop() {
	defer close(b.done)
	events := make([]syscall.Kevent_t, 32)
	for {
		n, err := syscall.Kevent(b.kq, nil, events, nil)
		if err != nil {
			if err == syscall.EINTR {
				continue
			}
			return
		}
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return
		}
		var hit []string
		for i := 0; i < n; i++ {
			fd := int(events[i].Ident)
			if p, ok := b.byFD[fd]; ok {
				hit = append(hit, p)
				// If the watched directory itself was deleted/renamed, drop its fd.
				if events[i].Fflags&(syscall.NOTE_DELETE|syscall.NOTE_RENAME) != 0 {
					delete(b.byFD, fd)
					delete(b.byPath, p)
					_ = syscall.Close(fd)
				}
			}
		}
		cb := b.onEvent
		b.mu.Unlock()
		for _, p := range hit {
			cb(p)
		}
	}
}

func (b *kqueueBackend) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	for p, fd := range b.byPath {
		delete(b.byPath, p)
		delete(b.byFD, fd)
		_ = syscall.Close(fd)
	}
	kq := b.kq
	b.kq = -1
	b.mu.Unlock()
	if kq >= 0 {
		_ = syscall.Close(kq)
	}
	<-b.done
}

// Keep unused os import out — check if poll fallback is needed in watcher_poll.go.
var _ = os.Stat

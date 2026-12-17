package fileops

import (
	"os"
	"sync"
	"time"
)

type pollWatchBackend struct {
	mu      sync.Mutex
	closed  bool
	dirs    map[string]string
	onEvent func(dir string)
	stop    chan struct{}
	done    chan struct{}
}

func newPollWatchBackend(onEvent func(dir string)) dirWatchBackend {
	b := &pollWatchBackend{
		dirs:    map[string]string{},
		onEvent: onEvent,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go b.loop()
	return b
}

func (b *pollWatchBackend) Sync(dirs []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	next := make(map[string]string, len(dirs))
	for _, d := range dirs {
		if prev, ok := b.dirs[d]; ok {
			next[d] = prev
		} else {
			next[d] = dirSignature(d)
		}
	}
	b.dirs = next
}

func (b *pollWatchBackend) loop() {
	defer close(b.done)
	tick := time.NewTicker(800 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-b.stop:
			return
		case <-tick.C:
			b.mu.Lock()
			if b.closed {
				b.mu.Unlock()
				return
			}
			var changed []string
			for d, prev := range b.dirs {
				sig := dirSignature(d)
				if sig != prev {
					b.dirs[d] = sig
					changed = append(changed, d)
				}
			}
			cb := b.onEvent
			b.mu.Unlock()
			for _, d := range changed {
				cb(d)
			}
		}
	}
}

func (b *pollWatchBackend) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	close(b.stop)
	b.mu.Unlock()
	<-b.done
}

func dirSignature(dir string) string {
	info, err := os.Stat(dir)
	if err != nil {
		return "err"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return info.ModTime().String()
	}
	return info.ModTime().String() + "|" + string(rune(len(entries)))
}

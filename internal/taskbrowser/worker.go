package taskbrowser

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// A worker belongs to exactly one Browser (one authenticated Index process).
// Park at most one per task, never retaining more than three overall.
// A different task can evict an idle worker immediately, never borrow it.
const idleTimeout = 15 * time.Second

var slots = make(chan struct{}, 3)
var pool = struct {
	sync.Mutex
	active int
	idle   map[*Browser]*worker
}{idle: make(map[*Browser]*worker)}

type worker struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   io.ReadCloser
	done  chan struct{}
	timer *time.Timer
}

func (b *Browser) checkout(ctx context.Context) (*worker, error) {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	pool.Lock()
	// Close locks the same pool after canceling the lifetime, so no new
	// worker can be registered after it starts waiting for cleanup.
	if b.life.Err() != nil || ctx.Err() != nil {
		pool.Unlock()
		<-slots
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, os.ErrClosed
	}
	w := pool.idle[b]
	if w != nil {
		delete(pool.idle, b)
		w.timer.Stop()
		select {
		case <-w.done:
			w.stop()
			w = nil
		default:
		}
	}
	if w == nil {
		if pool.active+len(pool.idle) == cap(slots) {
			for owner, old := range pool.idle {
				delete(pool.idle, owner)
				old.timer.Stop()
				old.stop()
				break
			}
		}
		b.workers.Add(1)
	}
	pool.active++
	pool.Unlock()
	if w != nil {
		return w, nil
	}
	w, err := b.start(ctx)
	if err != nil {
		b.workers.Done()
		b.release(nil, false)
	}
	return w, err
}

func (b *Browser) release(w *worker, reuse bool) {
	pool.Lock()
	defer pool.Unlock()
	pool.active--
	<-slots
	if w == nil {
		return
	}
	if !reuse || b.life.Err() != nil || pool.idle[b] != nil {
		w.stop()
		return
	}
	pool.idle[b] = w
	// An old callback may already be waiting on the lock when this worker
	// is checked out and parked again. Only retire its own idle period.
	var timer *time.Timer
	timer = time.AfterFunc(idleTimeout, func() {
		pool.Lock()
		defer pool.Unlock()
		if pool.idle[b] == w && w.timer == timer {
			delete(pool.idle, b)
			w.stop()
		}
	})
	w.timer = timer
}

func (b *Browser) discardIdle() {
	pool.Lock()
	defer pool.Unlock()
	if w := pool.idle[b]; w != nil {
		delete(pool.idle, b)
		w.timer.Stop()
		w.stop()
	}
}

func (b *Browser) start(ctx context.Context) (*worker, error) {
	tmp, err := os.MkdirTemp("", "alcove-html-")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(b.node, "--input-type=commonjs", "-e", driver, filepath.Join(b.modules, "playwright-core"))
	cmd.Dir = tmp
	cmd.Env, err = workerEnvironment(ctx, tmp)
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	// Keep the read end valid while Wait reaps a driver that died while idle.
	out, writer, err := os.Pipe()
	if err != nil {
		in.Close()
		os.RemoveAll(tmp)
		return nil, err
	}
	cmd.Stdout = writer
	err = cmd.Start()
	writer.Close()
	if err != nil {
		in.Close()
		out.Close()
		os.RemoveAll(tmp)
		return nil, err
	}
	w := &worker{cmd: cmd, in: in, out: out, done: make(chan struct{})}
	go func() {
		defer b.workers.Done()
		cmd.Wait()
		os.RemoveAll(tmp)
		close(w.done)
	}()
	return w, nil
}

// Give the driver a chance to clean up the Chromium group it launched.
// Never make a screenshot wait on browser shutdown.
func (w *worker) stop() {
	w.in.Close()
	w.out.Close()
	go func() {
		select {
		case <-w.done:
		case <-time.After(time.Second):
			w.abort()
		}
	}()
}

func (w *worker) abort() {
	w.cmd.Process.Signal(os.Interrupt)
	select {
	case <-w.done:
	case <-time.After(time.Second):
		w.cmd.Process.Kill()
	}
}

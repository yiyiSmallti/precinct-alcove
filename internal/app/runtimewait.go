package app

import (
	"context"
	"sync"
	"time"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The runtime waits (queue-friction-fixes 5): a prompt that needs the
// workspace's runtime restarted on a new spec (another model route, other
// plugin packages, another permission cap, another read-only policy) while
// that runtime still runs other tasks does not fail. It waits here, the
// runtime goes when its tasks are done, and the prompt goes in then, on the
// new spec, without the user sending it again. 现在重启 stops the runtime now
// and does the same, for a user who does not want to wait.

// runtimeBusy is the runtime a prompt waits for: the *alrt.Process that is
// busy, as much of it as the wait needs.
type runtimeBusy interface {
	Exited() <-chan struct{}
	Running() []string
	Stop(grace time.Duration) error
}

// runtimeWait is one prompt waiting for a runtime to restart.
type runtimeWait struct {
	ws, session, text string
	kind              string
	runtimeID         int
	busy              runtimeBusy
	done              func(error)
}

// occupants are the sessions still running on the runtime waited for.
func (w runtimeWait) occupants() []string { return w.busy.Running() }

type runtimeWaits struct {
	mu       sync.Mutex
	order    []runtimeWait            // FIFO, the order the prompts came in
	watching map[runtimeBusy]struct{} // runtimes a goroutine already waits for
	closed   bool
	running  sync.WaitGroup // dispatches in flight
}

// RuntimeWait tells a surface that a task's prompt waits for its runtime:
// which task, and the tasks still running on the runtime it waits for.
type RuntimeWait struct {
	WorkspaceID string
	SessionID   string
	Occupants   []string
}

// WaitForRuntime queues text for a task whose runtime must restart before it
// can run it, and reports whether it was queued: from then on the prompt goes
// in by itself when the runtime is done with the other tasks.
func (a *App) WaitForRuntime(wsID, sessionID, text, kind string, runtimeID int, busy runtimeBusy) bool {
	return a.WaitForRuntimeWithResult(wsID, sessionID, text, kind, runtimeID, busy, nil)
}

// WaitForRuntimeWithResult reports the actual submission result, never the
// admission to the wait list. Undispatched waits have no result on shutdown.
func (a *App) WaitForRuntimeWithResult(wsID, sessionID, text, kind string, runtimeID int, busy runtimeBusy, done func(error)) bool {
	if busy == nil {
		return false
	}
	a.waits.mu.Lock()
	if a.waits.closed {
		a.waits.mu.Unlock()
		return false
	}
	a.waits.order = append(a.waits.order, runtimeWait{
		ws: wsID, session: sessionID, text: text, kind: kind, runtimeID: runtimeID, busy: busy, done: done,
	})
	if a.waits.watching == nil {
		a.waits.watching = map[runtimeBusy]struct{}{}
	}
	_, watching := a.waits.watching[busy]
	a.waits.watching[busy] = struct{}{}
	a.waits.mu.Unlock()
	if !watching {
		go a.awaitRuntime(busy)
	}
	return true
}

// awaitRuntime waits for a runtime to go, then sends in what waited for it.
func (a *App) awaitRuntime(busy runtimeBusy) {
	<-busy.Exited()
	a.waits.mu.Lock()
	kept := a.waits.order[:0]
	var due []runtimeWait
	for _, w := range a.waits.order {
		if w.busy == busy {
			due = append(due, w)
			continue
		}
		kept = append(kept, w)
	}
	a.waits.order = kept
	delete(a.waits.watching, busy)
	if a.waits.closed {
		a.waits.mu.Unlock()
		return
	}
	// Fence dispatches before shutdown can begin waiting for their results.
	a.waits.running.Add(len(due))
	a.waits.mu.Unlock()
	for _, w := range due {
		go func(w runtimeWait) {
			defer a.waits.running.Done()
			err := a.sendWaited(w)
			if w.done != nil {
				w.done(err)
			}
			if err != nil {
				// task.start long returned: the surface learns it here.
				a.notifySessionIdle("", map[string]any{
					"workspaceId": w.ws, "sessionId": w.session, "text": "",
					"error": "等到运行时空闲后仍然没有开始：" + err.Error(),
				})
			}
		}(w)
	}
}

// sendWaited opens the runtime afresh (the old one is gone, so the new spec
// takes effect) and sends the prompt it waited for.
func (a *App) sendWaited(w runtimeWait) error {
	ctx := context.Background()
	p, err := a.openWaiting(ctx, w)
	if err != nil {
		return err
	}
	p.Resume(ctx, w.session)
	_, err = a.promptTask(ctx, p, w.ws, w.session, w.text)
	return err
}

// openWaiting opens the runtime the prompt waits for: the task's own, else the
// session's. The one it waited for is gone, so this starts on the new spec.
func (a *App) openWaiting(ctx context.Context, w runtimeWait) (*alrt.Process, error) {
	if task, ok := a.Tasks.Get(w.ws, w.session); ok && task.Worktree != nil {
		return a.OpenTaskRuntime(ctx, w.ws, &task)
	}
	return a.OpenSessionRuntime(ctx, w.ws, w.session, w.kind)
}

// RuntimeWaits lists the prompts waiting for a runtime to restart.
func (a *App) RuntimeWaits() []RuntimeWait {
	a.waits.mu.Lock()
	defer a.waits.mu.Unlock()
	out := make([]RuntimeWait, 0, len(a.waits.order))
	for _, w := range a.waits.order {
		out = append(out, RuntimeWait{
			WorkspaceID: w.ws, SessionID: w.session, Occupants: w.occupants(),
		})
	}
	return out
}

// RestartForWaiting stops the runtime a task's prompt waits for, now: the
// tasks it runs are interrupted, and the prompt goes in as soon as it is
// gone. It reports whether the task was waiting at all.
func (a *App) RestartForWaiting(wsID, sessionID string) bool {
	a.waits.mu.Lock()
	var busy runtimeBusy
	for _, w := range a.waits.order {
		if w.ws == wsID && w.session == sessionID {
			busy = w.busy
			break
		}
	}
	a.waits.mu.Unlock()
	if busy == nil {
		return false
	}
	go func() { _ = busy.Stop(0) }()
	return true
}

// FinishRuntimeWaits fences callbacks before the desktop takes its final
// composer snapshot. Close also calls waitsClose for headless hosts.
func (a *App) FinishRuntimeWaits() { a.waitsClose() }

// waitsClose drops what waits and waits for the sends in flight, so stopping
// the runtimes afterwards catches every process they started.
func (a *App) waitsClose() {
	a.waits.mu.Lock()
	a.waits.closed = true
	a.waits.mu.Unlock()
	a.waits.running.Wait()
}

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
)

// The worktree queue (ADR 0008): tasks that asked for a worktree but the
// workspace could not grow one (not a git repository, no git) run one at a
// time per workspace, FIFO; so do tasks reusing the same worktree name —
// two processes must not work the same checkout at once. A task holds its
// slot from its first prompt until its session goes idle
// (watchSession/onSessionIdle); prompts behind it wait host-side, the
// task.start call has long returned accepted.

type queueSession struct {
	plugin, ws, session string
}

type queueEntry struct {
	queueSession
	prompt string
}

type queueSlot struct {
	key   string
	owner queueSession
	users int // in-flight prompts and session watchers
}

type taskQueues struct {
	mu      sync.Mutex
	holders map[string]*queueSlot   // key -> held slot
	pending map[string][]queueEntry // key -> waiting prompts, FIFO
	closed  bool                    // shutting down: nothing more is dispatched
	running sync.WaitGroup          // dispatches in flight
}

// queueClose stops dispatching and waits for dispatches in flight, so
// stopping the runtimes afterwards catches every process they started.
func (a *App) queueClose() {
	a.queues.mu.Lock()
	a.queues.closed = true
	a.queues.mu.Unlock()
	a.queues.running.Wait()
}

// queueKey is the slot a plugin session competes for; "" runs unqueued.
// layered is set, with key "", when the session should get its own layer
// (ADR 0015) instead of the folder's slot: the caller takes nongitKey once
// the layer fails to open and the session falls back to the shared folder.
func (a *App) queueKey(plugin, wsID, sessionID string) (key string, layered bool) {
	g, ok := a.grantFor(plugin, sessionID)
	if !ok || g.Workspace != wsID || g.Worktree == "" {
		return "", false
	}
	if g.WorktreeInfo != nil {
		return wsID + "\x00wt\x00" + g.Worktree, false
	}
	if w, err := a.Workspaces.Find(wsID); err == nil {
		if use, _ := a.layerPlan(w); use {
			return "", true
		}
	}
	return nongitKey(wsID), false
}

func nongitKey(wsID string) string { return wsID + "\x00nongit" }

// queueAcquire shares the holder's slot with its follow-up prompts.
// Other prompts wait behind the existing queue.
func (a *App) queueAcquire(key string, e queueEntry) *queueSlot {
	a.queues.mu.Lock()
	defer a.queues.mu.Unlock()
	holder := a.queues.holders[key]
	if holder != nil && holder.owner == e.queueSession {
		holder.users++
		return holder
	}
	if holder == nil && len(a.queues.pending[key]) == 0 {
		return a.queues.hold(key, e.queueSession)
	}
	if a.queues.pending == nil {
		a.queues.pending = map[string][]queueEntry{}
	}
	a.queues.pending[key] = append(a.queues.pending[key], e)
	return nil
}

// hold requires q.mu.
func (q *taskQueues) hold(key string, owner queueSession) *queueSlot {
	if q.holders == nil {
		q.holders = map[string]*queueSlot{}
	}
	slot := &queueSlot{key: key, owner: owner, users: 1}
	q.holders[key] = slot
	return slot
}

// queueRelease leaves the slot held until its last user finishes. The next
// prompt stays cancellable in the FIFO until the dispatcher claims it.
func (a *App) queueRelease(slot *queueSlot) {
	if slot == nil {
		return
	}
	a.queues.mu.Lock()
	slot.users--
	dispatch := false
	closed := a.queues.closed
	if slot.users == 0 {
		delete(a.queues.holders, slot.key)
		dispatch = len(a.queues.pending[slot.key]) > 0
	}
	if dispatch && !closed {
		a.queues.running.Add(1)
	}
	a.queues.mu.Unlock()
	if dispatch && !closed {
		go a.queueDispatch(slot.key)
	}
}

func (a *App) queueDispatch(key string) {
	defer a.queues.running.Done()
	a.queues.mu.Lock()
	pending := a.queues.pending[key]
	if a.queues.closed || len(pending) == 0 || a.queues.holders[key] != nil {
		a.queues.mu.Unlock()
		return
	}
	next := pending[0]
	if len(pending) == 1 {
		delete(a.queues.pending, key)
	} else {
		pending[0] = queueEntry{}
		a.queues.pending[key] = pending[1:]
	}
	slot := a.queues.hold(key, next.queueSession)
	a.queues.mu.Unlock()
	if _, err := a.promptPluginSession(context.Background(), next, slot); err != nil {
		a.pluginLog(next.plugin, "warn", fmt.Sprintf("starting queued task %s: %v", next.session, err))
		// task.start answered accepted long ago: the plugin learns the
		// outcome only from onSessionIdle.
		a.Sidecars.Notify(next.plugin, "onSessionIdle", map[string]any{
			"workspaceId": next.ws, "sessionId": next.session, "text": "",
			"error": "the queued task did not start: " + err.Error(),
		})
	}
}

func (a *App) queueCancel(session queueSession) bool {
	return a.queueDrop(func(e queueEntry) bool { return e.queueSession == session })
}

// queueCancelTask drops what is queued for a task, whoever started it.
func (a *App) queueCancelTask(wsID, sessionID string) bool {
	return a.queueDrop(func(e queueEntry) bool { return e.ws == wsID && e.session == sessionID })
}

func (a *App) queueDrop(match func(queueEntry) bool) bool {
	a.queues.mu.Lock()
	defer a.queues.mu.Unlock()
	removed := false
	for key, pending := range a.queues.pending {
		kept := slices.DeleteFunc(pending, match)
		removed = removed || len(kept) < len(pending)
		if len(kept) == 0 {
			delete(a.queues.pending, key)
		} else {
			a.queues.pending[key] = kept
		}
	}
	return removed
}

// TaskQueued reports whether the session's first prompt is waiting for its
// slot (the panel and sidebar show 排队中).
func (a *App) TaskQueued(wsID, sessionID string) bool {
	a.queues.mu.Lock()
	defer a.queues.mu.Unlock()
	for _, q := range a.queues.pending {
		for _, e := range q {
			if e.ws == wsID && e.session == sessionID {
				return true
			}
		}
	}
	return false
}

func queuedMsgID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "queued-" + hex.EncodeToString(b)
}

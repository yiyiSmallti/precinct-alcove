package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
)

// The worktree queue (ADR 0008): tasks that asked for a worktree but the
// workspace could not grow one (not a git repository, no git) run one at a
// time per workspace, FIFO; so do tasks reusing the same worktree name —
// two processes must not work the same checkout at once. A task holds its
// slot from its first prompt until its session goes idle
// (watchSession/onSessionIdle); prompts behind it wait host-side, the
// task.start call has long returned accepted.

type queueEntry struct {
	plugin, ws, session, prompt string
}

type taskQueues struct {
	mu      sync.Mutex
	holders map[string]string       // key -> holding session
	pending map[string][]queueEntry // key -> waiting prompts, FIFO
}

// queueKey is the slot a plugin session competes for; "" runs unqueued.
func (a *App) queueKey(plugin, wsID, sessionID string) string {
	g, ok := a.grantFor(plugin, sessionID)
	if !ok || g.Workspace != wsID || g.Worktree == "" {
		return ""
	}
	if g.WorktreeInfo != nil {
		return wsID + "\x00wt\x00" + g.Worktree
	}
	return wsID + "\x00nongit"
}

// queueAcquire takes the slot for session, or queues its prompt and reports
// false. The holder re-acquires freely (follow-up prompts of a running
// task).
func (a *App) queueAcquire(key string, e queueEntry) bool {
	a.queues.mu.Lock()
	defer a.queues.mu.Unlock()
	if a.queues.holders == nil {
		a.queues.holders = map[string]string{}
	}
	if h := a.queues.holders[key]; h == "" || h == e.session {
		a.queues.holders[key] = e.session
		return true
	}
	if a.queues.pending == nil {
		a.queues.pending = map[string][]queueEntry{}
	}
	a.queues.pending[key] = append(a.queues.pending[key], e)
	return false
}

// queueRelease frees every slot session holds (there is at most one) and
// starts the next waiting prompt, if any.
func (a *App) queueRelease(wsID, sessionID string) {
	a.queues.mu.Lock()
	var next *queueEntry
	for key, h := range a.queues.holders {
		if h != sessionID {
			continue
		}
		delete(a.queues.holders, key)
		if q := a.queues.pending[key]; len(q) > 0 {
			e := q[0]
			a.queues.pending[key] = q[1:]
			next = &e
		}
	}
	a.queues.mu.Unlock()
	if next != nil {
		go func() {
			if _, err := a.promptForPlugin(context.Background(), next.plugin, next.ws, next.session, next.prompt); err != nil {
				a.pluginLog(next.plugin, "warn", fmt.Sprintf("starting queued task %s: %v", next.session, err))
			}
		}()
	}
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

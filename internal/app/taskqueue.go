package app

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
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
	id, lease, folder string
	owner             queueSession
	users             int // in-flight prompts and session watchers
	// deferred: the submitter was answered before this ran. transient: its
	// runtime did not come up, worth another try.
	deferred, transient bool
	// timedOut is why the turn was stopped, when it ran out of time.
	timedOut string
}

type taskQueues struct {
	mu sync.Mutex
	schedulerState
	holders map[queueSession]*queueSlot
	// unsettled is how runs ended, by lease, that the disk did not take yet.
	unsettled map[string]sched.Failure
	closed    bool           // shutting down: nothing more is dispatched
	running   sync.WaitGroup // dispatches in flight
}

// queueClose stops dispatching and waits for dispatches in flight, so
// stopping the runtimes afterwards catches every process they started.
func (a *App) queueClose() {
	a.queues.mu.Lock()
	a.queues.closed = true
	if a.queues.stop != nil {
		a.queues.stop()
	}
	a.queues.mu.Unlock()
	a.queues.running.Wait()
	a.queues.opening.Lock()
	if !a.queues.opened {
		a.queues.opened, a.queues.err = true, os.ErrClosed // too late now
	}
	a.queues.opening.Unlock()
	if db, err := a.Scheduler(); err == nil {
		// What still runs ends with this process; the next start settles it.
		_ = db.Close()
	}
}

// queueKey is the slot a plugin session competes for; "" needs no folder mutex.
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

func (a *App) queueCancel(session queueSession) bool {
	return a.queueDrop(func(e queueEntry) bool { return e.queueSession == session })
}

// queueCancelTask drops what is queued for a task, whoever started it.
func (a *App) queueCancelTask(wsID, sessionID string) bool {
	return a.queueDrop(func(e queueEntry) bool { return e.ws == wsID && e.session == sessionID })
}

func queuedMsgID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "queued-" + hex.EncodeToString(b)
}

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

const (
	promptKind = "alcove.prompt"
	cardKind   = "alcove.card"
)

type schedulerState struct {
	once sync.Once
	db   *sched.Scheduler
	err  error
	stop context.CancelFunc
}

// Scheduler returns this host's shared durable scheduler. The App owns
// Close. Other consumers should namespace Kind, ID and mutation keys;
// only alcove.prompt and alcove.card are dispatched by this adapter.
func (a *App) Scheduler() (*sched.Scheduler, error) {
	q := &a.queues
	q.once.Do(func() {
		if a.Layout.Root == "" {
			q.err = errors.New("调度数据目录未设置")
			return
		}
		q.db, q.err = sched.Open(filepath.Join(a.Layout.Root, "scheduler", "tasks.log"), sched.Options{Now: a.cfg.Clock})
	})
	return q.db, q.err
}

func (a *App) scheduleError(err error) {
	if err != nil && !errors.Is(err, os.ErrClosed) {
		a.pluginLog("host", "warn", "任务调度："+err.Error())
	}
}

// A single dispatcher arbitrates across card and prompt submissions. Only
// queue metadata is touched while q.mu is held, never a runtime RPC.
func (a *App) startScheduler(ctx context.Context) {
	q := &a.queues
	ctx, q.stop = context.WithCancel(ctx)
	db, _ := a.Scheduler()
	var monitor pressureMonitor
	monitor.update(ctx, db)
	a.restoreSchedule(db)
	ch, unsubscribe := db.Subscribe(128)
	q.running.Go(func() {
		defer func() { unsubscribe() }()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				monitor.update(ctx, db)
				a.maintainSchedule(db)
			case e, ok := <-ch:
				if !ok {
					if ctx.Err() != nil {
						return
					}
					ch, unsubscribe = db.Subscribe(128)
				}
				if e.Op == "heartbeat" && e.State == sched.Running {
					continue
				}
				a.boardChanged()
			}
			q.mu.Lock()
			_, err := a.dispatchLocked(db, "")
			q.mu.Unlock()
			a.scheduleError(err)
		}
	})
}

type promptRecord struct{ Plugin, Session, Text string }

func promptOf(t sched.Task) queueEntry {
	var v promptRecord
	_ = json.Unmarshal([]byte(t.Payload), &v)
	return queueEntry{queueSession{v.Plugin, t.Workspace, v.Session}, v.Text}
}

// The synchronous submitter gets its own slot when immediately runnable.
// An accepted but deferred prompt stays in the journal until admission.
func (a *App) queueAcquire(folder string, e queueEntry, executor string) (*queueSlot, error) {
	db, err := a.Scheduler()
	if err != nil {
		return nil, err
	}
	q := &a.queues
	payload, err := json.Marshal(promptRecord{e.plugin, e.session, e.prompt})
	if err != nil {
		return nil, err
	}
	spec := sched.Spec{ID: queuedMsgID(), Kind: promptKind, Session: e.session, Device: a.Identity.ID, Workspace: e.ws, Folder: folder, Executor: executor, Payload: string(payload)}
	if g, ok := a.grantFor(e.plugin, e.session); ok && g.Workspace == e.ws {
		spec.Bot = g.Bot
		if g.Unstarted {
			// task.start may be replayed after a journal commit but before
			// firstPrompt persisted the acceptance in the grant file.
			spec.ID = fmt.Sprintf("first/%s/%s/%d", e.ws, e.session, g.At.UnixNano())
		}
		if g.ReviewCard != "" {
			if c, err := a.homeCardGet(g.ReviewCard); err == nil && c.Assignee == g.Bot {
				if parent, ok := db.Get(cardJob(c)); ok {
					spec.ParentLease = parent.Active().Lease
				}
			}
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return nil, os.ErrClosed
	}
	if strings.HasPrefix(spec.ID, "first/") {
		if prev, ok := db.Get(spec.ID); ok {
			switch prev.State {
			case sched.Failed, sched.Cancelled:
				// A negative synchronous acknowledgement is retryable by the caller.
				spec.ID = queuedMsgID()
			case sched.Human:
				return nil, errors.New("任务连续失败，请人工处理")
			default:
				if prev.Payload != spec.Payload {
					return nil, sched.ErrConflict
				}
				return nil, nil
			}
		}
	}
	if holder := q.holders[e.queueSession]; holder != nil {
		if err := db.CheckLease(holder.id, holder.lease); err != nil {
			return nil, err
		}
		holder.users++
		return holder, nil
	}
	if _, err = db.Submit("submit/"+spec.ID, spec); err != nil {
		return nil, err
	}
	return a.dispatchLocked(db, spec.ID)
}

func (a *App) dispatchLocked(db *sched.Scheduler, immediate string) (*queueSlot, error) {
	q := &a.queues
	for !q.closed {
		var chosen sched.Task
		var entry queueEntry
		for _, candidate := range db.Queue() {
			t := candidate.Task
			if t.Kind == promptKind && candidate.Orphaned {
				if _, err := db.Cancel("orphan/"+t.ID, t.ID); err != nil {
					return nil, err
				}
				continue
			}
			if candidate.Reason != "" {
				continue
			}
			switch t.Kind {
			case cardKind:
				if !a.Sidecars.HasBotsBrain() || a.cardBlocked(t) != "" {
					continue
				}
			case promptKind:
				entry = promptOf(t)
				if q.holders[entry.queueSession] != nil || q.busyFolder(t.Folder) {
					continue
				}
			default:
				continue
			}
			chosen = t
			break
		}
		if chosen.ID == "" {
			break
		}
		job, err := db.Claim(queuedMsgID(), chosen.ID, a.Identity.ID)
		if errors.Is(err, sched.ErrNotReady) || errors.Is(err, sched.ErrState) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if job.Kind == cardKind {
			q.running.Go(func() { a.dispatchCard(db, job) })
			continue
		}
		slot := &queueSlot{owner: entry.queueSession, id: job.ID, lease: job.Active().Lease, users: 1, folder: job.Folder}
		if q.holders == nil {
			q.holders = map[queueSession]*queueSlot{}
		}
		q.holders[entry.queueSession] = slot
		if job.ID == immediate {
			return slot, nil
		}
		q.running.Go(func() {
			if _, err := a.promptPluginSession(context.Background(), entry, slot); err != nil {
				a.pluginLog(entry.plugin, "warn", fmt.Sprintf("starting queued task %s: %v", entry.session, err))
				a.notifySessionIdle(entry.plugin, map[string]any{"workspaceId": entry.ws, "sessionId": entry.session, "text": "", "error": "the queued task did not start: " + err.Error()})
			}
		})
	}
	return nil, nil
}

// A local watcher may still be draining after the computer slept past
// a lease. Fencing its result alone cannot protect a shared checkout.
func (q *taskQueues) busyFolder(folder string) bool {
	if folder != "" {
		for _, slot := range q.holders {
			if slot.folder == folder {
				return true
			}
		}
	}
	return false
}

func (a *App) queueFallback(slot *queueSlot) (*queueSlot, error) {
	q := &a.queues
	q.mu.Lock()
	defer q.mu.Unlock()
	if slot.folder != "" {
		return slot, nil
	}
	t, err := q.db.BindFolder(queuedMsgID(), slot.id, slot.lease, nongitKey(slot.owner.ws))
	if err != nil {
		return slot, err
	}
	if t.State == sched.Queued {
		delete(q.holders, slot.owner)
		return nil, nil
	}
	slot.folder = t.Folder
	return slot, nil
}

func (a *App) queueRelease(slot *queueSlot, runErr error, failed string) {
	if slot == nil {
		return
	}
	q := &a.queues
	q.mu.Lock()
	defer q.mu.Unlock()
	slot.users--
	if slot.users != 0 || q.holders[slot.owner] != slot {
		return
	}
	delete(q.holders, slot.owner)
	if q.closed {
		return
	}
	failure := sched.Success
	switch {
	case strings.HasPrefix(failed, events.StoppedByUser) || errors.Is(runErr, context.Canceled):
		failure = sched.Stopped
	case runErr != nil || failed != "":
		failure = sched.Permanent
	}
	_, err := q.db.Finish("settle/"+slot.lease, slot.id, slot.lease, failure, "")
	a.scheduleError(err)
}

func (a *App) queueDrop(match func(queueEntry) bool) bool {
	db, err := a.Scheduler()
	if err != nil {
		return false
	}
	q := &a.queues
	q.mu.Lock()
	defer q.mu.Unlock()
	removed := false
	for _, e := range db.Queue() {
		if e.Kind == promptKind && match(promptOf(e.Task)) {
			_, err = db.Cancel("cancel/"+e.ID, e.ID)
			a.scheduleError(err)
			removed = removed || err == nil
		}
	}
	return removed
}

// TaskQueued reports whether a session has a prompt awaiting admission.
func (a *App) TaskQueued(ws, id string) bool {
	db, err := a.Scheduler()
	return err == nil && db.SessionQueued(promptKind, ws, id)
}

// TaskQueueLabel includes position and the current admission reason.
func (a *App) TaskQueueLabel(ws, id string) string {
	db, err := a.Scheduler()
	if err != nil {
		return ""
	}
	for _, e := range db.Queue() {
		if e.Kind == promptKind && e.Workspace == ws && e.Session == id {
			return queueLabel(e)
		}
	}
	return ""
}

func queueLabel(e sched.Entry) string {
	why := e.Reason
	if why == "" {
		why = "等待启动"
	}
	return fmt.Sprintf("排队第 %d 位 · %s", e.Position, why)
}

// SetSchedulerLimits changes admission for new starts only.
func (a *App) SetSchedulerLimits(limits sched.Limits) error {
	db, err := a.Scheduler()
	if err != nil {
		return err
	}
	return db.Configure(queuedMsgID(), limits)
}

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
	directKind = "alcove.auto"
)

type schedulerState struct {
	opening sync.Mutex // guards the fields up to salvaged
	opened  bool       // Open was tried
	db      *sched.Scheduler
	err     error
	// salvaged names the backup of a damaged journal replaced at start.
	salvaged string
	stop     context.CancelFunc
	usage    sync.Mutex // one charge of a hand's usage at a time

	said   sync.Mutex // scheduleError's last line
	saidAt time.Time
	saidIt string
}

// reopenEvery spaces the tries to open a journal that could not be opened.
const reopenEvery = 5 * time.Second

// Scheduler returns this host's shared durable scheduler. The App owns
// Close. Other consumers should namespace Kind, ID and mutation keys;
// only alcove.prompt and alcove.card are dispatched by this adapter. While
// the journal cannot be opened it returns why; startScheduler tries again.
func (a *App) Scheduler() (*sched.Scheduler, error) {
	q := &a.queues
	q.opening.Lock()
	defer q.opening.Unlock()
	if !q.opened {
		q.opened = true
		q.db, q.salvaged, q.err = a.openJournal()
	}
	return q.db, q.err
}

// savedScheduler is Scheduler for what only reads, as the window does for its
// lists: without a journal nothing was ever scheduled, so it returns nil and
// leaves creating one, which waits for the disk, to the start or the first
// submission.
func (a *App) savedScheduler() *sched.Scheduler {
	q := &a.queues
	q.opening.Lock()
	opened := q.opened
	q.opening.Unlock()
	if !opened {
		if _, err := os.Stat(SchedulerLog(a.Layout.Root)); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	db, err := a.Scheduler()
	if err != nil {
		return nil
	}
	return db
}

func (a *App) openJournal() (db *sched.Scheduler, salvaged string, err error) {
	if a.Layout.Root == "" {
		return nil, "", errors.New("调度数据目录未设置")
	}
	path, opt := SchedulerLog(a.Layout.Root), sched.Options{Now: a.cfg.Clock}
	if db, err = sched.Open(path, opt); errors.Is(err, sched.ErrCorrupt) {
		// One bad block must not keep Alcove from scheduling.
		if salvaged, err = sched.Salvage(path); err == nil {
			db, err = sched.Open(path, opt)
		}
	}
	return db, salvaged, err
}

// waitScheduler opens the journal again and again until it works or ctx
// ends. Nobody waits behind the lock while the disk is tried.
func (a *App) waitScheduler(ctx context.Context) bool {
	q := &a.queues
	for {
		if _, err := a.Scheduler(); err == nil {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(a.reopenWait()):
		}
		db, salvaged, err := a.openJournal()
		q.opening.Lock()
		q.db, q.salvaged, q.err = db, salvaged, err
		q.opening.Unlock()
		a.scheduleError(err)
	}
}

func (a *App) reopenWait() time.Duration {
	if a.cfg.BotRetry > 0 {
		return min(a.cfg.BotRetry, reopenEvery)
	}
	return reopenEvery
}

// SchedulerLog is the scheduling journal in a data directory.
func SchedulerLog(data string) string { return filepath.Join(data, "scheduler", "tasks.log") }

// SchedulerSalvaged is where a damaged journal was kept at this start, or "".
func (a *App) SchedulerSalvaged() string {
	a.Scheduler()
	a.queues.opening.Lock()
	defer a.queues.opening.Unlock()
	return a.queues.salvaged
}

// holdLease confirms that lease is still the task's current one. The host
// itself sees that this worker is alive, so a lease that only lapsed (the
// computer slept, the disk was full) is extended; one replaced or out of
// time is refused.
func (a *App) holdLease(db *sched.Scheduler, id, lease string) error {
	err := db.CheckLease(id, lease)
	if !errors.Is(err, sched.ErrLease) {
		return err
	}
	t, _ := db.Get(id)
	if d := t.Active(); lease == "" || d.Lease != lease || a.now().Before(d.Until) {
		return err // not lapsed: it ended, or used up its time
	}
	if _, err := db.Adopt(queuedMsgID(), id, lease); err != nil {
		if errors.Is(err, sched.ErrStorage) {
			return nil // still the current run; renewed once the disk is back
		}
		return err
	}
	return db.CheckLease(id, lease)
}

// scheduleError logs err. The dispatcher runs every second, so the same
// line again is left out for a minute.
func (a *App) scheduleError(err error) {
	if err == nil || errors.Is(err, os.ErrClosed) {
		return
	}
	q := &a.queues
	q.said.Lock()
	again := q.saidIt == err.Error() && time.Since(q.saidAt) < time.Minute
	if !again {
		q.saidIt, q.saidAt = err.Error(), time.Now()
	}
	q.said.Unlock()
	if !again {
		a.pluginLog("host", "warn", "任务调度："+err.Error())
	}
}

// A single dispatcher arbitrates across card and prompt submissions. Only
// queue metadata is touched while q.mu is held, never a runtime RPC.
func (a *App) startScheduler(ctx context.Context) {
	q := &a.queues
	q.mu.Lock()
	ctx, q.stop = context.WithCancel(ctx)
	q.mu.Unlock()
	a.startOrchestration(ctx)
	if _, err := a.Scheduler(); err != nil {
		// The rest of Alcove works without it.
		a.scheduleError(err)
		q.running.Go(func() {
			if a.waitScheduler(ctx) {
				a.runScheduler(ctx)
				a.boardChanged()
			}
		})
		return
	}
	a.runScheduler(ctx)
}

func (a *App) runScheduler(ctx context.Context) {
	q := &a.queues
	db, err := a.Scheduler()
	if err != nil {
		return
	}
	if backup := a.SchedulerSalvaged(); backup != "" {
		a.scheduleError(errors.New("调度日志有损坏，损坏之后的排队记录没有恢复，原文件保存在 " + backup))
	}
	monitor := pressureMonitor{read: a.cfg.HostPressure}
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
				if db.Fault() != nil {
					if a.scheduleError(db.Recover(queuedMsgID())); db.Fault() != nil {
						continue
					}
					a.boardChanged()
				}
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
	spec := sched.Spec{ID: queuedMsgID(), Kind: promptKind, Session: e.session, Device: a.Identity.ID, Workspace: e.ws, Folder: folder, Executor: executor, Payload: string(payload), Timeout: db.Limits().Timeout}
	if g, ok := a.grantFor(e.plugin, e.session); ok && g.Workspace == e.ws {
		spec.Bot = g.Bot
		if g.Unstarted {
			// task.start may be replayed after a journal commit but before
			// firstPrompt persisted the acceptance in the grant file.
			spec.ID = fmt.Sprintf("first/%s/%s/%d", e.ws, e.session, g.At.UnixNano())
		}
		if home, _, ok := splitHandPlugin(e.plugin); ok && home != a.Identity.ID && g.ReviewCard != "" {
			// The card waits for this on another device.
			spec.Parent = "card/" + home + "/" + g.ReviewCard
		} else if g.ReviewCard != "" {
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
		if err := a.holdLease(db, holder.id, holder.lease); err != nil {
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
				e := promptOf(t)
				q.running.Go(func() { a.queueUnstarted(e, "上级任务已停止") })
				continue
			}
			if candidate.Reason != "" {
				continue
			}
			if t.Want != nil {
				if t.Kind == cardKind {
					_, err := db.Place(queuedMsgID(), t.ID, t.Active().Lease, t.Want.Device, t.Want.Executor)
					if errors.Is(err, sched.ErrStorage) {
						return nil, err
					}
				}
				continue
			}
			switch t.Kind {
			case cardKind:
				if !a.Sidecars.HasBotsBrain() || a.cardBlocked(t) != "" {
					continue
				}
			case directKind:
				if a.autoClosed() {
					continue
				}
				if !a.directJobValid(t) {
					a.cancelDirectJob(db, t.ID)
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
		if job.Kind == directKind {
			a.spawnDirect(db, job)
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
		slot.deferred = true
		q.running.Go(func() {
			_, err := a.promptPluginSession(context.Background(), entry, slot)
			if err == nil {
				return
			}
			a.pluginLog(entry.plugin, "warn", fmt.Sprintf("starting queued task %s: %v", entry.session, err))
			if t, _ := db.Get(job.ID); t.State != sched.Queued {
				a.queueUnstarted(entry, whyNotReady(err))
			}
		})
	}
	return nil, nil
}

// queueUnstarted tells the plugin that a prompt it was told is accepted
// will not run: task.start answered long ago.
func (a *App) queueUnstarted(e queueEntry, why string) {
	a.notifySessionIdle(e.plugin, map[string]any{"workspaceId": e.ws, "sessionId": e.session, "text": "",
		"error": "the queued task did not start: " + why})
}

// queueSend is called right before the prompt leaves for the runtime: from
// here on a crash must not send it again (restoreSchedule).
func (a *App) queueSend(slot *queueSlot) error {
	db := a.queues.db
	if err := a.holdLease(db, slot.id, slot.lease); err != nil {
		return err
	}
	if t, _ := db.Get(slot.id); t.Runs[len(t.Runs)-1].Sent {
		return nil // a follow-up in a turn already under way
	}
	_, err := db.MarkSent("sent/"+slot.lease, slot.id, slot.lease)
	return err
}

// runtimeFailed marks that the prompt's runtime did not come up. Nobody
// waits for a deferred prompt's answer, so it is tried again with backoff;
// an immediate one is the caller's to retry.
func (a *App) runtimeFailed(slot *queueSlot) {
	a.queues.mu.Lock()
	slot.transient = slot.deferred
	a.queues.mu.Unlock()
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
	if t, _ := q.db.Get(slot.id); t.Active().Lease != slot.lease {
		return // stopped or timed out: settled already
	}
	failure := sched.Success
	switch {
	case strings.HasPrefix(failed, events.StoppedByUser) || errors.Is(runErr, context.Canceled):
		failure = sched.Stopped
	case runErr != nil && slot.transient:
		failure = sched.Transient
	case runErr != nil || failed != "":
		failure = sched.Permanent
	}
	a.settleRun(slot.id, slot.lease, failure)
}

// settleRun records how a prompt's run ended; q.mu is held. Until the disk
// takes it, it is kept for maintainPrompt: a run only known as lost would be
// sent to the runtime again.
func (a *App) settleRun(id, lease string, failure sched.Failure) {
	q := &a.queues
	err := a.holdLease(q.db, id, lease)
	if err == nil {
		_, err = q.db.Finish("settle/"+lease, id, lease, failure, "")
	}
	if errors.Is(err, sched.ErrStorage) {
		if q.unsettled == nil {
			q.unsettled = map[string]sched.Failure{}
		}
		q.unsettled[lease] = failure
	} else {
		delete(q.unsettled, lease)
	}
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
	db := a.savedScheduler()
	return db != nil && db.SessionQueued(promptKind, ws, id)
}

// TaskQueueLabel includes position and the current admission reason.
func (a *App) TaskQueueLabel(ws, id string) string {
	db := a.savedScheduler()
	if db == nil {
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

// SetSchedulerLimits changes admission for new starts only. It waits for
// the disk.
func (a *App) SetSchedulerLimits(limits sched.Limits) error {
	db, err := a.Scheduler()
	if err != nil {
		return err
	}
	return db.Configure(queuedMsgID(), limits)
}

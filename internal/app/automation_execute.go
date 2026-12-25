package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type autoRouteKey struct{}
type autoLaneKey struct{}

// autoLane is the task a launch is for when it is an automation's. A runtime
// serves every task of its key on the model it started with, and a busy one is
// handed out as it is: sharing one would send a run to the model of whatever
// else runs there, or an ordinary task to the automation's.
func autoLane(ctx context.Context) string {
	id, _ := ctx.Value(autoLaneKey{}).(string)
	return id
}

// autoProcess is the process an automation's task is running on, so a message
// the owner adds meanwhile goes to it rather than to a second process.
func (a *App) autoProcess(task string) *alrt.Process {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	if p := st.lanes[task]; p != nil && !p.Stopping() {
		return p
	}
	return nil
}

func (a *App) openAutoLane(task string, p *alrt.Process) {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.lanes == nil {
		st.lanes = map[string]*alrt.Process{}
	}
	st.lanes[task] = p
}

// closeAutoLane ends the process once nothing runs on it: later messages of
// the task run on the workspace's own runtime.
func (a *App) closeAutoLane(task string, p *alrt.Process) {
	for p.Busy() {
		select {
		case <-p.Exited():
		case <-time.After(time.Second):
			continue
		}
		break
	}
	_ = p.Stop(0)
	st := &a.bots.auto
	st.mu.Lock()
	delete(st.lanes, task)
	st.mu.Unlock()
}

func (a *App) checkAutoModel(r localRule) error {
	if r.Model == "" && r.Effort == "" {
		return nil
	}
	if r.Credential == "" {
		return errors.New("指定思考强度前请选择模型")
	}
	cr, err := a.Creds.Get(r.Credential)
	if err != nil || !slices.Contains(BotModelChoices(cr), r.Model) {
		return errors.New("所选模型未启用")
	}
	if r.Effort != "" && !a.ModelInfo(cr, r.Model).Supports(r.Effort) {
		return errors.New("所选模型没有这个思考强度")
	}
	return nil
}

// Override only this launch, never the workspace or bot's saved defaults.
func (a *App) applyAutomationRoute(ctx context.Context, rc *runtimeCmd, s *Settings, owner string, native bool) error {
	r, ok := ctx.Value(autoRouteKey{}).(localRule)
	if !ok {
		return nil
	}
	if owner != "" {
		return errors.New("工作区归属已改变，已停止自动化")
	}
	if r.Model == "" {
		return nil
	}
	if native {
		return errors.New("此执行者自行选择模型，请使用默认模型")
	}
	if err := a.checkAutoModel(r); err != nil {
		return err
	}
	rc.botModel = &BotModel{Credential: r.Credential, Model: r.Model}
	if r.Effort != "" {
		s.SetEffortFor(r.Credential, r.Model, r.Effort)
	}
	return nil
}

func (a *App) stopAutomation(id string) {
	st := &a.bots.auto
	direct := false
	st.mu.Lock()
	if d, ok := st.pending[id]; ok && d.Direct {
		direct = true
	}
	cancel := st.cancel[id]
	st.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if direct {
		if c, err := a.homeCardGet(id); err == nil {
			a.cancelCardJob(cardJob(c))
		}
	}
	a.kickBots()
}

func (a *App) closeAutomations() {
	st := &a.bots.auto
	st.mu.Lock()
	st.closed = true
	for _, cancel := range st.cancel {
		cancel()
	}
	for _, l := range st.live {
		if l.cancel != nil {
			l.cancel()
		}
	}
	server := st.server
	st.mu.Unlock()
	if server != nil {
		_ = server.Close()
	}
	// What was cut off still writes how it ended.
	ended := make(chan struct{})
	go func() { st.runs.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
	}
}

func (a *App) startAutomation(ctx context.Context, r localRule, c board.Card, scheduled bool) (board.Card, error) {
	if err := board.CheckText(c.Title, c.Body); err != nil {
		return c, err
	}
	check := scheduled && r.Precheck != ""
	local := check || r.direct()
	if err := a.saveAutoRun(r, c); err != nil {
		return c, err
	}
	st := &a.bots.auto
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		return c, context.Canceled
	}
	if err := a.trackDeliveryLocked(c.ID, autoDelivery{Bot: r.Bot, Results: r.Results, URLKey: r.URLKey, Local: local, Direct: r.direct()}); err != nil {
		st.mu.Unlock()
		return c, err
	}
	if local {
		c.State, c.Delivered = board.Planning, true
		c.Runs = []board.Run{{Device: a.Identity.Device, Started: a.now(), Reason: "自动化准备"}}
		if st.cancel == nil {
			st.cancel = map[string]context.CancelFunc{}
		}
		ctx, st.cancel[c.ID] = context.WithCancel(ctx)
	}
	st.mu.Unlock()
	out, err := a.storeCard(ctx, c)
	if err != nil {
		a.untrackDelivery(c.ID)
		a.releaseAutomation(c.ID)
		return out, err
	}
	if r.Event == "file" {
		if err := a.holdFileCursor(r); err != nil {
			a.recordAutoProblem(r.Revision, err)
		}
	}
	if local {
		st.mu.Lock()
		closed := st.closed
		if !closed {
			st.runs.Add(1)
		}
		st.mu.Unlock()
		go func() {
			if !closed {
				defer st.runs.Done()
			}
			if r.direct() {
				a.executeDirectAutomation(ctx, r, out, check)
				return
			}
			a.executeAutomation(ctx, r, out, check)
		}()
	}
	return out, nil
}

// holdFileCursor marks the live rule of a file run so that when the run ends
// its own writes are folded into the baseline, even if it finished before the
// next poll saw it. The caller holds the edit lock.
func (a *App) holdFileCursor(r localRule) error {
	if r.Event != "file" {
		return nil
	}
	tr, ok := a.findRuleTrigger(r.Bot, r.Trigger.ID)
	if !ok || tr.LocalRule == "" {
		return nil
	}
	live, err := a.loadRule(r.Bot, tr)
	if err != nil || live.Event != "file" {
		return nil
	}
	cur, err := a.cursor(live)
	if err != nil {
		return err
	}
	if cur.Hold {
		return nil
	}
	cur.Hold = true
	return a.saveCursor(live, cur)
}

func (a *App) releaseAutomation(id string) {
	st := &a.bots.auto
	st.mu.Lock()
	if cancel := st.cancel[id]; cancel != nil {
		cancel()
		delete(st.cancel, id)
	}
	st.mu.Unlock()
	a.kickBots()
}

// clearAutoCancel forgets the precheck context once the run is queued; the
// scheduler dispatch registers the running one.
func (a *App) clearAutoCancel(id string) {
	st := &a.bots.auto
	st.mu.Lock()
	cancel := st.cancel[id]
	delete(st.cancel, id)
	st.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) directPending(id string) bool {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	d, ok := st.pending[id]
	return ok && d.Direct
}

func (a *App) directLive(id, lease string) bool {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.direct[id] == lease
}

func (a *App) autoClosed() bool {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.closed
}

// directRuleOf is the rule a queued direct run was created with: saved in
// the task so that editing or removing the automation does not change it.
func (a *App) directRuleOf(t sched.Task, c board.Card) (localRule, error) {
	var r localRule
	if t.Payload != "" && json.Unmarshal([]byte(t.Payload), &r) == nil && r.direct() {
		return r, nil
	}
	r, err := a.autoRunRule(c)
	if err != nil {
		return r, err
	}
	if !r.direct() {
		return r, errors.New("自动化设置已变更")
	}
	return r, nil
}

// directAutoSpec queues one local run in the shared scheduler. Its executor
// is the runtime it will use and its workspace is the project's concurrency
// group; the precheck already ran before this submission.
func (a *App) directAutoSpec(r localRule, c board.Card) (sched.Spec, error) {
	kind := r.Runtime
	if kind == "" {
		kind = a.DefaultRuntimeFor("schedule")
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return sched.Spec{}, err
	}
	spec := sched.Spec{ID: cardJob(c), Kind: directKind, Bot: c.Assignee, Card: c.ID, Device: a.Identity.ID,
		Workspace: c.WorkspaceID, Executor: alrt.NormalizeKind(kind), Payload: string(payload)}
	if c.Origin == "schedule" {
		spec.Priority = -1
	}
	return spec, nil
}

// kickDirect lets a queued local run start as soon as admission allows it.
// The global dispatcher also scans these; this keeps tests and the submit
// path moving without waiting for its tick.
func (a *App) kickDirect(db *sched.Scheduler) {
	go a.dispatchDirectReady(db)
}

func (a *App) dispatchDirectReady(db *sched.Scheduler) {
	q := &a.queues
	q.mu.Lock()
	defer q.mu.Unlock()
	_, err := a.dispatchLocked(db, "")
	a.scheduleError(err)
}

func (a *App) directJobValid(t sched.Task) bool {
	c, err := a.homeCardGet(t.Card)
	if err != nil || cardJob(c) != t.ID || c.Assignee != t.Bot || c.Pending || board.Terminal(c.State) || c.State == board.Proposed {
		return false
	}
	return true
}

func (a *App) cancelDirectJob(db *sched.Scheduler, id string) {
	if t, ok := db.Get(id); ok && (t.State == sched.Queued || t.State == sched.Running) {
		_, err := db.Cancel("stop/"+id, id)
		a.scheduleError(err)
	}
}

func (a *App) spawnDirect(db *sched.Scheduler, t sched.Task) {
	st := &a.bots.auto
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		return
	}
	if st.direct == nil {
		st.direct = map[string]string{}
	}
	if st.cancel == nil {
		st.cancel = map[string]context.CancelFunc{}
	}
	lease := t.Active().Lease
	ctx, cancel := context.WithCancel(context.Background())
	st.direct[t.ID] = lease
	st.cancel[t.Card] = cancel
	st.runs.Add(1)
	st.mu.Unlock()
	go func() {
		defer st.runs.Done()
		a.dispatchDirectAuto(ctx, db, t, cancel)
	}()
}

// executeDirectAutomation runs the precheck, then queues the run in the
// scheduler. Precheck stays before admission, as it was before it queued.
func (a *App) executeDirectAutomation(ctx context.Context, r localRule, c board.Card, check bool) {
	if check {
		err := a.autoPrecheck(ctx, r)
		if err != nil {
			a.finishAutomation(c, board.Cancelled, "前置检查未通过，已跳过："+err.Error(), 0, "skipped_precheck")
			a.releaseAutomation(c.ID)
			return
		}
	}
	if ctx.Err() != nil {
		a.releaseAutomation(c.ID)
		return
	}
	out, err := a.Board.Update(c.ID, func(x *board.Card) error {
		if ctx.Err() != nil || x.State != board.Planning || x.Assignee != c.Assignee {
			return context.Canceled
		}
		x.State, x.Delivered = board.Queued, true
		return nil
	})
	if err != nil {
		a.releaseAutomation(c.ID)
		return
	}
	a.boardChanged()
	db, err := a.Scheduler()
	if err != nil {
		a.scheduleError(err)
		a.finishAutomation(out, board.Failed, "调度器不可用："+err.Error(), 0, board.Failed)
		a.releaseAutomation(c.ID)
		return
	}
	spec, err := a.directAutoSpec(r, out)
	if err != nil {
		a.finishAutomation(out, board.Failed, err.Error(), 0, board.Failed)
		a.releaseAutomation(c.ID)
		return
	}
	_, err = db.Submit("submit/"+spec.ID, spec)
	if err != nil {
		a.scheduleError(err)
		if !errors.Is(err, sched.ErrState) {
			a.finishAutomation(out, board.Failed, err.Error(), 0, board.Failed)
		}
	}
	if ctx.Err() != nil || board.Terminal(out.State) {
		a.cancelDirectJob(db, spec.ID)
	} else if err == nil {
		a.kickDirect(db)
	}
	a.clearAutoCancel(c.ID)
	if err != nil {
		a.releaseAutomation(c.ID)
	} else {
		a.kickBots()
	}
}

// cancelQueuedDirect ends local runs of a paused automation that are still
// waiting for a place; one already running finishes as any automation run.
func (a *App) cancelQueuedDirect(bot, id, note string) {
	db, err := a.Scheduler()
	if err != nil {
		return
	}
	for _, e := range db.Queue() {
		if e.Kind != directKind || e.Task.Bot != bot {
			continue
		}
		c, err := a.homeCardGet(e.Task.Card)
		if err != nil || c.Assignee != bot || c.Origin != "schedule" || c.Automation != id || board.Terminal(c.State) {
			continue
		}
		out, err := a.Board.Update(c.ID, func(x *board.Card) error {
			if board.Terminal(x.State) || x.State != board.Queued {
				return nil
			}
			x.State, x.Note = board.Cancelled, note
			return nil
		})
		if err == nil {
			a.boardChanged()
			if board.Terminal(out.State) {
				a.cardDepsChanged(context.Background(), out)
			}
		}
		a.cancelDirectJob(db, e.ID)
	}
}

func (a *App) finishDirectJob(db *sched.Scheduler, t sched.Task, lease string, failure sched.Failure, result string) (sched.Task, error) {
	if err := a.holdLease(db, t.ID, lease); err != nil {
		return sched.Task{}, err
	}
	return db.Finish("direct-finish/"+lease, t.ID, lease, failure, result)
}

func (a *App) settleDirectCard(db *sched.Scheduler, t sched.Task, lease string, c board.Card) {
	switch c.State {
	case board.Cancelled:
		a.cancelDirectJob(db, t.ID)
	case board.Done:
		_, err := a.finishDirectJob(db, t, lease, sched.Success, board.Done)
		a.scheduleError(err)
	case board.Failed:
		_, err := a.finishDirectJob(db, t, lease, sched.Permanent, board.Failed)
		a.scheduleError(err)
	}
}

// dispatchDirectAuto executes one admitted local run. A failure before the
// prompt leaves is transient and retried by the scheduler; once sent, a
// failure is final so the same work is never sent twice.
func (a *App) dispatchDirectAuto(ctx context.Context, db *sched.Scheduler, t sched.Task, cancel context.CancelFunc) {
	lease := t.Active().Lease
	var retryAt time.Time
	kick := false
	defer func() {
		st := &a.bots.auto
		st.mu.Lock()
		if st.direct[t.ID] == lease {
			delete(st.direct, t.ID)
		}
		delete(st.cancel, t.Card)
		st.mu.Unlock()
		cancel()
		// The card's result is delivered by the pump, as any automation's.
		a.kickBots()
		if kick && !a.autoClosed() {
			if retryAt.IsZero() || !retryAt.After(a.now()) {
				a.kickDirect(db)
			} else {
				time.AfterFunc(retryAt.Sub(a.now()), func() {
					if !a.autoClosed() {
						a.kickDirect(db)
					}
				})
			}
		}
	}()
	if a.autoClosed() {
		return
	}
	c, err := a.homeCardGet(t.Card)
	if err != nil || cardJob(c) != t.ID || c.Assignee != t.Bot || board.Terminal(c.State) {
		if err == nil {
			a.settleDirectCard(db, t, lease, c)
		}
		return
	}
	if err = db.CheckLease(t.ID, lease); err != nil {
		return
	}
	r, err := a.directRuleOf(t, c)
	if err != nil {
		a.finishAutomation(c, board.Failed, err.Error(), 0, board.Failed)
		_, ferr := a.finishDirectJob(db, t, lease, sched.Permanent, err.Error())
		a.scheduleError(ferr)
		kick = true
		return
	}
	out, err := a.Board.Update(c.ID, func(x *board.Card) error {
		if x.Assignee != c.Assignee || board.Terminal(x.State) || x.State != board.Queued {
			return context.Canceled
		}
		x.State, x.Delivered, x.Note = board.Running, true, ""
		x.Runs = []board.Run{{Device: a.Identity.Device, Started: a.now(), Reason: "执行者"}}
		return nil
	})
	if err != nil {
		if now, getErr := a.homeCardGet(c.ID); getErr == nil {
			a.settleDirectCard(db, t, lease, now)
		}
		return
	}
	a.boardChanged()
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := a.holdLease(db, t.ID, lease); err == nil {
					_, err = db.Heartbeat(queuedMsgID(), t.ID, lease, 0)
					if err != nil && !errors.Is(err, sched.ErrLease) && !errors.Is(err, sched.ErrState) {
						a.scheduleError(err)
					}
				}
			}
		}
	}()
	started := false
	answer, tokens, runErr := a.autoSession(ctx, r, out, func() error {
		// Right before the prompt leaves, as queueSend does it: a connection
		// that drops without an answer does not tell whether it arrived.
		if err := a.holdLease(db, t.ID, lease); err != nil {
			return err
		}
		if _, err := db.MarkSent("auto-sent/"+lease, t.ID, lease); err != nil {
			return err
		}
		started = true
		return nil
	})
	if errors.Is(runErr, alrt.ErrRestarted) {
		started = false // refused before it left: the process was stopping
	}
	now, _ := a.homeCardGet(c.ID)
	if board.Terminal(now.State) {
		a.settleDirectCard(db, t, lease, now)
		kick = true
		return
	}
	if runErr == nil {
		a.finishAutomation(c, board.Done, answer, tokens, board.Done)
		_, err = a.finishDirectJob(db, t, lease, sched.Success, board.Done)
		a.scheduleError(err)
		kick = true
		return
	}
	if a.autoClosed() {
		a.finishAutomation(c, board.Failed, "客户端退出，运行中断", 0, board.Failed)
		_, err = a.finishDirectJob(db, t, lease, sched.Permanent, "客户端退出，运行中断")
		a.scheduleError(err)
		return
	}
	if ctx.Err() != nil {
		a.finishAutomation(c, board.Cancelled, "已取消", tokens, "cancelled")
		_, err = a.finishDirectJob(db, t, lease, sched.Stopped, "已取消")
		a.scheduleError(err)
		kick = true
		return
	}
	if !started {
		next, ferr := a.finishDirectJob(db, t, lease, sched.Transient, runErr.Error())
		if ferr == nil && next.State == sched.Queued {
			_, uerr := a.Board.Update(c.ID, func(x *board.Card) error {
				if board.Terminal(x.State) || x.State != board.Running {
					return nil
				}
				x.State, x.Delivered, x.Note = board.Queued, true, runErr.Error()
				x.Runs = []board.Run{{Device: a.Identity.Device, Started: x.CreatedAt, Reason: "自动化准备"}}
				return nil
			})
			if uerr == nil {
				a.boardChanged()
			}
			retryAt = next.RetryAt
			kick = true
			return
		}
		if ferr == nil && next.State == sched.Human {
			a.finishAutomation(c, board.Failed, runErr.Error(), 0, board.Failed)
			kick = true
			return
		}
		if ferr != nil && !errors.Is(ferr, sched.ErrLease) && !errors.Is(ferr, sched.ErrState) {
			a.scheduleError(ferr)
		}
		kick = true
		return
	}
	a.finishAutomation(c, board.Failed, runErr.Error(), tokens, board.Failed)
	_, err = a.finishDirectJob(db, t, lease, sched.Permanent, runErr.Error())
	a.scheduleError(err)
	kick = true
}

func (a *App) executeAutomation(ctx context.Context, r localRule, c board.Card, check bool) {
	defer a.releaseAutomation(c.ID)
	if check {
		err := a.autoPrecheck(ctx, r)
		if err != nil {
			a.finishAutomation(c, board.Cancelled, "前置检查未通过，已跳过："+err.Error(), 0, "skipped_precheck")
			return
		}
	}
	state := board.Running
	if !r.direct() {
		state = board.Queued
	}
	out, err := a.Board.Update(c.ID, func(x *board.Card) error {
		if ctx.Err() != nil || x.State != board.Planning || x.Assignee != c.Assignee {
			return context.Canceled
		}
		x.State, x.Delivered = state, r.direct()
		x.Runs = nil
		if r.direct() {
			x.Runs = []board.Run{{Device: a.Identity.Device, Started: a.now(), Reason: "执行者"}}
		}
		return nil
	})
	if err != nil {
		return
	}
	a.boardChanged()
	if !r.direct() {
		a.deliverCard(ctx, out)
		return
	}
	answer, tokens, err := a.autoSession(ctx, r, out, nil)
	if err != nil {
		state, answer = board.Failed, err.Error()
	} else {
		state = board.Done
	}
	a.finishAutomation(c, state, answer, tokens, state)
}

func (a *App) finishAutomation(c board.Card, state, note string, tokens int, result string) {
	out, err := a.Board.Update(c.ID, func(x *board.Card) error {
		if board.Terminal(x.State) || x.Assignee != c.Assignee {
			return context.Canceled
		}
		x.State, x.Note = state, note
		run := board.Run{Device: a.Identity.Device, Started: c.CreatedAt}
		if len(x.Runs) > 0 {
			run = x.Runs[0]
		}
		run.Ended, run.Tokens, run.Result = a.now(), tokens, result
		x.Runs = []board.Run{run}
		return nil
	})
	if err == nil {
		a.boardChanged()
		if out.Room != "" {
			a.checkRoomTokenLimit(out.Room)
		}
		if board.Terminal(out.State) {
			a.cardDepsChanged(context.Background(), out)
		}
	}
}

func (a *App) autoPrecheck(parent context.Context, r localRule) error {
	w, err := a.ruleFolder(r)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(r.TimeoutSeconds)*time.Second)
	defer cancel()
	cmd := autoPrecheckCommand(ctx, r.Precheck)
	cmd.Dir = w.Dir
	proctree.OwnProcessGroup(cmd)
	cmd.Cancel = func() error { return proctree.KillTree(cmd) }
	if err = cmd.Start(); err != nil {
		return errors.New("无法启动检查命令")
	}
	proctree.Contain(cmd)
	err = cmd.Wait()
	_ = proctree.KillTree(cmd)
	if ctx.Err() != nil {
		return errors.New("超时或取消")
	}
	if err != nil {
		return fmt.Errorf("退出码 %d", cmd.ProcessState.ExitCode())
	}
	return nil
}

func (a *App) autoSession(ctx context.Context, r localRule, c board.Card, sending func() error) (string, int, error) {
	w, err := a.ruleFolder(r)
	if err != nil {
		return "", 0, err
	}
	kind := r.Runtime
	if kind == "" {
		kind = a.DefaultRuntimeFor("schedule")
	}
	// A bot's automation runs unattended, so it gets the tier a new task
	// gets (the user's default, capped by the project) rather than the
	// workspace tier, which would stop it on every step outside the folder.
	t := tasks.Task{ID: "task-auto-" + c.ID, Source: "bot:" + r.Bot, Title: c.Title, Runtime: kind, Permission: a.projectTier(w.ID, a.DefaultPermission()), CreatedAt: a.now(), UpdatedAt: a.now()}
	ctx = context.WithValue(context.WithValue(withTask(ctx, &t), autoRouteKey{}, r), autoLaneKey{}, t.ID)
	if err = a.checkBotWorkspace(ctx, w.Dir); err != nil {
		return "", 0, err
	}
	if r.Worktree {
		// A run tried again goes on in the copy its first try made.
		if old, ok := a.Tasks.Get(w.ID, t.ID); ok && old.Worktree != nil {
			if _, err := os.Stat(old.Worktree.Path); err == nil {
				t.Worktree = old.Worktree
			}
		}
		if t.Worktree == nil {
			if t.Worktree, err = a.PrepareWorktree(w, t.ID); err != nil {
				return "", 0, err
			}
		}
	}
	if err = a.Tasks.Put(w.ID, t); err != nil {
		return "", 0, err
	}
	if a.cfg.TaskChanged != nil {
		a.cfg.TaskChanged(w.ID, t.ID)
		defer a.cfg.TaskChanged(w.ID, t.ID)
	}
	p, err := a.openRuntime(ctx, w.ID, kind, t.Worktree)
	if err != nil {
		return "", 0, err
	}
	a.openAutoLane(t.ID, p)
	defer func() { go a.closeAutoLane(t.ID, p) }()
	if p.Spec.Owner != "" || r.Model != "" && (p.Spec.Model != r.Model || p.Spec.Credential != r.Credential || r.Effort != "" && p.Spec.ReasoningEffort != r.Effort) {
		return "", 0, errors.New("运行时正在使用其他模型，未发送任务")
	}
	if p.Stopping() {
		return "", 0, errors.New("执行者连接已断开")
	}
	select {
	case <-p.Exited():
		return "", 0, errors.New("执行者连接已断开")
	default:
	}
	return a.runAutoTurn(ctx, p, w.ID, t.ID, c.Body, sending)
}

// runAutoTurn sends one prompt and waits for the turn. sending, when given,
// runs right before the prompt leaves: from there on the work may be under
// way, so the same prompt must not be sent again.
func (a *App) runAutoTurn(ctx context.Context, p *alrt.Process, ws, sid, body string, sending func() error) (string, int, error) {
	s := &pluginSession{ws: ws, id: sid, runtime: p.ID, view: events.NewSession(sid)}
	a.sessions.mu.Lock()
	a.sessions.get(ws, sid)
	a.sessions.byID[ws+"\x00"+sid] = s
	a.sessions.mu.Unlock()
	defer func() {
		a.sessions.mu.Lock()
		delete(a.sessions.byID, ws+"\x00"+sid)
		a.sessions.mu.Unlock()
	}()
	if ctx.Err() != nil {
		return "", 0, ctx.Err()
	}
	if sending != nil {
		if err := sending(); err != nil {
			return "", 0, err
		}
	}
	_, err := a.promptTask(ctx, p, ws, sid, body)
	if err == nil {
		err = p.Wait(ctx, sid)
	}
	if ctx.Err() != nil {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = a.CancelSession(stop, p.ID, sid)
	}
	if err != nil {
		return "", 0, err
	}
	a.settle(p, s)
	a.sessions.mu.Lock()
	text, failed := lastAnswer(s.view)
	snap := s.view.Snapshot()
	tokens := 0
	for _, entry := range s.view.UsageLog {
		tokens += entry.Usage.Total()
	}
	a.sessions.mu.Unlock()
	if err = a.Tasks.SaveTranscript(ws, sid, snap); err != nil {
		return text, tokens, err
	}
	if failed != "" {
		return text, tokens, errors.New(failed)
	}
	if strings.TrimSpace(text) == "" {
		return "", tokens, errors.New("执行者没有返回结果")
	}
	return text, tokens, nil
}

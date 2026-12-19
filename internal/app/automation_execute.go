package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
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
	st.mu.Lock()
	defer st.mu.Unlock()
	if cancel := st.cancel[id]; cancel != nil {
		cancel()
	}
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
	if err := a.trackDeliveryLocked(c.ID, autoDelivery{Bot: r.Bot, Results: r.Results, URLKey: r.URLKey, Local: local}); err != nil {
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
	answer, tokens, err := a.autoSession(ctx, r, out)
	if err != nil {
		state, answer = board.Failed, err.Error()
	} else {
		state = board.Done
	}
	a.finishAutomation(c, state, answer, tokens, state)
}

func (a *App) finishAutomation(c board.Card, state, note string, tokens int, result string) {
	_, err := a.Board.Update(c.ID, func(x *board.Card) error {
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

func (a *App) autoSession(ctx context.Context, r localRule, c board.Card) (string, int, error) {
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
		t.Worktree, err = a.PrepareWorktree(w, t.ID)
		if err != nil {
			return "", 0, err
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
	return a.runAutoTurn(ctx, p, w.ID, t.ID, c.Body)
}

func (a *App) runAutoTurn(ctx context.Context, p *alrt.Process, ws, sid, body string) (string, int, error) {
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

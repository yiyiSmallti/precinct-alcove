package app

import (
	"cmp"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// OrchestrationPlugin is the panel source of orchestration's runs, tasks
// and decision gates (task panel rows).
const OrchestrationPlugin = "alcove/orchestration"

// orchShown is how long a run with nothing left to do stays on the board.
const orchShown = 24 * time.Hour

func (a *App) orchestrationPanelTasks() []PanelTask {
	a.orch.watch.Lock()
	defer a.orch.watch.Unlock()
	// New runs show through their cards; their decision gates keep one
	// compatibility row until the panel itself reads a card's question.
	var out []PanelTask
	for _, r := range a.orch.rows {
		if a.orch.legacy[r.ID] || strings.HasPrefix(r.ID, "gate_") {
			out = append(out, r)
		}
	}
	return out
}

// refreshOrchestration makes the board's rows anew and has the panel redraw
// when they changed. The rows are kept because the panel asks for them on
// every frame.
func (a *App) refreshOrchestration() {
	v, err := a.orchestrated()
	if err != nil {
		return
	}
	rows := a.orchestrationRows(v)
	legacyRuns, legacy := map[string]bool{}, map[string]bool{}
	for _, r := range v.runs {
		if !v.carded[r.ID] {
			legacyRuns[r.ID], legacy[r.ID] = true, true
		}
	}
	for _, s := range v.tasks {
		if !legacyRuns[s.Run] {
			continue
		}
		legacy[s.ID] = true
		for _, g := range s.gates {
			legacy[g.ID] = true
		}
	}
	a.orch.watch.Lock()
	same := len(rows) == 0 && len(a.orch.rows) == 0 || reflect.DeepEqual(rows, a.orch.rows)
	a.orch.rows, a.orch.legacy = rows, legacy
	a.orch.watch.Unlock()
	a.syncOrchestrationCards(v, rows)
	if !same {
		a.panelChanged()
	}
}

// waitsForGate is why a dispatch of a task with an open gate is not started.
const waitsForGate = "等决策门的答复"

func agentTitle(id string) string {
	if id == indexAgent {
		return "内置执行者"
	}
	if g, ok := agents.Get(id); ok {
		return g.Title
	}
	return id
}

func (a *App) orchestrationRows(v *orchView) []PanelTask {
	reasons := map[string]string{}
	if len(v.runs) > 0 {
		for _, e := range v.db.Queue() {
			reasons[e.ID] = e.Reason
		}
	}
	// Questions without an answer, by the dispatch that asked.
	asked := map[string]Mail{}
	if len(v.dispatches) > 0 {
		for _, m := range a.mailbox().List() {
			if d := strings.TrimPrefix(m.From, "dispatch:"); m.Type == mailQuestion && m.ReplyTo == "" && d != m.From {
				asked[m.ID] = m
			} else if m.ReplyTo != "" {
				delete(asked, m.ReplyTo)
			}
		}
	}
	questions := map[string]string{}
	for _, m := range asked {
		questions[strings.TrimPrefix(m.From, "dispatch:")] = cmp.Or(m.Body, m.Subject)
	}
	var out []PanelTask
	row := func(at time.Time, t sidecar.PanelTask) {
		t.Origin = "编排"
		session := ""
		if s := v.byTask[t.ID]; s != nil {
			if d, ok := s.last(); ok {
				session = d.Job.Session
			}
		}
		var deps *OrchDeps
		if s := v.byTask[t.ID]; s != nil {
			d := v.depsOf(s)
			deps = &d
		}
		out = append(out, PanelTask{Plugin: OrchestrationPlugin, Session: session, PanelTask: t, UpdatedAt: at, Deps: deps})
	}
	for _, r := range v.runs {
		at, busy := r.t.Updated, false
		var kids []*orchTaskState
		done := 0
		for _, s := range v.tasks {
			if s.Run != r.ID {
				continue
			}
			kids = append(kids, s)
			st := v.status(s)
			if st == statusCompleted {
				done++
			} else if st != statusCancelled {
				busy = true
			}
			if s.t.Updated.After(at) {
				at = s.t.Updated
			}
			if last, ok := s.last(); ok && last.t.Updated.After(at) {
				at = last.t.Updated
			}
		}
		closed := r.t.State != sched.Queued
		if len(kids) == 0 || closed || !busy && a.now().Sub(at) > orchShown {
			continue
		}
		state := board.Running
		if !busy {
			state = board.Done
		}
		row(at, sidecar.PanelTask{ID: r.ID, Title: oneLineClip(r.Objective, 80), State: state, WorkspaceID: r.Workspace,
			Detail:  fmt.Sprintf("编排运行，完成 %d / %d 个任务。", done, len(kids)),
			Actions: []sidecar.PanelAction{{ID: "close", Label: "结束运行", Style: "danger"}}})
		for i, s := range kids {
			a.orchestrationTaskRows(v, s, i, reasons, questions, row)
		}
	}
	return out
}

func (a *App) orchestrationTaskRows(v *orchView, s *orchTaskState, order int, reasons, questions map[string]string, row func(time.Time, sidecar.PanelTask)) {
	t := sidecar.PanelTask{ID: s.ID, ParentID: s.Run, Title: s.Title, WorkspaceID: s.Workspace, Order: order}
	if s.Parent != "" {
		t.ParentID = s.Parent
	}
	var detail []string
	at := s.t.Updated
	last, tried := s.last()
	st := v.status(s)
	switch st {
	case statusPending:
		t.State = board.Queued
		detail = append(detail, "等待前置任务完成。")
	case statusReady:
		t.State = board.Queued // not the user's to start: the coordinator does
		detail = append(detail, "前置都已完成，等主控派发。")
	case statusBlocked:
		t.State = board.Waiting
		detail = append(detail, "被挡住，等决定。")
	case statusCompleted:
		t.State = board.Done
	case statusFailed:
		t.State = board.Failed
	case statusCancelled:
		t.State = board.Cancelled
	case statusDispatched:
		t.State = board.Running
		if last.t.State == sched.Queued {
			t.State = board.Queued
			why := cmp.Or(reasons[last.ID], "马上开始")
			if why == "马上开始" && len(v.blockedBy(s)) > 0 {
				why = "等待前置任务完成"
			}
			if len(s.openGates()) > 0 {
				why = waitsForGate
			}
			detail = append(detail, why+"。")
		} else if w := a.getWatch(last.ID); w != nil && w.state == "waiting" {
			detail = append(detail, "执行者在等你处理，打开它的会话查看。")
		}
		if q := questions[last.ID]; q != "" {
			detail = append(detail, "它问主控："+clipText(q, 1000))
		}
	}
	if tried {
		t.Executor, at = last.Job.Agent, maxTime(at, last.t.Updated)
		if tree := a.workerTree(last.Job); tree != nil {
			t.Worktree = tree.Name
		}
		detail = append(detail, "执行者："+agentTitle(last.Job.Agent)+withModel(last.Job))
		if !last.active() && last.end.Text != "" {
			detail = append(detail, clipText(last.end.Text, 2000))
		}
	}
	if s.note != nil && s.note.Note != "" {
		detail = append(detail, "进度："+s.note.Note)
	}
	for i, d := range s.tries {
		at := sidecar.PanelAttempt{ID: d.ID, Attempt: i + 1, RetryOf: d.Job.RetryOf, State: a.dispatchState(v, d, nil), Executor: d.Job.Agent}
		if !d.active() {
			at.Summary = clipText(d.end.Text, 400)
		}
		t.Attempts = append(t.Attempts, at)
	}
	switch {
	case tried && last.active():
		t.Actions = []sidecar.PanelAction{{ID: "stop", Label: "停止执行者", Style: "danger"}}
	case tried && (st == statusFailed || st == statusReady):
		t.Actions = []sidecar.PanelAction{{ID: "retry", Label: "再派一次", Style: "primary"}}
	}
	t.Detail = strings.Join(detail, "\n\n")
	row(at, t)
	for i, g := range s.openGates() {
		gate := sidecar.PanelTask{ID: g.ID, ParentID: s.ID, Title: oneLineClip(g.Question, 80), State: board.Waiting, WorkspaceID: s.Workspace, Order: i,
			Detail: "任务「" + s.Title + "」要先作决定：\n\n" + clipText(g.Question, 8000)}
		for i, o := range g.Options {
			gate.Actions = append(gate.Actions, sidecar.PanelAction{ID: fmt.Sprintf("answer:%d", i), Label: oneLineClip(o, 24)})
		}
		if len(g.Options) == 0 {
			gate.Actions = []sidecar.PanelAction{{ID: "approve", Label: "同意", Style: "primary"}, {ID: "reject", Label: "不同意"}}
		}
		row(g.at, gate)
	}
}

func withModel(job workerJob) string {
	out := ""
	if job.Model != "" {
		out = "，模型 " + job.Model
	}
	if job.Effort != "" {
		out += "，推理强度 " + job.Effort
	}
	return out
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// editOrchestration does what a button of a row says, as the user.
func (a *App) editOrchestration(id string, change map[string]any) error {
	action, _ := change["action"].(string)
	a.orch.mu.Lock()
	defer a.orch.mu.Unlock()
	defer a.refreshOrchestration()
	v, err := a.orchestrated()
	if err != nil {
		return err
	}
	if t, ok := v.db.Get(id); ok && t.Kind == orchGateKind {
		g, answer := read[orchGate](t), ""
		var i int
		switch _, err := fmt.Sscanf(action, "answer:%d", &i); {
		case action == "approve":
			answer = "同意"
		case action == "reject":
			answer = "不同意"
		case err == nil && i >= 0 && i < len(g.Options):
			answer = g.Options[i]
		default:
			return fmt.Errorf("决策门没有这个选项")
		}
		_, err := a.answerGate(v, id, "user", answer)
		return err
	}
	if _, ok := v.run(id); ok && (action == "close" || action == "cancel") {
		return a.closeRun(v, id, "user")
	}
	s := v.byTask[id]
	if s == nil {
		return fmt.Errorf("任务不在了")
	}
	if isAnswerAction(action) {
		return a.answerTaskCardAction(v, s, action, "")
	}
	last, ok := s.last()
	if action == "stop" || action == "cancel" {
		handled, err := a.stopTask(v, s, action == "cancel")
		if handled {
			return err
		}
	}
	switch {
	case action == "retry" && ok && !last.active():
		if s.broken() {
			// It takes a person to try again, and this is one.
			n := orchNote{Task: s.ID, Status: statusReady, By: "user"}
			if s.note != nil {
				n.Note = s.note.Note
			}
			if _, err := record(v.db, orchNoteKind, requestID("note_", queuedMsgID()), s.ID, n); err != nil {
				return err
			}
			if v, err = a.orchestrated(); err != nil {
				return err
			}
			s = v.byTask[id]
		}
		job := last.Job
		in := workerInput{Task: s.ID, Agent: job.Agent, Model: job.Model, Effort: job.Effort, Permission: job.Permission, Workspace: job.Workspace, KeepOpen: job.KeepOpen}
		a.again(s, last, &in)
		c := orchCaller{Address: "user", Workspace: job.Workspace}
		if parent, ok := v.dispatch(last.t.Parent); ok && parent.active() {
			c = orchCaller{Address: "dispatch:" + parent.ID, Dispatch: parent.ID, Workspace: job.Workspace}
		}
		_, err := a.startWorker(v, c, queuedMsgID(), in)
		return err
	}
	return fmt.Errorf("任务的状态已经变了，刷新后再看")
}

// dispatchState is a dispatch's state in one word.
func (a *App) dispatchState(_ *orchView, d orchDispatch, infos map[string]mesh.TerminalSessionInfo) string {
	switch d.t.State {
	case sched.Queued:
		return "queued"
	case sched.Succeeded:
		return "succeeded"
	case sched.Cancelled:
		return "stopped"
	case sched.Running:
		w := a.getWatch(d.ID)
		switch {
		case w != nil && w.launching:
			return "starting"
		case infos != nil:
			if s := a.sessionState(infos, d.Job.Workspace, d.Job.Session).State; s != "launching" {
				return s
			}
			return "starting"
		case w != nil && (w.state == "waiting" || w.state == "idle"):
			return w.state
		}
		return "running"
	}
	if d.end.Reported {
		return "failed"
	}
	return "lost"
}

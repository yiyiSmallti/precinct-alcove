package app

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type runInfo struct {
	orchRun
	State       string `json:"state"`
	Coordinator string `json:"coordinator,omitempty"`
	Tasks       int    `json:"tasks"`
	Completed   int    `json:"completed"`
}

type taskInfo struct {
	orchTask
	Status   string          `json:"status"`
	Deps     []string        `json:"deps"`
	Blocked  []string        `json:"blockedBy"`
	Gates    []orchGateState `json:"openGates,omitempty"`
	Dispatch string          `json:"dispatch,omitempty"`
	Note     string          `json:"note,omitempty"`
	Result   string          `json:"result,omitempty"`
}

type dispatchInfo struct {
	ID        string    `json:"id"`
	Run       string    `json:"run"`
	Task      string    `json:"task"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
	Agent     string    `json:"agent"`
	Model     string    `json:"model,omitempty"`
	Effort    string    `json:"effort,omitempty"`
	Depth     int       `json:"depth"`
	Parent    string    `json:"parent,omitempty"`
	Session   string    `json:"session"`
	Workspace string    `json:"workspace"`
	Worktree  string    `json:"worktree,omitempty"`
	Branch    string    `json:"branch,omitempty"`
	RetryOf   string    `json:"retryOf,omitempty"`
	Started   time.Time `json:"startedAt,omitzero"`
	Ended     time.Time `json:"endedAt,omitzero"`
	Outcome   string    `json:"outcome,omitempty"`
	Report    string    `json:"report,omitempty"`
	// Terminal is active, reclaimable (closes at AutoReleaseAt), retained
	// or released.
	Terminal      string    `json:"terminal"`
	AutoReleaseAt time.Time `json:"autoReleaseAt,omitzero"`
}

func (v *orchView) runInfo(r orchRunState) runInfo {
	out := runInfo{orchRun: r.orchRun, State: "open", Coordinator: v.leader[r.ID]}
	if r.t.State != sched.Queued {
		out.State = "closed"
	}
	for _, s := range v.tasks {
		if s.Run == r.ID {
			out.Tasks++
			if v.status(s) == statusCompleted {
				out.Completed++
			}
		}
	}
	return out
}

func (v *orchView) taskInfo(s *orchTaskState, brief bool) taskInfo {
	out := taskInfo{orchTask: s.orchTask, Status: v.status(s), Deps: []string{}, Gates: s.openGates(), Result: s.result}
	out.Deps = append(out.Deps, v.taskDeps(s)...)
	out.Blocked = append([]string{}, v.blockedBy(s)...)
	if d, ok := s.last(); ok {
		out.Dispatch = d.ID
		if out.Result == "" {
			out.Result = d.end.Text
		}
	}
	if s.note != nil {
		out.Note = s.note.Note
	}
	if brief {
		out.Spec = ""
	}
	return out
}

func (a *App) dispatchInfo(v *orchView, d orchDispatch, infos map[string]mesh.TerminalSessionInfo) dispatchInfo {
	job := d.Job
	out := dispatchInfo{ID: d.ID, Run: job.Run, Task: job.Task, Title: job.Title, State: a.dispatchState(v, d, infos), Agent: job.Agent, Model: job.Model, Effort: job.Effort,
		Depth: job.Depth, Parent: d.t.Parent, Session: job.Session, Workspace: job.Workspace, RetryOf: job.RetryOf, Outcome: d.end.Outcome, Report: d.end.Text, Terminal: "active"}
	if n := len(d.t.Runs); n > 0 {
		out.Started, out.Ended = d.t.Runs[0].Started, d.t.Runs[n-1].Ended
	}
	if tree := a.workerTree(job); tree != nil {
		out.Worktree, out.Branch = tree.Path, tree.Branch
	}
	if d.t.State == sched.Queued {
		for _, e := range v.db.Queue() {
			if e.ID == d.ID {
				out.Reason = e.Reason
			}
		}
		if s := v.byTask[job.Task]; s != nil && len(s.openGates()) > 0 {
			out.Reason = waitsForGate
		} else if s != nil && out.Reason == "" && len(v.blockedBy(s)) > 0 {
			out.Reason = "等待前置任务完成"
		}
		if out.Reason == "" && workersBusy(v.db, d.t.Parent) >= a.orchLimits().Workers {
			out.Reason = "同时工作的执行者已达到上限"
		}
	}
	if !d.active() {
		live := a.sessionState(infos, job.Workspace, job.Session)
		switch {
		case job.Agent == indexAgent || live.State == "exited":
			out.Terminal = "released"
		default:
			out.Terminal = "retained"
			if out.AutoReleaseAt = a.releaseAt(v, d, live); !out.AutoReleaseAt.IsZero() {
				out.Terminal = "reclaimable"
			}
		}
	}
	return out
}

// workerTree is the worktree a worker is in: its own once made.
func (a *App) workerTree(job workerJob) *worktree.Info {
	if t, ok := a.Tasks.Get(job.Workspace, job.Session); ok {
		return t.Worktree
	}
	return job.Tree
}

// orch runs one command that only reads.
func orchRead(path string, fn func(context.Context, *controlCall, *orchView, orchCaller) (any, error)) {
	controlHandlers[path] = func(ctx context.Context, q *controlCall) (any, error) {
		v, err := q.a.orchestrated()
		if err != nil {
			return nil, err
		}
		c, err := q.caller(v)
		if err != nil {
			return nil, err
		}
		return fn(ctx, q, v, c)
	}
}

// orchWrite runs one that checks and then changes, one at a time.
func orchWrite(path string, fn func(*controlCall, *orchView, orchCaller) (any, error)) {
	orchRead(path, func(_ context.Context, q *controlCall, _ *orchView, c orchCaller) (any, error) {
		q.a.orch.mu.Lock()
		defer q.a.orch.mu.Unlock()
		v, err := q.a.orchestrated()
		if err != nil {
			return nil, err
		}
		out, err := fn(q, v, c)
		q.a.refreshOrchestration()
		return out, err
	})
}

func (q *controlCall) dispatch(v *orchView) (orchDispatch, error) {
	d, ok := v.dispatch(q.str("dispatch"))
	if !ok {
		return d, refuse("dispatch_not_found", "用 worker-list --all 查看", "没有派发 %s", q.str("dispatch"))
	}
	return d, nil
}

func init() {
	orchWrite("orchestration run-create", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		if q.str("workspace") != "" || c.Workspace == "" {
			if w, err := q.workspace(); err == nil {
				c.Workspace = w.ID
			} else if q.str("workspace") != "" {
				return nil, err
			}
		}
		r, err := q.a.createRun(v, c, q.Request, q.str("objective"))
		return map[string]any{"run": r, "coordinator": c.Address}, err
	})
	orchWrite("orchestration run-use", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		r, err := v.runOf(c, q.str("run"))
		if err != nil {
			return nil, err
		}
		if r.t.State != sched.Queued {
			return nil, refuse("run_closed", "", "运行 %s 已经结束", r.ID)
		}
		return map[string]any{"run": r.orchRun, "coordinator": c.Address}, q.a.bindRun(v, c, q.Request, r.ID)
	})
	orchRead("orchestration run-current", func(_ context.Context, q *controlCall, v *orchView, c orchCaller) (any, error) {
		r, err := v.runOf(c, "")
		if err != nil {
			return nil, err
		}
		return map[string]any{"run": v.runInfo(r), "caller": c}, nil
	})
	orchRead("orchestration run-list", func(_ context.Context, q *controlCall, v *orchView, _ orchCaller) (any, error) {
		out := []runInfo{}
		for _, r := range v.runs {
			if r.t.State == sched.Queued || q.on("all") {
				out = append(out, v.runInfo(r))
			}
		}
		return map[string]any{"runs": out}, nil
	})
	orchRead("orchestration run-show", func(_ context.Context, q *controlCall, v *orchView, c orchCaller) (any, error) {
		r, err := v.runOf(c, q.str("run"))
		if err != nil {
			return nil, err
		}
		tasks, workers, infos := []taskInfo{}, []dispatchInfo{}, q.a.terminalInfos()
		for _, s := range v.tasks {
			if s.Run == r.ID {
				tasks = append(tasks, v.taskInfo(s, true))
			}
		}
		for _, d := range v.dispatches {
			if d.Job.Run == r.ID {
				workers = append(workers, q.a.dispatchInfo(v, d, infos))
			}
		}
		return map[string]any{"run": v.runInfo(r), "tasks": tasks, "workers": workers}, nil
	})
	orchWrite("orchestration run-close", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		r, err := v.runOf(c, q.str("run"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"closed": r.ID}, q.a.closeRun(v, r.ID, c.Address)
	})

	orchWrite("orchestration task-create", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		t, err := q.newTask(v, c)
		if err != nil {
			return nil, err
		}
		if v, err = q.a.orchestrated(); err != nil {
			return nil, err
		}
		return map[string]any{"task": v.taskInfo(v.byTask[t.ID], true)}, nil
	})
	orchRead("orchestration task-list", func(_ context.Context, q *controlCall, v *orchView, c orchCaller) (any, error) {
		r, err := v.runOf(c, q.str("run"))
		if err != nil {
			return nil, err
		}
		out := []taskInfo{}
		for _, s := range v.tasks {
			if s.Run != r.ID {
				continue
			}
			t := v.taskInfo(s, q.on("brief"))
			if q.on("ready") && t.Status != statusReady || q.str("status") != "" && t.Status != q.str("status") {
				continue
			}
			out = append(out, t)
		}
		return map[string]any{"run": r.ID, "tasks": out}, nil
	})
	orchWrite("orchestration task-update", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		id := q.str("task")
		if err := q.a.updateTask(v, c, q.Request, id, taskUpdate{q.str("status"), q.str("note"), q.str("result")}); err != nil {
			return nil, err
		}
		v, err := q.a.orchestrated()
		if err != nil {
			return nil, err
		}
		return map[string]any{"task": v.taskInfo(v.byTask[id], true)}, nil
	})

	controlHandlers["orchestration worker-start"] = workerStart
	orchRead("orchestration worker-list", func(_ context.Context, q *controlCall, v *orchView, c orchCaller) (any, error) {
		run := q.str("run")
		if r, err := v.runOf(c, run); err == nil {
			run = r.ID
		} else if run != "" {
			return nil, err
		}
		out, infos := []dispatchInfo{}, q.a.terminalInfos()
		for _, d := range slices.Backward(v.dispatches) {
			if run != "" && d.Job.Run != run {
				continue
			}
			info := q.a.dispatchInfo(v, d, infos)
			if info.Report = ""; d.active() || info.Terminal != "released" || q.on("all") {
				out = append(out, info)
			}
		}
		return map[string]any{"run": run, "workers": out}, nil
	})
	orchRead("orchestration worker-show", func(_ context.Context, q *controlCall, v *orchView, _ orchCaller) (any, error) {
		d, err := q.dispatch(v)
		if err != nil {
			return nil, err
		}
		return map[string]any{"dispatch": q.a.dispatchInfo(v, d, q.a.terminalInfos())}, nil
	})
	orchRead("orchestration worker-read", func(_ context.Context, q *controlCall, v *orchView, _ orchCaller) (any, error) {
		d, err := q.dispatch(v)
		if err != nil {
			return nil, err
		}
		return q.conversation(d.Job.Workspace, d.Job.Session)
	})
	orchRead("orchestration brief", func(_ context.Context, q *controlCall, v *orchView, _ orchCaller) (any, error) {
		d, err := q.dispatch(v)
		if err != nil {
			return nil, err
		}
		return map[string]any{"dispatch": d.ID, "text": q.a.workerPrompt(d, v.byTask[d.Job.Task])}, nil
	})
	orchWrite("orchestration worker-stop", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		d, err := q.dispatch(v)
		if err != nil {
			return nil, err
		}
		if d.ID == c.Dispatch {
			return nil, refuse("invalid_argument", "用 send --type worker_done 汇报", "执行者不能停掉自己")
		}
		if !d.active() {
			return map[string]any{"dispatch": d.ID, "state": q.a.dispatchState(v, d, nil), "stopped": false}, nil
		}
		return map[string]any{"dispatch": d.ID, "state": "stopped", "stopped": true}, q.a.stopWorker(v, d, "")
	})
	orchWrite("orchestration worker-abandon", func(q *controlCall, v *orchView, _ orchCaller) (any, error) {
		d, err := q.dispatch(v)
		if err != nil {
			return nil, err
		}
		if d.active() {
			if _, err := v.db.Cancel("stop/"+d.ID, d.ID); err != nil {
				return nil, err
			}
			q.a.setWatch(d.ID, nil)
		}
		return map[string]any{"dispatch": d.ID, "state": "abandoned", "session": d.Job.Session}, nil
	})
	orchWrite("orchestration worker-release", func(q *controlCall, v *orchView, _ orchCaller) (any, error) {
		d, err := q.dispatch(v)
		if err != nil {
			return nil, err
		}
		if d.active() {
			return nil, refuse("dispatch_active", "要停掉它用 worker-stop", "执行者还没结束")
		}
		live := q.a.sessionState(q.a.terminalInfos(), d.Job.Workspace, d.Job.Session)
		if d.Job.Agent == indexAgent || live.State == "exited" {
			return map[string]any{"dispatch": d.ID, "terminal": "released", "already": true}, nil
		}
		if live.State == "running" {
			return nil, refuse("worker_busy", "等它停下来，或用 terminal close 关掉", "执行者的会话又在干活了")
		}
		q.a.haltSession(d.Job)
		return map[string]any{"dispatch": d.ID, "terminal": "released"}, nil
	})
	orchWrite("orchestration worker-keep-open", func(q *controlCall, v *orchView, _ orchCaller) (any, error) {
		d, err := q.dispatch(v)
		if err != nil {
			return nil, err
		}
		value := "keep"
		if q.on("off") {
			value = "release"
		}
		_, err = record(v.db, orchKeepKind, requestID("keep_", q.Request), d.ID, value)
		return map[string]any{"dispatch": d.ID, "keepOpen": !q.on("off")}, err
	})

	orchWrite("orchestration send", sendMail)
	controlHandlers["orchestration check"] = checkMail
	orchRead("orchestration inbox", func(_ context.Context, q *controlCall, v *orchView, c orchCaller) (any, error) {
		r, err := v.runOf(c, q.str("run"))
		if err != nil {
			return nil, err
		}
		n, err := q.num("limit", 50)
		if err != nil {
			return nil, err
		}
		type line struct {
			Mail
			Read bool `json:"read"`
		}
		out := []line{}
		for _, m := range q.a.mailbox().List() {
			if m.Run == r.ID {
				out = append(out, line{m, !m.ReadAt.IsZero()})
			}
		}
		return map[string]any{"run": r.ID, "messages": out[max(0, len(out)-n):]}, nil
	})
	controlHandlers["orchestration ask"] = askQuestion
	orchWrite("orchestration reply", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		old, ok := q.a.mailbox().Get(q.str("id"))
		if !ok {
			// A gate is answered by its id all the same.
			if t, found := v.db.Get(q.str("id")); found && t.Kind == orchGateKind {
				g, err := q.a.answerGate(v, t.ID, c.Address, q.str("body"))
				return map[string]any{"gate": g.ID, "answer": q.str("body")}, err
			}
			return nil, refuse("message_not_found", "用 inbox 查看", "没有消息 %s", q.str("id"))
		}
		if err := checkText("答复", q.str("body")); err != nil {
			return nil, err
		}
		if d, ok := v.dispatch(old.From); ok {
			if err := v.reachable(d); err != nil {
				return nil, err
			}
		}
		m, err := q.a.mailbox().Send(Mail{ID: requestID("msg_", q.Request), Run: old.Run, From: c.Address, To: old.From, Type: mailStatus, Task: old.Task, Dispatch: old.Dispatch,
			Subject: "答复：" + oneLineClip(old.Subject, 80), Body: q.str("body"), ReplyTo: old.ID, Thread: cmp.Or(old.Thread, old.ID)})
		if err != nil {
			return nil, err
		}
		if slices.Contains(v.addresses(c), old.To) {
			err = q.a.mailbox().Ack("reply/"+m.ID, old.ID)
		}
		return map[string]any{"message": m}, err
	})

	orchWrite("orchestration gate-create", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		options, err := q.list("options")
		if err != nil {
			return nil, err
		}
		g, err := q.a.createGate(v, c, q.Request, q.str("task"), q.str("question"), options)
		return map[string]any{"gate": g}, err
	})
	orchWrite("orchestration gate-resolve", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		g, err := q.a.answerGate(v, q.str("id"), c.Address, q.str("resolution"))
		return map[string]any{"gate": g, "answer": q.str("resolution")}, err
	})
	orchRead("orchestration gate-list", func(_ context.Context, q *controlCall, v *orchView, c orchCaller) (any, error) {
		r, err := v.runOf(c, q.str("run"))
		if err != nil {
			return nil, err
		}
		out := []orchGateState{}
		for _, s := range v.tasks {
			for _, g := range s.gates {
				if s.Run == r.ID && (g.open || q.on("all")) {
					out = append(out, g)
				}
			}
		}
		return map[string]any{"run": r.ID, "gates": out}, nil
	})
}

func (q *controlCall) newTask(v *orchView, c orchCaller) (orchTask, error) {
	r, err := v.runOf(c, q.str("run"))
	if err != nil {
		return orchTask{}, err
	}
	deps, err := q.list("deps")
	if err != nil {
		return orchTask{}, err
	}
	if q.str("workspace") != "" {
		w, err := q.workspace()
		if err != nil {
			return orchTask{}, err
		}
		c.Workspace = w.ID
	}
	return q.a.createTask(v, c, q.Request, r.ID, taskInput{Title: q.str("title"), Spec: q.str("spec"), Parent: q.str("parent"), Deps: deps})
}

// launchChoice reads and checks which agent, with what, a command starts.
func (q *controlCall) launchChoice(ctx context.Context) (agent, model, effort string, err error) {
	agent, model, effort = q.str("agent"), q.str("model"), q.str("effort")
	if agent == "" {
		agent = q.a.defaultAgent(q.Caller.Session, q.workspaceID())
	}
	if agent == "dsh" || agent == "native" {
		agent = indexAgent
	}
	if agent == indexAgent {
		if model != "" || effort != "" {
			if _, err := q.a.indexPick(nil, model, effort); err != nil {
				return "", "", "", err
			}
		}
		return agent, model, effort, nil
	}
	if _, ok := agents.Get(agent); !ok {
		return "", "", "", refuse("agent_not_found", "用 agent list 查看", "没有执行者「%s」", agent)
	}
	if termsess.Find(ctx, agent) == "" {
		return "", "", "", refuse("agent_not_installed", "先在设置的 Agent 页安装", "本机没有安装 %s", agentTitle(agent))
	}
	controls := termsess.StartupControls(agent)
	if model != "" && !controls.Model {
		return "", "", "", refuse("invalid_argument", "", "%s 不能在启动时选模型", agentTitle(agent))
	}
	if strings.HasPrefix(model, "-") {
		return "", "", "", refuse("invalid_argument", "", "模型名不对：%s", model)
	}
	if effort != "" {
		if model == "" {
			return "", "", "", refuse("invalid_argument", "", "--effort 要和 --model 一起写")
		}
		if !slices.Contains(controls.Efforts, effort) {
			return "", "", "", refuse("invalid_argument", "可选："+strings.Join(controls.Efforts, "、"), "%s 没有推理强度「%s」", agentTitle(agent), effort)
		}
	}
	return agent, model, effort, nil
}

// defaultAgent is the caller's own kind, else the one new tasks in workspace
// id start with.
func (a *App) defaultAgent(session, id string) string {
	if _, t, ok := a.findSession(session); ok && t.IsTerminal() && t.Terminal.Program != termsess.Shell {
		return t.Terminal.Program
	}
	if kind := a.DefaultRuntimeIn(id); kind != indexAgent {
		if _, ok := agents.Get(kind); ok {
			return kind
		}
	}
	return indexAgent
}

// tree resolves --worktree for a start: a new one, the caller's own folder
// (nil is the workspace's), or one a task has.
func (q *controlCall) tree(w string) (fresh bool, tree *worktree.Info, err error) {
	switch sel := cmp.Or(q.str("worktree"), "current"); sel {
	case "new", "new-child", "new-top-level":
		if _, err := q.a.WorktreeAvailable(w); err != nil {
			return false, nil, refuse("worktree_unavailable", "改用 --worktree current", "这个工作区建不了独立工作树：%v", err)
		}
		return true, nil, nil
	case "current":
		if q.str("name") != "" || q.str("base-branch") != "" {
			return false, nil, refuse("invalid_argument", "加上 --worktree new", "--name 和 --base-branch 只用于新建工作树")
		}
		if ws, t, ok := q.a.findSession(q.Caller.Session); ok && ws == w {
			return false, t.Worktree, nil
		}
		if at, t := q.a.place(q.Caller.Cwd); at != nil && at.ID == w && t != nil {
			return false, t.Worktree, nil
		}
		return false, nil, nil
	default:
		ws, info, err := q.a.findWorktree(sel)
		if err == nil && ws != w {
			err = refuse("invalid_argument", "", "工作树 %s 不属于这个工作区", sel)
		}
		return false, info, err
	}
}

func workerStart(ctx context.Context, q *controlCall) (any, error) {
	a := q.a
	agent, model, effort, err := q.launchChoice(ctx)
	if err != nil {
		return nil, err
	}
	if _, why := a.taskPermission(q.str("permission")); why != "" {
		return nil, refuse("invalid_argument", "", "%s", why)
	}
	if q.str("permission") != "" && agent != indexAgent {
		return nil, refuse("invalid_argument", "", "--permission 只用于 Index 执行者")
	}
	if (q.str("task") == "") == (q.str("spec") == "") {
		return nil, refuse("invalid_argument", "", "--task 和 --spec 写一个，也只能写一个")
	}
	d, err := func() (orchDispatch, error) {
		a.orch.mu.Lock()
		defer a.orch.mu.Unlock()
		defer a.refreshOrchestration()
		v, err := a.orchestrated()
		if err != nil {
			return orchDispatch{}, err
		}
		c, err := q.caller(v)
		if err != nil {
			return orchDispatch{}, err
		}
		in := workerInput{Task: q.str("task"), Agent: agent, Model: model, Effort: effort, Permission: q.str("permission"), Name: q.str("name"), Base: q.str("base-branch"),
			RetryOf: q.str("retry-of"), KeepOpen: q.on("keep-open")}
		old, again := v.dispatch(in.RetryOf)
		again = again && in.RetryOf != "" && old.Job.Task == in.Task && q.str("worktree") == ""
		if s := v.byTask[in.Task]; s != nil && q.str("workspace") == "" {
			if in.Workspace = s.Workspace; again {
				in.Workspace = old.Job.Workspace
			}
		}
		if in.Workspace == "" {
			in.Workspace = c.Workspace
		}
		if q.str("workspace") != "" || in.Workspace == "" {
			w, err := q.workspace()
			if err != nil {
				return orchDispatch{}, err
			}
			in.Workspace = w.ID
		}
		// A worker names itself by --from: its folder is its own.
		if c.Session != "" {
			q.Caller.Session = c.Session
		}
		if again {
			a.again(v.byTask[in.Task], old, &in)
		}
		if !again || in.Worktree != worktreeNew && (in.Name != "" || in.Base != "") {
			fresh, tree, err := q.tree(in.Workspace)
			if err != nil {
				return orchDispatch{}, err
			}
			if in.tree = tree; fresh {
				in.Worktree = worktreeNew
			}
		}
		if d, ok := v.dispatch(requestID("disp_", q.Request)); ok {
			return d, nil
		}
		// Checked before a task is made for it.
		if d, ok := v.dispatch(c.Dispatch); ok && d.Job.Depth+1 > a.orchLimits().Depth {
			return orchDispatch{}, refuse("nested_worker_depth_exceeded", "在这里自己做完这部分，或汇报给上级", "执行者嵌套最多 %d 层", a.orchLimits().Depth)
		}
		if agent == indexAgent && model != "" {
			w, err := a.Workspaces.Find(in.Workspace)
			if err == nil {
				_, err = a.indexPick(w, model, effort)
			}
			if err != nil {
				return orchDispatch{}, err
			}
		}
		if in.Task == "" {
			c.Workspace = in.Workspace
			if q.str("run") == "" {
				if _, err := v.runOf(c, ""); err != nil {
					objective := q.str("title")
					if objective == "" {
						objective = truncateTitle(q.str("spec"))
					}
					if _, err := a.createRun(v, c, q.Request, objective); err != nil {
						return orchDispatch{}, err
					}
					if v, err = a.orchestrated(); err != nil {
						return orchDispatch{}, err
					}
				}
			}
			t, err := q.newTask(v, c)
			if err != nil {
				return orchDispatch{}, err
			}
			in.Task = t.ID
			if v, err = a.orchestrated(); err != nil {
				return orchDispatch{}, err
			}
		}
		return a.startWorker(v, c, q.Request, in)
	}()
	if err != nil {
		return nil, err
	}
	// Say how the start went when that is soon known.
	var info dispatchInfo
	q.Flags["timeout-ms"] = "20000"
	_, err = q.poll(ctx, func() (bool, error) {
		v, err := a.orchestrated()
		if err != nil {
			return false, err
		}
		now, _ := v.dispatch(d.ID)
		info = a.dispatchInfo(v, now, a.terminalInfos())
		return info.State != "starting" && (info.State != "queued" || info.Reason != ""), nil
	})
	if err != nil {
		return nil, err
	}
	if info.State == "lost" {
		return nil, refuse("worker_start_failed", "任务 "+info.Task+" 回到就绪，处理好原因后用 --task "+info.Task+" --retry-of "+info.ID+" 再派", "%s", info.Report)
	}
	return map[string]any{"dispatch": info, "task": info.Task, "run": info.Run, "next": "派完就可以结束这一轮，它汇报或提问时会叫醒你。"}, nil
}

func sendMail(q *controlCall, v *orchView, c orchCaller) (any, error) {
	a := q.a
	files, err := q.list("files-modified")
	if err != nil {
		return nil, err
	}
	m := Mail{ID: requestID("msg_", q.Request), From: c.Address, Type: cmp.Or(q.str("type"), mailStatus), Priority: q.str("priority"), Subject: q.str("subject"), Body: q.Flags["body"],
		Task: q.str("task-id"), Dispatch: q.str("dispatch-id"), Outcome: q.str("outcome"), Files: files, Report: q.str("report-path")}
	if !slices.Contains(mailTypes, m.Type) || m.Type == mailQuestion {
		return nil, refuse("invalid_argument", "提问用 ask，设决策门用 gate-create", "--type 只能是 status、worker_done、escalation 或 handoff")
	}
	if !slices.Contains([]string{"", "normal", "high", "urgent"}, m.Priority) {
		return nil, refuse("invalid_argument", "", "--priority 只能是 normal、high 或 urgent")
	}
	if err := checkText("主题", m.Subject); err != nil {
		return nil, err
	}
	if len(m.Body) > maxOrchText {
		return nil, refuse("invalid_argument", "把长内容写进文件，用 --report-path 写明路径", "正文太长")
	}
	if m.Type == mailDone {
		// The dispatch is the one the sender works on; naming another is
		// somebody else's report.
		id := cmp.Or(strings.TrimPrefix(q.str("from"), "dispatch:"), c.Dispatch)
		if strings.HasPrefix(id, "session:") || strings.HasPrefix(id, "dir:") {
			id = c.Dispatch
		}
		if id == "" {
			id = m.Dispatch
			if d, ok := v.dispatch(id); ok && c.Session != "" && d.Job.Session != c.Session {
				return nil, refuse("not_your_dispatch", "", "派发 %s 不是你的", id)
			}
		}
		if d, ok := v.of(c.Session); id == "" && ok {
			id = d.ID // settled before: the same report again
		}
		if id == "" {
			return nil, refuse("invalid_argument", "加上 --from dispatch:<派发 ID>", "worker_done 要写明是哪次派发")
		}
		if m.Dispatch != "" && m.Dispatch != id {
			return nil, refuse("not_your_dispatch", "", "派发 %s 不是你的", m.Dispatch)
		}
		if m.Outcome != "succeeded" && m.Outcome != "failed" {
			return nil, refuse("invalid_argument", "做完了用 succeeded，结果不好也算；做不下去才用 failed", "worker_done 要写 --outcome succeeded 或 failed")
		}
		done, err := a.finishWorker(v, id, m)
		if err != nil {
			return nil, err
		}
		return map[string]any{"message": done, "settled": true, "next": "任务已结束，停下来即可。"}, nil
	}
	to := q.str("to")
	if bot, ok := strings.CutPrefix(to, "bot:"); ok {
		contact, err := a.findBot(bot)
		if err != nil {
			return nil, err
		}
		id, err := a.SendToBot(context.Background(), contact.Home, contact.ID, strings.TrimSpace(m.Subject+"\n\n"+m.Body))
		return map[string]any{"sent": []string{to}, "id": id}, err
	}
	targets, run, err := a.recipients(v, c, to, q.str("run"))
	if err != nil {
		return nil, err
	}
	sent := []Mail{}
	for i, t := range targets {
		one := m
		one.To, one.Run = t, run
		if i > 0 {
			one.ID = fmt.Sprintf("%s_%d", m.ID, i)
		}
		got, err := a.mailbox().Send(one)
		if err != nil {
			return nil, err
		}
		sent = append(sent, got)
	}
	return map[string]any{"messages": sent}, nil
}

// reachable refuses mail to a worker that was cut off: nothing wakes it.
func (v *orchView) reachable(d orchDispatch) error {
	if _, over := v.over(d); !over {
		return nil
	}
	if r, ok := v.run(d.Job.Run); ok && r.t.State != sched.Queued {
		return refuse("run_closed", "", "运行 %s 已经结束，它的执行者收不到消息", r.ID)
	}
	return refuse("dispatch_settled", "要接着做就再派：worker-start --task "+d.Job.Task+" --retry-of "+d.ID+"，再把消息发给新的派发",
		"派发 %s 已经停掉或中断，收不到消息", d.ID)
}

// recipients resolves --to. Without one, a worker writes to whoever gave it
// the work.
func (a *App) recipients(v *orchView, c orchCaller, to, named string) ([]string, string, error) {
	if to == "" {
		d, ok := v.dispatch(cmp.Or(c.Dispatch, c.Address))
		if !ok {
			return nil, "", refuse("invalid_argument", "", "用 --to 写明发给谁")
		}
		return []string{d.Job.By}, d.Job.Run, nil
	}
	if group, ok := strings.CutPrefix(to, "@"); ok {
		r, err := v.runOf(c, named)
		if err != nil {
			return nil, "", err
		}
		infos := a.terminalInfos()
		var out []string
		for _, d := range v.dispatches {
			if d.Job.Run != r.ID || d.t.State != sched.Running || d.ID == c.Dispatch {
				continue
			}
			switch group {
			case "all":
			case "idle":
				if a.sessionState(infos, d.Job.Workspace, d.Job.Session).State != "idle" {
					continue
				}
			default:
				if d.Job.Agent != group {
					continue
				}
			}
			out = append(out, "dispatch:"+d.ID)
		}
		if len(out) == 0 {
			return nil, "", refuse("no_recipients", "", "没有符合「%s」的执行者在跑", to)
		}
		return out, r.ID, nil
	}
	kind, id, _ := strings.Cut(to, ":")
	switch kind {
	case "dispatch":
		if d, ok := v.dispatch(id); ok {
			if err := v.reachable(d); err != nil {
				return nil, "", err
			}
			return []string{to}, d.Job.Run, nil
		}
	case "run":
		if r, ok := v.run(id); ok {
			return []string{to}, r.ID, nil
		}
	case "session":
		if _, _, ok := a.findSession(id); ok {
			run := named
			if r, err := v.runOf(c, named); err == nil {
				run = r.ID
			}
			return []string{to}, run, nil
		}
	default:
		if _, ok := v.dispatch(to); ok {
			return a.recipients(v, c, "dispatch:"+to, named)
		}
		if slices.Contains(slices.Collect(maps.Values(v.leader)), to) {
			return []string{to}, named, nil
		}
	}
	return nil, "", refuse("recipient_not_found", "写 dispatch:<派发 ID>、run:<运行 ID>、session:<会话 ID>、bot:<名称> 或 @all", "没有收件人「%s」", to)
}

func checkMail(ctx context.Context, q *controlCall) (any, error) {
	a := q.a
	types, err := q.list("types")
	if err != nil {
		return nil, err
	}
	for _, t := range types {
		if !slices.Contains(mailTypes, t) {
			return nil, refuse("invalid_argument", "可选："+strings.Join(mailTypes, "、"), "没有消息类型「%s」", t)
		}
	}
	v, err := a.orchestrated()
	if err != nil {
		return nil, err
	}
	c, err := q.caller(v)
	if err != nil {
		return nil, err
	}
	batch := "check/" + q.Request
	var got []Mail
	look := func() (bool, error) {
		v, err := a.orchestrated()
		if err != nil {
			return false, err
		}
		got = []Mail{}
		for _, m := range a.mailbox().List(v.addresses(c)...) {
			// The same request again gets what it took the first time.
			if (m.ReadAt.IsZero() || m.Batch == batch || q.on("all")) && (len(types) == 0 || slices.Contains(types, m.Type)) {
				got = append(got, m)
			}
		}
		return len(got) > 0, nil
	}
	if q.on("wait") {
		mine := v.addresses(c)
		a.listening(mine, 1)
		defer a.listening(mine, -1)
		if _, err := q.poll(ctx, look); err != nil {
			return nil, err
		}
	} else if _, err := look(); err != nil {
		return nil, err
	}
	if !q.on("peek") && ctx.Err() == nil {
		var ids []string
		for _, m := range got {
			if m.ReadAt.IsZero() {
				ids = append(ids, m.ID)
			}
		}
		if err := a.mailbox().Ack(batch, ids...); err != nil {
			return nil, err
		}
	}
	out := map[string]any{"as": c.Address, "messages": got, "text": mailText(got)}
	if q.on("wait") && len(got) == 0 {
		out["timedOut"] = true
	}
	return out, nil
}

// listening notes addresses a check --wait reads, so nobody is woken for
// what it will take.
func (a *App) listening(addresses []string, n int) {
	a.orch.watch.Lock()
	defer a.orch.watch.Unlock()
	if a.orch.waiters == nil {
		a.orch.waiters = map[string]int{}
	}
	for _, to := range addresses {
		a.orch.waiters[to] += n
	}
}

func mailText(list []Mail) string {
	if len(list) == 0 {
		return "没有新消息。"
	}
	var b strings.Builder
	for _, m := range list {
		fmt.Fprintf(&b, "── %s  %s  来自 %s\n", m.ID, m.Type, m.From)
		if m.Task != "" {
			fmt.Fprintf(&b, "任务 %s  派发 %s  %s\n", m.Task, m.Dispatch, m.Outcome)
		}
		b.WriteString(m.Subject + "\n")
		if m.Body != "" {
			b.WriteString("\n" + m.Body + "\n")
		}
		if len(m.Options) > 0 {
			b.WriteString("可选：" + strings.Join(m.Options, "、") + "\n")
		}
		if len(m.Files) > 0 {
			b.WriteString("改动的文件：" + strings.Join(m.Files, "、") + "\n")
		}
		if m.Report != "" {
			b.WriteString("报告：" + m.Report + "\n")
		}
		if m.Type == mailQuestion && m.ReplyTo == "" {
			b.WriteString("答复：orchestration reply --id " + m.ID + " --body \"…\"\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// askQuestion sends a question up, or waits on for one already sent.
func askQuestion(ctx context.Context, q *controlCall) (any, error) {
	a := q.a
	id := q.str("resume")
	if id == "" {
		out, err := func() (Mail, error) {
			a.orch.mu.Lock()
			defer a.orch.mu.Unlock()
			v, err := a.orchestrated()
			if err != nil {
				return Mail{}, err
			}
			c, err := q.caller(v)
			if err != nil {
				return Mail{}, err
			}
			options, err := q.list("options")
			if err != nil {
				return Mail{}, err
			}
			if err := checkText("问题", q.str("question")); err != nil {
				return Mail{}, err
			}
			d, ok := v.dispatch(cmp.Or(c.Dispatch, c.Address))
			if !ok {
				return Mail{}, refuse("not_a_worker", "直接问用户，或用 gate-create 设决策门", "只有执行者能向主控提问")
			}
			return a.mailbox().Send(Mail{ID: requestID("msg_", q.Request), Run: d.Job.Run, From: "dispatch:" + d.ID, To: d.Job.By, Type: mailQuestion, Task: d.Job.Task, Dispatch: d.ID,
				Subject: oneLineClip(q.str("question"), 120), Body: q.str("question"), Options: options})
		}()
		if err != nil {
			return nil, err
		}
		id = out.ID
	} else if _, ok := a.mailbox().Get(id); !ok {
		return nil, refuse("message_not_found", "", "没有问过 %s", id)
	}
	if !q.on("wait") && q.str("resume") == "" {
		return map[string]any{"question": id, "next": "现在结束这一轮，有答复会叫醒你。"}, nil
	}
	asked, _ := a.mailbox().Get(id)
	a.listening([]string{asked.From}, 1)
	defer a.listening([]string{asked.From}, -1)
	var answer Mail
	ok, err := q.poll(ctx, func() (bool, error) {
		for _, m := range a.mailbox().List(asked.From) {
			if m.ReplyTo == id {
				answer = m
				return true, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	if !ok {
		return map[string]any{"question": id, "timedOut": true, "next": "接着等：ask --resume " + id}, nil
	}
	return map[string]any{"question": id, "answer": answer.Body}, a.mailbox().Ack("ask/"+q.Request, answer.ID)
}

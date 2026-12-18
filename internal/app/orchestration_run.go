package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// indexAgent runs a task on Alcove's own runtime; every other agent is a
// program of the catalog in a terminal session.
const indexAgent = alrt.KindIndex

// worktreeNew asks for a worktree of the worker's own.
const worktreeNew = "new"

const (
	orchTick = time.Second
	// workerGrace is how long a finished worker's terminal stays open.
	workerGrace = 2 * time.Minute
	// workerSettles is how long a worker must be idle, waiting or gone
	// before its coordinator hears of it: hooks and reports cross.
	workerSettles = 6 * time.Second
	workerRenew   = 20 * time.Second
)

// TerminalStart is a terminal session to open without showing it.
type TerminalStart struct {
	Workspace, Session, Program, Title string
	Worktree                           *worktree.Info
	Options                            termsess.Options
}

// TerminalDriver is a TerminalHost that also opens, reads and closes
// sessions for the CLI and for workers.
type TerminalDriver interface {
	// StartTerminal returns once the program runs.
	StartTerminal(ctx context.Context, start TerminalStart) error
	// TerminalText is the session's screen as text, with what scrolled off.
	TerminalText(wsID, sessionID string) (string, bool)
	CloseTerminal(ctx context.Context, wsID, sessionID string) error
}

func (a *App) terminalDriver() (TerminalDriver, error) {
	if d, ok := a.Terminals.(TerminalDriver); ok {
		return d, nil
	}
	return nil, refuse("terminal_unavailable", "", "这里开不了终端会话")
}

// workerWatch is what this process knows of a running dispatch.
type workerWatch struct {
	launching bool
	saw       bool      // it worked at least once
	state     string    // as last seen
	since     time.Time // when it became state
	told      bool      // its coordinator knows of this state
	renewed   time.Time
}

// sessionLive is how a conversation or terminal is now.
type sessionLive struct {
	State string // running, waiting, idle, launching, exited
	Why   string
	Ready bool // takes a message now
}

func (a *App) terminalInfos() map[string]mesh.TerminalSessionInfo {
	out := map[string]mesh.TerminalSessionInfo{}
	if a.Terminals != nil {
		for _, info := range a.Terminals.RemoteTerminalInfos() {
			out[info.SessionID] = info
		}
	}
	return out
}

func (a *App) sessionState(infos map[string]mesh.TerminalSessionInfo, ws, sid string) sessionLive {
	if meta, ok := a.Tasks.Get(ws, sid); ok && meta.IsTerminal() || strings.HasPrefix(sid, "term-") {
		info, ok := infos[sid]
		switch {
		case !ok:
			return sessionLive{State: "exited"}
		case info.NeedsTerminal:
			return sessionLive{State: "waiting", Why: info.Why}
		}
		return sessionLive{State: info.Status, Why: info.Why, Ready: info.Ready && info.Status == "idle"}
	}
	for _, info := range a.RunningRuntimes() {
		if a.RuntimeWorkspace(info.ID) != ws {
			continue
		}
		if p := a.Runtimes.ByID(info.ID); p != nil && slices.Contains(p.Running(), sid) {
			if a.sessionAsks(sid) {
				return sessionLive{State: "waiting", Why: "等待批准或回答"}
			}
			return sessionLive{State: "running"}
		}
	}
	return sessionLive{State: "idle", Ready: true}
}

// lastWords is the last answer in a session's conversation.
func (a *App) lastWords(ws, sid string) string {
	text, _ := lastAnswer(a.sessionEntries(ws, sid))
	return text
}

// sessionEntries is a session's entries: live where this process has them,
// else as saved.
func (a *App) sessionEntries(ws, sid string) *events.Session {
	out := events.NewSession(sid)
	if meta, ok := a.Tasks.Get(ws, sid); ok && meta.IsTerminal() {
		if a.Terminals != nil {
			if snap, ok := a.Terminals.RemoteTerminalSnapshot(ws, sid); ok {
				out.Restore(snap)
				return out
			}
		}
		if snap, ok := a.LoadTerminalConversation(sid); ok {
			out.Restore(snap)
		}
		return out
	}
	a.sessions.mu.Lock()
	if s := a.sessions.get(ws, sid); s != nil && len(s.view.Entries) > 0 {
		out.Restore(s.view.Snapshot())
		a.sessions.mu.Unlock()
		return out
	}
	a.sessions.mu.Unlock()
	var snap events.Snapshot
	if a.Tasks.LoadTranscript(ws, sid, &snap) == nil {
		out.Restore(snap)
	}
	return out
}

func (a *App) startOrchestration(ctx context.Context) {
	a.queues.running.Go(func() {
		tick := time.NewTicker(orchTick)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				a.scheduleError(a.stepOrchestration(ctx))
			}
		}
	})
}

// stepOrchestration brings workers in line with the journal once: starts
// what may start, notices what ended, wakes who has mail and closes what is
// done.
func (a *App) stepOrchestration(ctx context.Context) error {
	a.ageProgress()
	v, err := a.orchestrated()
	if err != nil {
		return err
	}
	if len(v.runs) == 0 {
		// Conversations write to each other without a run too.
		if len(unread(a.mailbox().List())) > 0 {
			a.wakeReaders(ctx, v, a.terminalInfos())
		}
		return nil
	}
	infos := a.terminalInfos()
	errs := []error{a.dispatchWorkers(ctx, v)}
	for _, t := range v.db.RunningTasks(workerKind) {
		errs = append(errs, a.watchWorker(v, dispatchOf(t), infos))
	}
	for _, s := range v.tasks {
		// A report that came while a gate was open completes the task once
		// the gate is answered; one a crash cut short completes it now.
		if last, ok := s.last(); ok && s.t.State == sched.Queued && last.t.State == sched.Succeeded && len(s.openGates()) == 0 &&
			s.noted < last.t.Sequence {
			var why *cmdError
			if err := a.completeTask(v.db, s.ID, "dispatch:"+last.ID, last.end.Text); !errors.As(err, &why) {
				errs = append(errs, err)
			}
		}
	}
	a.releaseWorkers(ctx, v, infos)
	a.wakeReaders(ctx, v, infos)
	a.refreshOrchestration()
	return errors.Join(errs...)
}

func (a *App) dispatchWorkers(ctx context.Context, v *orchView) error {
	if !slices.ContainsFunc(v.dispatches, func(d orchDispatch) bool { return d.t.State == sched.Queued }) {
		return nil
	}
	// A gate made meanwhile holds its task: gates and starts take turns.
	a.orch.mu.Lock()
	defer a.orch.mu.Unlock()
	v, err := a.orchestrated()
	if err != nil {
		return err
	}
	limit := a.orchLimits().Workers
	for _, e := range v.db.Queue() {
		if e.Kind != workerKind || e.State != sched.Queued || e.Reason != "" || workersBusy(v.db, e.Parent) >= limit {
			continue
		}
		// The task's own edges hold it too: one added after a restart put
		// the dispatch back is on the task only.
		if s := v.byTask[read[workerJob](e.Task).Task]; s != nil && (len(s.openGates()) > 0 || len(v.blockedBy(s)) > 0) {
			continue
		}
		t, err := v.db.Claim(queuedMsgID(), e.ID, a.Identity.ID)
		if errors.Is(err, sched.ErrNotReady) || errors.Is(err, sched.ErrState) {
			continue
		}
		if err != nil {
			return err
		}
		a.setWatch(t.ID, &workerWatch{launching: true, since: a.now(), renewed: a.now()})
		a.queues.running.Go(func() { a.launchWorker(ctx, v.db, dispatchOf(t)) })
	}
	return nil
}

// workersBusy counts workers that really work: not those parked, nor those
// whose helpers work in their place, or a full house of parents would keep
// every helper out for good. parent is the one a helper is to start for.
func workersBusy(db *sched.Scheduler, parent string) int {
	running := db.RunningTasks(workerKind)
	waits := map[string]bool{parent: true}
	for _, t := range running {
		waits[t.Parent] = true
	}
	n := 0
	for _, t := range running {
		if t.Parked.IsZero() && !waits[t.ID] {
			n++
		}
	}
	return n
}

func (a *App) setWatch(id string, w *workerWatch) {
	a.orch.watch.Lock()
	defer a.orch.watch.Unlock()
	if a.orch.workers == nil {
		a.orch.workers = map[string]*workerWatch{}
	}
	if w == nil {
		delete(a.orch.workers, id)
	} else {
		a.orch.workers[id] = w
	}
}

// keepWatch puts back what watchWorker made of the copy w it took. Meanwhile
// the worker may have come up, which only that start knows (launching is
// its to end), or ended, unless the watch is new.
func (a *App) keepWatch(id string, w *workerWatch, isNew bool) {
	a.orch.watch.Lock()
	defer a.orch.watch.Unlock()
	now := a.orch.workers[id]
	switch {
	case now == nil && !isNew:
	case now != nil && now.launching != w.launching:
		now.renewed = w.renewed
	case now == nil && a.orch.workers == nil:
		a.orch.workers = map[string]*workerWatch{id: w}
	default:
		a.orch.workers[id] = w
	}
}

func (a *App) getWatch(id string) *workerWatch {
	a.orch.watch.Lock()
	defer a.orch.watch.Unlock()
	if w := a.orch.workers[id]; w != nil {
		cp := *w
		return &cp
	}
	return nil
}

func (a *App) launchWorker(ctx context.Context, db *sched.Scheduler, d orchDispatch) {
	lease := d.t.Active().Lease
	err := a.bootWorker(ctx, db, d, lease)
	if ctx.Err() != nil {
		return // Alcove quits: the next start finds what was begun
	}
	if err != nil {
		a.loseWorker(db, d.ID, "没启动起来："+err.Error())
		a.haltSession(d.Job)
		return
	}
	// Only agents with hooks, and Index, say when they work; what the rest
	// do shows in their reports alone.
	a.setWatch(d.ID, &workerWatch{since: a.now(), renewed: a.now(), saw: d.Job.Agent == indexAgent || termsess.Rich(d.Job.Agent)})
	if a.holdLease(db, d.ID, lease) != nil {
		// Stopped while it started.
		a.setWatch(d.ID, nil)
		a.haltSession(d.Job)
	}
}

func (a *App) bootWorker(ctx context.Context, db *sched.Scheduler, d orchDispatch, lease string) error {
	job := d.Job
	w, err := a.Workspaces.Find(job.Workspace)
	if err != nil {
		return err
	}
	v, err := a.orchestrated()
	if err != nil {
		return err
	}
	s := v.byTask[job.Task]
	if s == nil {
		return errors.New("任务不在了")
	}
	if _, err := db.MarkSent("sent/"+d.ID+"/"+lease, d.ID, lease); err != nil {
		return err
	}
	tree := job.Tree
	if job.New {
		if tree, err = a.newWorktree(w, job.Session, job.Name, job.Base); err != nil {
			return fmt.Errorf("建独立工作树失败：%w", err)
		}
	}
	if err = a.holdLease(db, d.ID, lease); err == nil {
		err = a.startSession(ctx, w, TerminalStart{Workspace: w.ID, Session: job.Session, Program: job.Agent, Title: job.Title,
			Worktree: tree, Options: termsess.Options{Model: job.Model, Effort: job.Effort}}, job.Permission, a.workerPrompt(d, s))
	}
	if err != nil && job.New {
		return a.unstarted(ctx, w, job.Session, tree, err)
	}
	return err
}

// unstarted takes back the worktree made for a session that did not come to
// be: no conversation shows it, and its branch would be in the way of the
// next try. One that has anything in it stays, and err says where.
func (a *App) unstarted(ctx context.Context, w *workspace.Workspace, session string, tree *worktree.Info, err error) error {
	var up *cameUp
	if _, saved := a.Tasks.Get(w.ID, session); saved || errors.As(err, &up) || ctx.Err() != nil {
		return err // it is the session's, or may be any moment
	}
	root, gitErr := worktree.Available(w.Dir)
	if gitErr == nil {
		a.wtMu.Lock()
		gitErr = worktree.Remove(tree, root, false)
		a.wtMu.Unlock()
	}
	if gitErr != nil {
		return fmt.Errorf("%w\n建好的工作树还留在 %s（分支 %s）：%v", err, tree.Path, tree.Branch, gitErr)
	}
	return err
}

// cameUp is what went wrong with a session that did start.
type cameUp struct{ error }

func (e *cameUp) Unwrap() error { return e.error }

// startSession opens a new conversation on an agent with its first message:
// on Index's runtime, or in a terminal.
func (a *App) startSession(ctx context.Context, w *workspace.Workspace, start TerminalStart, perm, first string) error {
	if start.Program != indexAgent {
		d, err := a.terminalDriver()
		if err != nil {
			return err
		}
		if err := d.StartTerminal(ctx, start); err != nil || first == "" {
			return err
		}
		if err := a.typeFirst(ctx, start, first); err != nil {
			return &cameUp{err}
		}
		return nil
	}
	tier, why := a.taskPermission(perm)
	if why != "" {
		return errors.New(why)
	}
	now := time.Now().UTC()
	pick, err := a.indexPick(w, start.Options.Model, start.Options.Effort)
	if err != nil {
		return err
	}
	meta := tasks.Task{ID: start.Session, Title: start.Title, Runtime: indexAgent, Model: pick, Worktree: start.Worktree, Permission: a.projectTier(w.ID, tier), CreatedAt: now, UpdatedAt: now}
	if err := a.Tasks.Put(w.ID, meta); err != nil {
		return err
	}
	a.tasksListed(w.ID)
	p, err := a.OpenTaskRuntime(ctx, w.ID, &meta)
	if err != nil {
		return err
	}
	a.trackSession(w.ID, meta.ID, p)
	_, err = a.promptTask(ctx, p, w.ID, meta.ID, first)
	return err
}

// firstWait is how long a program may take to accept its first message: it
// may ask its user to sign in or to trust the folder first.
const firstWait = 3 * time.Minute

// typeFirst sends a new terminal session its first message once it takes
// input.
func (a *App) typeFirst(ctx context.Context, start TerminalStart, text string) error {
	if start.Program == termsess.Shell {
		c, ok := a.Terminals.(TerminalController)
		if !ok {
			return errors.New("这里不能往终端里输入")
		}
		return c.RemoteTerminalInput(start.Workspace, start.Session, []byte(text+"\r"))
	}
	for end := time.Now().Add(firstWait); ; {
		info := a.terminalInfos()[start.Session]
		switch {
		case info.Ready:
			return a.Terminals.RemoteTerminalSend(ctx, start.Workspace, start.Session, text)
		case info.Status == "exited" || info.SessionID == "":
			return errors.New(agentTitle(start.Program) + " 一启动就退出了")
		case time.Now().After(end):
			why := "可能要先登录，或确认信任这个文件夹"
			if info.Why != "" {
				why = info.Why
			}
			return fmt.Errorf("%s 一直没准备好：%s", agentTitle(start.Program), why)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(controlPoll):
		}
	}
}

// trackSession keeps a conversation's entries here, for task read and the
// coordinator's reports, also without a window.
func (a *App) trackSession(ws, sid string, p *alrt.Process) {
	a.sessions.mu.Lock()
	defer a.sessions.mu.Unlock()
	if s := a.sessions.get(ws, sid); s == nil || s.runtime != p.ID && s.plugin == "" {
		a.sessions.byID[ws+"\x00"+sid] = &pluginSession{ws: ws, id: sid, runtime: p.ID, view: events.NewSession(sid)}
	}
}

// tasksListed has the window show conversations started outside it.
func (a *App) tasksListed(ws string, gone ...string) {
	if l, ok := a.Terminals.(interface {
		TasksListed(wsID string, gone ...string)
	}); ok {
		l.TasksListed(ws, gone...)
	}
	a.broadcastStateChanged("task.created")
}

var notBranch = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

// newWorktree makes a worktree of its own for session: branch alcove/<name>
// from base (the current commit without one).
func (a *App) newWorktree(w *workspace.Workspace, session, name, base string) (*worktree.Info, error) {
	if w.OwnerName() != workspace.Personal {
		return nil, noWorktree(w)
	}
	if strings.HasPrefix(base, "-") {
		return nil, errors.New("起点分支不对：" + base)
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return nil, err
	}
	rel, err := worktree.Rel(root, w.Dir)
	if err != nil {
		return nil, err
	}
	branch := strings.Trim(notBranch.ReplaceAllString(name, "-"), "-.")
	if branch == "" {
		branch = session
	}
	if base == "" {
		base = "HEAD"
	}
	parent, err := a.prepareWorktreeParent(w, root)
	if err != nil {
		return nil, err
	}
	a.wtMu.Lock()
	defer a.wtMu.Unlock()
	info, err := worktree.CreateAt(root, parent, session, "alcove/"+branch, base)
	if err != nil {
		return nil, err
	}
	info.Placed = a.placed(parent)
	info.Rel = rel
	return info, nil
}

// watchWorker looks after one running dispatch.
func (a *App) watchWorker(v *orchView, d orchDispatch, infos map[string]mesh.TerminalSessionInfo) error {
	lease, now := d.t.Active().Lease, a.now()
	w := a.getWatch(d.ID)
	isNew := w == nil
	if isNew {
		// Started by an earlier run of Alcove.
		if !d.t.Runs[len(d.t.Runs)-1].Sent {
			_, err := v.db.Interrupt(queuedMsgID(), d.ID, lease, sched.Interrupted, "Alcove 重启，重新派发")
			return err
		}
		w = &workerWatch{saw: true, since: now}
	}
	// Renewed as long as this process looks after it; out of time is the
	// one thing that ends it here.
	if d.t.Parked.IsZero() && now.Sub(w.renewed) >= workerRenew || v.db.CheckLease(d.ID, lease) != nil {
		if err := a.holdLease(v.db, d.ID, lease); err != nil {
			if errors.Is(err, sched.ErrLease) {
				a.haltSession(d.Job)
				a.loseWorker(v.db, d.ID, "超过了单次运行时长上限")
				return nil
			}
			return err
		}
		if _, err := v.db.Heartbeat(queuedMsgID(), d.ID, lease, 0); err != nil && !errors.Is(err, sched.ErrLease) {
			return err
		}
		w.renewed = now
	}
	if w.launching {
		a.keepWatch(d.ID, w, isNew)
		return nil
	}
	live := a.sessionState(infos, d.Job.Workspace, d.Job.Session)
	if live.State != w.state {
		w.state, w.since, w.told = live.State, now, false
	}
	settled := now.Sub(w.since) >= workerSettles
	var err error
	switch live.State {
	case "running", "launching":
		w.saw = w.saw || live.State == "running"
		if !d.t.Parked.IsZero() && settled {
			_, err = v.db.Park(queuedMsgID(), d.ID, lease, false)
		}
	case "exited":
		if settled {
			a.loseWorker(v.db, d.ID, "它的程序退出了，没有汇报")
			return nil
		}
	case "waiting", "idle":
		if !w.saw && live.State == "idle" || !settled {
			break
		}
		if d.t.Parked.IsZero() {
			_, err = v.db.Park(queuedMsgID(), d.ID, lease, true)
		}
		if !w.told && err == nil {
			w.told = true
			err = a.reportPause(v, d, live, now)
		}
	}
	if errors.Is(err, sched.ErrState) || errors.Is(err, sched.ErrLease) {
		err = nil // settled meanwhile
	}
	a.keepWatch(d.ID, w, isNew)
	return err
}

// reportPause tells the coordinator of a worker that stopped without a
// report, unless what it waits for is already known to them.
func (a *App) reportPause(v *orchView, d orchDispatch, live sessionLive, now time.Time) error {
	if live.State == "idle" {
		for _, m := range a.mailbox().List("dispatch:"+d.ID, d.Job.By) {
			switch {
			case m.To == "dispatch:"+d.ID && m.ReadAt.IsZero():
				return nil // it is about to be woken
			case m.From == "dispatch:"+d.ID && m.Type == mailQuestion && !a.answered(m.ID):
				return nil // it asked, and waits for the answer
			}
		}
	}
	m := Mail{ID: requestID("msg_", fmt.Sprintf("pause/%s/%d", d.ID, now.UnixNano())), Run: d.Job.Run, From: "dispatch:" + d.ID, To: d.Job.By,
		Type: mailEscalation, Task: d.Job.Task, Dispatch: d.ID, Subject: "执行者停下了，还没汇报结果：" + d.Job.Title}
	if live.State == "waiting" {
		m.Subject = "执行者在等用户处理：" + d.Job.Title
		m.Body = live.Why + "\n只有用户能在 Alcove 里处理。"
		if ask, ok := a.workerAsks(d); ok {
			deny := "worker-deny --dispatch " + d.ID + " --request " + ask.RequestID + " --reason \"<为什么不行、该怎么做>\""
			m.Body = askWords(ask) + "\n用户能在 Alcove 里处理。超出任务范围的，你可以带理由拒绝，执行者会收到理由：\n" + deny
			if a.orchLimits().Approve {
				m.Body = askWords(ask) + "\n用户能在 Alcove 里处理，你也可以在确认它安全、在任务范围内后允许这一次：\nworker-approve --dispatch " + d.ID +
					" --request " + ask.RequestID + " --reason \"<为什么可以>\"\n超出任务范围的，带理由拒绝：\n" + deny + "\n拿不准就等用户。"
			}
		}
	} else {
		m.Body = "它的最后一句话：\n" + clipText(a.lastWords(d.Job.Workspace, d.Job.Session), 2000) +
			"\n\n用 send --to dispatch:" + d.ID + " 让它接着做，或用 worker-stop 停掉。"
	}
	_, err := a.mailbox().Send(m)
	return err
}

func (a *App) answered(question string) bool {
	for _, m := range a.mailbox().List() {
		if m.ReplyTo == question {
			return true
		}
	}
	return false
}

// loseWorker ends a dispatch whose worker cannot report any more; its task
// goes back to ready.
func (a *App) loseWorker(db *sched.Scheduler, id, reason string) {
	a.orch.mu.Lock()
	defer a.orch.mu.Unlock()
	t, ok := db.Get(id)
	if !ok || t.State != sched.Running {
		return
	}
	d := dispatchOf(t)
	if text := a.lastWords(d.Job.Workspace, d.Job.Session); text != "" {
		reason += "\n它的最后一句话：\n" + clipText(text, 2000)
	}
	end, _ := json.Marshal(workerEnd{Outcome: "lost", Text: reason})
	if _, err := db.Interrupt("lost/"+id, id, t.Active().Lease, sched.Permanent, string(end)); err != nil {
		a.scheduleError(err)
		return
	}
	a.setWatch(id, nil)
	body := reason + "\n\n任务回到就绪列表，可以再派：" + retryCommand(d) + "，会沿用原来的工作树设置。"
	if v, err := a.orchestrated(); err == nil {
		if s := v.byTask[d.Job.Task]; s != nil && s.broken() {
			body = reason + fmt.Sprintf("\n\n这个任务已经连着 %d 次中途断掉，按失败处理。查明原因后用 task-update --status ready 再派。", maxTries)
		}
	}
	_, err := a.mailbox().Send(Mail{ID: "lost_" + id, Run: d.Job.Run, From: "dispatch:" + id, To: d.Job.By, Type: mailEscalation, Priority: "high",
		Task: d.Job.Task, Dispatch: id, Subject: "执行者中断了：" + d.Job.Title, Body: body})
	a.scheduleError(err)
}

// retryCommand is the command that sends another worker after d's.
func retryCommand(d orchDispatch) string {
	out := "worker-start --task " + d.Job.Task + " --retry-of " + d.ID + " --agent " + d.Job.Agent
	if d.Job.Model != "" {
		out += ` --model "` + d.Job.Model + `"`
	}
	if d.Job.Effort != "" {
		out += " --effort " + d.Job.Effort
	}
	return out
}

// finishWorker takes a worker's report. The same report again is the same
// answer.
func (a *App) finishWorker(v *orchView, id string, m Mail) (Mail, error) {
	d, ok := v.dispatch(id)
	if !ok {
		return m, refuse("dispatch_not_found", "", "没有派发 %s", id)
	}
	m.ID, m.Run, m.From, m.To, m.Task, m.Dispatch = "done_"+d.ID, d.Job.Run, "dispatch:"+d.ID, d.Job.By, d.Job.Task, d.ID
	if !d.active() {
		if old, ok := a.mailbox().Get(m.ID); ok {
			return old, nil
		}
		return m, refuse("dispatch_settled", "停下来，等新的派发", "这次派发已经结束（%s），不再接受汇报", a.dispatchState(v, d, nil))
	}
	if d.t.State != sched.Running {
		return m, refuse("dispatch_settled", "", "这次派发还没开始")
	}
	failure := sched.Success
	if m.Outcome == "failed" {
		failure = sched.Permanent
	}
	end, err := json.Marshal(workerEnd{Outcome: m.Outcome, Text: strings.TrimSpace(m.Subject + "\n\n" + m.Body), Reported: true})
	if err != nil {
		return m, err
	}
	lease := d.t.Active().Lease
	if err := a.holdLease(v.db, d.ID, lease); err != nil {
		return m, err
	}
	// The mail first: a crash in between leaves a report that can be sent
	// again, never a finished worker nobody heard of.
	m, err = a.mailbox().Send(m)
	if err != nil {
		return m, err
	}
	if _, err := v.db.Finish("done/"+d.ID, d.ID, lease, failure, string(end)); err != nil {
		return m, err
	}
	a.setWatch(d.ID, nil)
	if failure == sched.Success {
		var blocked *cmdError
		if err := a.completeTask(v.db, d.Job.Task, "dispatch:"+d.ID, strings.TrimSpace(m.Subject+"\n\n"+m.Body)); err != nil && !errors.As(err, &blocked) {
			return m, err
		}
	}
	return m, nil
}

// stopWorker fences the dispatch first, so nothing it still says counts,
// then stops it and the helpers it started.
func (a *App) stopWorker(v *orchView, d orchDispatch, reason string) error {
	for _, child := range v.dispatches {
		if child.t.Parent == d.ID && child.active() {
			if err := a.stopWorker(v, child, reason); err != nil {
				return err
			}
		}
	}
	started := d.t.State == sched.Running
	if d.active() {
		if _, err := v.db.Cancel("stop/"+d.ID, d.ID); err != nil && !errors.Is(err, sched.ErrState) {
			return err
		}
		a.setWatch(d.ID, nil)
	}
	if started {
		a.haltSession(d.Job)
	}
	return nil
}

// haltSession ends what the worker runs; its conversation stays.
func (a *App) haltSession(job workerJob) {
	go func() {
		if job.Agent == indexAgent {
			a.stopTurn(job.Workspace, job.Session)
			return
		}
		if d, err := a.terminalDriver(); err == nil {
			a.scheduleError(d.CloseTerminal(context.Background(), job.Workspace, job.Session))
		}
	}()
}

// keptOpen: someone asked for it, or the worker has a worktree of its own,
// where its user goes on.
func (v *orchView) keptOpen(d orchDispatch) bool {
	if keep, said := v.kept[d.ID]; said {
		return keep
	}
	return d.Job.KeepOpen || d.Job.New || v.keepAll
}

// releaseAt is when a finished worker's terminal closes by itself; zero
// when it does not.
func (a *App) releaseAt(v *orchView, d orchDispatch, live sessionLive) time.Time {
	if d.active() || d.Job.Agent == indexAgent || live.State != "idle" || v.keptOpen(d) {
		return time.Time{}
	}
	if latest, ok := v.of(d.Job.Session); !ok || latest.ID != d.ID {
		return time.Time{}
	}
	at := d.t.Updated
	if w := a.getWatch("idle/" + d.ID); w != nil && w.since.After(at) {
		at = w.since
	}
	return at.Add(workerGrace)
}

func (a *App) releaseWorkers(ctx context.Context, v *orchView, infos map[string]mesh.TerminalSessionInfo) {
	for _, d := range v.dispatches {
		if d.active() || d.Job.Agent == indexAgent {
			continue
		}
		if _, open := infos[d.Job.Session]; !open {
			continue
		}
		live, key := a.sessionState(infos, d.Job.Workspace, d.Job.Session), "idle/"+d.ID
		if live.State == "exited" {
			a.setWatch(key, nil)
			continue
		}
		// Working again (the user, or mail that came later): the time
		// starts afresh when it is next idle.
		if live.State != "idle" {
			a.setWatch(key, &workerWatch{since: a.now()})
			continue
		}
		if at := a.releaseAt(v, d, live); !at.IsZero() && !a.now().Before(at) && !slices.ContainsFunc(unread(a.mailbox().List("dispatch:"+d.ID, "session:"+d.Job.Session)), func(m Mail) bool { return v.due(m, d.Job.Session) }) {
			a.setWatch(key, nil)
			a.haltSession(d.Job)
		}
	}
}

func unread(list []Mail) []Mail {
	return slices.DeleteFunc(list, func(m Mail) bool { return !m.ReadAt.IsZero() })
}

// wakes reports whether the mail is worth interrupting someone's rest:
// progress a worker sends on its own is there when they look.
func (m Mail) wakes() bool {
	return m.Type != mailStatus || m.ReplyTo != "" || !strings.HasPrefix(m.From, "dispatch:") || m.Priority == "high" || m.Priority == "urgent"
}

// due reports whether the mail may set the session to work: not what came
// before its worker was stopped, lost or its run closed, and nothing at all
// that was for that worker as such.
func (v *orchView) due(m Mail, sid string) bool {
	to := m.To
	if run, ok := strings.CutPrefix(to, "run:"); ok {
		to = v.leader[run]
	}
	if d, ok := v.dispatch(to); ok {
		if _, over := v.over(d); over {
			return false
		}
	}
	if d, ok := v.of(sid); ok {
		if at, over := v.over(d); over && !m.At.After(at) {
			return false
		}
	}
	return true
}

// reader is the session that reads an address now.
func (v *orchView) reader(a *App, address string) (ws, sid string, ok bool) {
	kind, id, _ := strings.Cut(address, ":")
	switch kind {
	case "run":
		if next := v.leader[id]; next != "" && !strings.HasPrefix(next, "run:") {
			return v.reader(a, next)
		}
	case "dispatch":
		if d, found := v.dispatch(id); found {
			return d.Job.Workspace, d.Job.Session, d.t.State != sched.Queued
		}
	case "session":
		ws, _, ok := a.findSession(id)
		return ws, id, ok
	}
	return "", "", false
}

// findSession is the conversation or terminal with the id, in whichever
// workspace.
func (a *App) findSession(sid string) (string, tasks.Task, bool) {
	list, err := a.Workspaces.All()
	if err != nil || sid == "" {
		return "", tasks.Task{}, false
	}
	for _, w := range list {
		if t, ok := a.Tasks.Get(w.ID, sid); ok {
			return w.ID, t, true
		}
	}
	return "", tasks.Task{}, false
}

// wakeReaders tells agents at rest that mail waits for them. One that works
// is told when it stops; one whose terminal was closed is opened again.
func (a *App) wakeReaders(ctx context.Context, v *orchView, infos map[string]mesh.TerminalSessionInfo) {
	type reader struct {
		ws, sid, as string
		mail        []Mail
	}
	var order []string
	readers := map[string]*reader{}
	for _, m := range unread(a.mailbox().List()) {
		a.orch.watch.Lock()
		skip := a.orch.woke[m.ID] || a.orch.waiters[m.To] > 0
		a.orch.watch.Unlock()
		if skip || !m.wakes() {
			continue
		}
		ws, sid, ok := v.reader(a, m.To)
		if !ok || !v.due(m, sid) {
			continue
		}
		r := readers[sid]
		if r == nil {
			r = &reader{ws: ws, sid: sid, as: m.To}
			if rest, isRun := strings.CutPrefix(m.To, "run:"); isRun {
				r.as = v.leader[rest]
			}
			readers[sid], order = r, append(order, sid)
		}
		r.mail = append(r.mail, m)
	}
	for _, sid := range order {
		r := readers[sid]
		live := a.sessionState(infos, r.ws, r.sid)
		meta, ok := a.Tasks.Get(r.ws, r.sid)
		if !ok || meta.IsTerminal() && meta.Terminal.Program == termsess.Shell {
			continue
		}
		if live.State == "exited" {
			// Only a worker's that reported: the user closed their own
			// terminals, and one gone in mid-work counts as lost.
			d, isWorker := v.of(r.sid)
			if c, ok := a.Terminals.(TerminalController); ok && strings.HasPrefix(r.as, "dispatch:") && isWorker && !d.active() {
				a.once(r.sid, func() {
					if a.stillDue(r.sid, r.mail) {
						a.scheduleError(c.RemoteTerminalResume(ctx, r.ws, r.sid))
					}
				})
			}
			continue
		}
		if !live.Ready {
			continue
		}
		text := a.mailPointer(r.as, r.mail)
		a.once(r.sid, func() {
			if !a.stillDue(r.sid, r.mail) {
				return
			}
			err := a.tellSession(ctx, r.ws, r.sid, text)
			if !a.stillDue(r.sid, r.mail) {
				// Stopped while the words were on their way: stop it again.
				if v, err := a.orchestrated(); err == nil {
					if d, ok := v.of(r.sid); ok {
						a.haltSession(d.Job)
					}
				}
				return
			}
			if err != nil {
				a.scheduleError(err)
				return
			}
			a.orch.watch.Lock()
			defer a.orch.watch.Unlock()
			if a.orch.woke == nil {
				a.orch.woke = map[string]bool{}
			}
			for _, m := range r.mail {
				a.orch.woke[m.ID] = true
			}
		})
	}
}

// stillDue looks again, right before and after a session is told of mail.
func (a *App) stillDue(sid string, mail []Mail) bool {
	v, err := a.orchestrated()
	return err == nil && slices.ContainsFunc(mail, func(m Mail) bool { return v.due(m, sid) })
}

// once runs fn for the session unless one is still under way.
func (a *App) once(sid string, fn func()) {
	a.orch.watch.Lock()
	busy := a.orch.sending[sid]
	if !busy {
		if a.orch.sending == nil {
			a.orch.sending = map[string]bool{}
		}
		a.orch.sending[sid] = true
	}
	a.orch.watch.Unlock()
	if busy {
		return
	}
	a.queues.running.Go(func() {
		defer func() {
			a.orch.watch.Lock()
			delete(a.orch.sending, sid)
			a.orch.watch.Unlock()
		}()
		fn()
	})
}

// tellSession sends text to a conversation or terminal, as its user would.
func (a *App) tellSession(ctx context.Context, ws, sid, text string) error {
	meta, ok := a.Tasks.Get(ws, sid)
	if !ok {
		return errors.New("会话不在了")
	}
	if err := a.heldError(ws, sid); err != nil {
		return err
	}
	if err := a.handedError(ws, sid); err != nil {
		return err
	}
	if meta.IsTerminal() {
		if a.Terminals == nil {
			return errors.New("这里没有终端会话")
		}
		return a.Terminals.RemoteTerminalSend(ctx, ws, sid, text)
	}
	p, err := a.OpenTaskRuntime(ctx, ws, &meta)
	if err != nil {
		return err
	}
	a.trackSession(ws, sid, p)
	_ = p.Resume(ctx, sid)
	_, err = a.promptTask(ctx, p, ws, sid, text)
	return err
}

func (a *App) mailPointer(as string, mail []Mail) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Alcove 编排] 有 %d 条新消息：\n", len(mail))
	for i, m := range mail {
		if i == 5 {
			b.WriteString("- …\n")
			break
		}
		fmt.Fprintf(&b, "- %s：%s\n", m.Type, oneLineClip(m.Subject, 100))
	}
	fmt.Fprintf(&b, "运行 `%s orchestration check --from %s` 读取并处理。", a.CLICommand(), as)
	return b.String()
}

// workerPrompt is the message a worker starts with.
func (a *App) workerPrompt(d orchDispatch, s *orchTaskState) string {
	cli, from := a.CLICommand(), "dispatch:"+d.ID
	var b strings.Builder
	fmt.Fprintf(&b, `你在 Alcove 里工作，是被派来做一个任务的执行者。
任务 ID：%s
派发 ID：%s

派活的主控看不到这个会话，只能通过下面的命令联系。平时不用汇报进度，做完发一次 worker_done。
只做这个任务，自己做：除非任务要求，不要再开子 agent。在等 CI 或评审时也先发 worker_done，写明还差什么。

=== 命令 ===

  # 有消息时读取
  %[3]s orchestration check --from %[4]s

  # 要主控决定时提问，然后结束这一轮，有答复会叫醒你。不要用本地的提问工具，主控看不到
  %[3]s orchestration ask --from %[4]s --question "<问题>"

  # 被卡住，需要主控处理
  %[3]s orchestration send --from %[4]s --type escalation --subject "卡住了：<原因>" --body "<细节>"

  # 做完，只发一次。--body 三句话：做了什么、发现什么、还剩什么
  # 只有做不下去（例如没有仓库权限）才用 --outcome failed；做完了但结果不好，也是 succeeded，把问题写进 --body
  %[3]s orchestration send --from %[4]s --type worker_done --outcome succeeded --subject "<一句话结果>" --body "<三句话总结>"

  # 做到新的一步时留一句进度，用户和主控都看得到；新的一句替换旧的
  %[3]s task note --from %[4]s "<一句话，最多 200 字>" --stage <阶段>

命令提示 runtime_access_denied 说明沙箱挡住了连接，申请放行后重试同一条命令。

=== 发出 worker_done 之后 ===

这个任务就结束了：停下来，不要再做别的，也不要循环检查消息。之后用户直接说的话是新的要求，照做即可。
`, s.ID, d.ID, cli, from)
	if d.Job.Depth < a.orchLimits().Depth {
		fmt.Fprintf(&b, `
=== 再派执行者 ===

任务要求分给别人做时才用。它们向你汇报，全部结束后你再发 worker_done。

  %s orchestration worker-start --from %s --spec "<子任务>" --agent <agent> --worktree current
  %s orchestration reply --from %s --id <消息 ID> --body "<答复>"
`, cli, from, cli, from)
	}
	for _, id := range s.t.DependsOn {
		if dep, ok := a.depResult(id); ok {
			b.WriteString("\n=== 前置结果 ===\n\n" + dep + "\n")
		}
	}
	b.WriteString("\n=== 任务 ===\n\n" + s.Spec)
	return b.String()
}

// depResult is what a finished prerequisite, a task or a decision, says to
// the tasks after it.
func (a *App) depResult(id string) (string, bool) {
	db, err := a.Scheduler()
	if err != nil {
		return "", false
	}
	t, ok := db.Get(id)
	if !ok || len(t.Runs) == 0 || t.Runs[0].Result == "" {
		return "", false
	}
	if t.Kind == orchGateKind {
		return read[orchGate](t).Question + "\n决定：" + t.Runs[0].Result, true
	}
	return read[orchTask](t).Title + "：\n" + clipText(t.Runs[0].Result, 4000), true
}

// NewTerminalTask is the record of a terminal session start opens.
func NewTerminalTask(start TerminalStart) tasks.Task {
	t := tasks.Task{ID: start.Session, Title: start.Title, Runtime: tasks.RuntimeTerminal, Worktree: start.Worktree, CreatedAt: time.Now().UTC(),
		Terminal: &tasks.Terminal{Program: start.Program, RepoSession: sessexport.NewID()}}
	if t.Title == "" {
		t.Title = termsess.Title(start.Program)
	}
	if start.Program == termsess.Claude {
		t.Terminal.AgentSession = newUUID()
	}
	return t
}

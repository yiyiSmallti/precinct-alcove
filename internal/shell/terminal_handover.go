package shell

// 转成任务 and 在终端里打开 (ADR 0014 决定 6, phase 2; ADR 0011「在终端里接手」):
// one agent session, run either by the user's TUI in a terminal session or
// by the user's own native executor as a task, one at a time.
//
//	terminal T (claude --session-id X)
//	   │ 转成任务: T hangs up; once its program is gone, the task's runtime
//	   │ takes X (session/resume {agentSessionId: X}) and resumes it
//	   ▼
//	task K (claude -p --resume X, per turn)
//	   │ 在终端里打开: the runtime tells X and lets go of it (session/release);
//	   │ T (or a new terminal) resumes X; K is held: nothing goes in
//	   ▼
//	terminal T (claude --resume X) … 转成任务 or ending gives K back
//
// Both records carry the same repository sessionId (ADR 0013 §1), so the
// session repository sees one conversation going on.
//
// Ways this can go wrong, and what guards against each:
//   - two processes write X at once: the task's runtime takes X only after
//     the terminal's program exited, and the terminal starts only after
//     the runtime let go (or, for a runtime too old to, after it stopped);
//   - the coding bot's engine types into the task while the user has it
//     in the terminal: a held task takes no plugin input (App.SetHeld) and
//     no message from its own composer;
//   - a hold outlives its terminal (Alcove quit, the program ended): ending
//     the terminal gives the task back, and a hold found after a restart
//     is dropped;
//   - the task forgets which agent session it was: an old runtime that
//     does not tell its agent session falls back to the one the terminal
//     knew.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// holdPending holds a task while its runtime lets go of the agent session,
// before the terminal that takes it exists.
const holdPending = "-"

// nativeKind is the native executor that runs program's sessions as tasks.
func nativeKind(program string) string {
	switch program {
	case termsess.Claude:
		return "claude-code-native"
	case termsess.Codex:
		return "codex-native"
	}
	return ""
}

// programOfKind is the terminal program of a native executor, or "".
func programOfKind(kind string) string {
	switch alrt.NormalizeKind(kind) {
	case "claude-code-native":
		return termsess.Claude
	case "codex-native":
		return termsess.Codex
	}
	return ""
}

// linkedTask is the task a terminal session was turned into or opened
// from, or nil.
func (s *Shell) linkedTask(v *wsView, tk *taskView) *taskView {
	if tk == nil || tk.meta.Terminal == nil || tk.meta.Terminal.Task == "" {
		return nil
	}
	return v.tasks[tk.meta.Terminal.Task]
}

// linkedTerminal is the terminal session linked to task k, the newest, or
// nil.
func (s *Shell) linkedTerminal(v *wsView, k *taskView) *taskView {
	var best *taskView
	for _, t := range v.tasks {
		if t.meta.Terminal != nil && t.meta.Terminal.Task == k.meta.ID && (best == nil || t.meta.CreatedAt.After(best.meta.CreatedAt)) {
			best = t
		}
	}
	return best
}

// convertBlocked says why 转成任务 cannot be done now: "-" when the button
// is not offered at all, "" when it can.
func (s *Shell) convertBlocked(v *wsView, tk *taskView) string {
	ts, meta := tk.term, tk.meta.Terminal
	if tk.meta.PendingWorktree != nil || !termsess.Rich(meta.Program) || nativeKind(meta.Program) == "" || s.isRemote() || ts.missing || tk.meta.HandedTo != "" {
		return "-"
	}
	if ts.term == nil && s.linkedTask(v, tk) != nil {
		return "-" // already turned: it comes back with 在终端里打开
	}
	kind := nativeKind(meta.Program)
	switch {
	case ts.launching:
		return tx("程序正在启动")
	case meta.AgentSession == "":
		return tx("会话还没开始，先发一句话")
	case tk.session.Running():
		return tx("正在回复，等这一轮结束或先停止")
	case ts.needsTerminal || s.termAsking(v, tk):
		return tx("终端里有事等你处理，处理完再转")
	case !s.isRuntimeReady(kind):
		return fmt.Sprintf(tx("没有可用的本机执行者「%s」：在「设置 › 运行时」里装好再转"), s.runtimeTitle(kind))
	}
	return ""
}

// convertToTask turns a terminal session into a task of the user's own
// native executor on the same agent session (or gives it back to the task
// it was opened from).
func (s *Shell) convertToTask(v *wsView, tk *taskView) {
	ts, meta := tk.term, tk.meta.Terminal
	if why := s.convertBlocked(v, tk); why != "" {
		if why != "-" {
			ts.err = why
		}
		return
	}
	agent := meta.AgentSession
	k := s.linkedTask(v, tk)
	if tk.meta.Worktree == nil && s.App.UsesLayers(v.ws.ID) {
		// The task would run in a session layer, not in the folder the
		// terminal worked in.
		ts.err = tx("这个工作区的任务在会话层里跑，终端会话还不能转成任务")
		return
	}
	if k == nil {
		k = s.addTask(v, tasks.Task{ID: "chat-" + newID()[:16], Title: tk.meta.Title, Runtime: nativeKind(meta.Program),
			Worktree: tk.meta.Worktree, RepoSession: meta.RepoSession})
		meta.Task = k.meta.ID
	}
	// What the task shows is the whole conversation, as the transcript has
	// it: the turns of both sides.
	term := ts.term
	var gone <-chan struct{}
	if term != nil {
		gone = term.Done()
		if ts.link != nil {
			gone = ts.link.Exited()
			k.meta.HeldBy = tk.meta.ID
			s.App.SetHeld(v.ws.ID, k.meta.ID, tk.meta.ID)
		}
		s.hangUp(v, tk) // gives k back too, once its program is gone
	}
	// The runtime's own event watermark stays: a new task starts at 0.
	// A transcript not yet read in full (a terminal opened a moment ago)
	// does not replace the longer history the task has.
	if len(ts.conv.Entries) >= len(k.session.Entries) {
		snap := events.Snapshot{Title: tk.meta.Title, Seq: k.session.Snapshot().Seq}
		for _, e := range ts.conv.Entries {
			snap.Entries = append(snap.Entries, e.SnapshotEntry())
		}
		k.session = events.NewSession(k.meta.ID)
		k.session.Restore(snap)
		s.saveTranscript(v, k)
	}
	s.saveTask(v, tk)
	s.saveTerminalManifest(v, tk)
	ts.err = ""
	k.starting, k.err = true, ""
	k.meta.UpdatedAt = time.Now().UTC()
	s.saveTask(v, k)
	v.current = k.meta.ID
	kmeta, wsID := k.meta, v.ws.ID
	go func() {
		var err error
		if term != nil {
			// The terminal's program lets go of the session first.
			select {
			case <-gone:
			case <-time.After(10 * time.Second):
				err = errors.New(tx("终端里的程序还没退出，等它退出后在任务上再试"))
			}
		}
		ctx := context.Background()
		var p *alrt.Process
		if err == nil {
			p, err = s.openTaskProcess(ctx, wsID, &kmeta)
		}
		got := ""
		if err == nil {
			got, err = p.ResumeAgent(ctx, kmeta.ID, agent)
		}
		switch {
		case err != nil:
		case got == "":
			err = errors.New(tx("这个版本的本机执行者不支持接手会话，请在「设置 › 运行时」里更新运行时插件；终端会话已挂断，可以在那里「在终端里打开」接着用"))
		case got != agent:
			err = errors.New(fmt.Sprintf(tx("本机执行者没有接上同一个会话（%s）"), got))
		}
		s.post(func() {
			s.withLocalState(func() {
				k.starting = false
				if err != nil {
					k.err = tx("转成任务没有完成：") + describe(err)
					return
				}
				s.noteAgentSession(v, k, agent)
				k.runtimeID = p.ID
				if p.Spec.Worktree == "" {
					v.runtimeID = p.ID
				}
				s.byRuntime[p.ID] = wsID
			})
		})
	}()
}

// openTaskProcess opens the runtime a task runs in, as send does.
func (s *Shell) openTaskProcess(ctx context.Context, wsID string, meta *tasks.Task) (*alrt.Process, error) {
	if meta.Worktree != nil {
		return s.App.OpenTaskRuntime(ctx, wsID, meta)
	}
	return s.App.OpenSessionRuntime(ctx, wsID, meta.ID, meta.RuntimeKind())
}

// handoverBlocked says why a task cannot be opened in the terminal now:
// "-" when it is not offered (not a native executor's task), "" when it
// can.
func (s *Shell) handoverBlocked(v *wsView, k *taskView) string {
	if k.meta.PendingWorktree != nil || k.isTerminal() || s.isRemote() || programOfKind(k.meta.RuntimeKind()) == "" {
		return "-"
	}
	if k.meta.HeldBy != "" || k.meta.HandedTo != "" {
		// Held: the page says so, with the way to the terminal. Handed
		// over (切换 Agent 继续): another agent goes on with it.
		return "-"
	}
	switch {
	case k.session.Running() || k.starting || k.stopping:
		return tx("正在执行，等这一轮结束或先停止")
	case v.waiting(k):
		return tx("有确认或提问在等你，处理完再接手")
	}
	return ""
}

// openInTerminal resumes a native executor's task in a terminal session of
// the user's own (ADR 0011「在终端里接手」): the runtime lets go of the agent
// session, the terminal resumes it, and the task takes no input meanwhile.
// view, when given, is the view the terminal session opens in.
func (s *Shell) openInTerminal(v *wsView, k *taskView, view ...string) {
	if k == nil {
		return
	}
	if why := s.handoverBlocked(v, k); why != "" {
		if why != "-" {
			k.err = why
		}
		return
	}
	if k.meta.Worktree == nil && s.App.LayerStatus(v.ws.ID, k.meta.ID).Layer != nil {
		// Its files are in the layer's mount, not the folder a terminal
		// would open in.
		k.err = tx("这个任务在会话层里跑，暂不支持在终端里接手")
		return
	}
	program := programOfKind(k.meta.RuntimeKind())
	known := ""
	if t := s.linkedTerminal(v, k); t != nil {
		known = t.meta.Terminal.AgentSession
	}
	k.starting, k.err = true, ""
	kmeta, wsID := k.meta, v.ws.ID
	// Held from now: nothing goes in while the runtime lets go.
	s.App.SetHeld(wsID, k.meta.ID, holdPending)
	go func() {
		ctx := context.Background()
		p, err := s.openTaskProcess(ctx, wsID, &kmeta)
		agent := ""
		if err == nil {
			agent, err = p.ResumeAgent(ctx, kmeta.ID, "")
			if notSupported(err) || notFound(err) {
				// An old runtime, or one that never ran a turn of it.
				agent, err = "", nil
			}
		}
		if err == nil && agent == "" {
			agent = known
		}
		if err == nil && agent == "" {
			err = errors.New(tx("本机执行者没有告诉 Alcove 它的会话 id（需要更新运行时插件），没法在终端里接手"))
		}
		if err == nil {
			err = p.Release(ctx, kmeta.ID)
			if notSupported(err) {
				// A runtime too old to let go of one session: it stops,
				// when no other task of it is at work.
				err = s.stopIdleRuntime(p, kmeta.ID)
			}
		}
		s.post(func() {
			s.withLocalState(func() {
				k.starting = false
				if err != nil {
					s.App.SetHeld(wsID, k.meta.ID, "")
					k.err = tx("没能在终端里打开：") + describe(err)
					return
				}
				k.meta.AgentSession = agent
				s.handOver(v, k, program, agent, view...)
			})
		})
	}()
}

// handOver starts the terminal session that holds k's agent session (UI
// thread): the one k came from, or a new one.
func (s *Shell) handOver(v *wsView, k *taskView, program, agent string, view ...string) {
	t := s.linkedTerminal(v, k)
	if t != nil && (t.term == nil || t.term.term != nil || t.term.launching || t.meta.Terminal.Program != program) {
		t = nil
	}
	if t == nil {
		meta := tasks.Task{ID: "term-" + newID()[:16], Title: taskTitle(k), Runtime: tasks.RuntimeTerminal, Worktree: k.meta.Worktree,
			Terminal: &tasks.Terminal{Program: program, AgentSession: agent, RepoSession: s.repoSessionOf(v, k), View: viewConversation, Task: k.meta.ID}}
		t = s.addTask(v, meta)
		t.term = &termState{rec: &termsess.Records{Dir: s.App.TerminalDir(meta.ID), Redact: s.App.RedactProjectSecrets}, patches: map[string]string{}}
		t.term.conv = termsess.NewConversation(program)
	} else {
		t.meta.Terminal.AgentSession = agent
		t.meta.Worktree = k.meta.Worktree
	}
	if program == termsess.Codex && t.meta.Terminal.Transcript == "" {
		t.meta.Terminal.Transcript = termsess.CodexTranscriptByID(agent)
	}
	if len(view) > 0 {
		t.meta.Terminal.View = view[0]
	}
	k.endWork("")
	k.meta.HeldBy = t.meta.ID
	s.saveTask(v, k)
	s.App.SetHeld(v.ws.ID, k.meta.ID, t.meta.ID)
	s.saveTask(v, t)
	v.current = t.meta.ID
	s.focus(v.ws.ID)
	s.launchTerminal(v, t, true, false, "") // a start that fails gives k back
}

// repoSessionOf is the repository sessionId of task k: the one it carries,
// the ledger's, or a new one it keeps from now on.
func (s *Shell) repoSessionOf(v *wsView, k *taskView) string {
	if k.meta.RepoSession != "" {
		return k.meta.RepoSession
	}
	if rec, ok := s.App.Export.Lookup(v.ws.ID, k.meta.ID, ""); ok {
		k.meta.RepoSession = rec.SessionID
	} else {
		k.meta.RepoSession = uuid4()
	}
	s.saveTask(v, k)
	return k.meta.RepoSession
}

// releaseHold gives the task a terminal session held back to it, once
// the terminal's program is gone (UI thread).
func (s *Shell) releaseHold(v *wsView, t *taskView) {
	k := s.linkedTask(v, t)
	if k == nil {
		// The task was removed meanwhile: its hold goes all the same.
		if id := t.meta.Terminal.Task; id != "" && s.App.HeldBy(v.ws.ID, id) == t.meta.ID {
			s.App.SetHeld(v.ws.ID, id, "")
		}
		return
	}
	if k.meta.HeldBy != t.meta.ID {
		return
	}
	k.meta.HeldBy = ""
	s.saveTask(v, k)
	s.App.SetHeld(v.ws.ID, k.meta.ID, "")
}

// dropStaleHold forgets a hold whose terminal no longer runs (a task read
// back after Alcove restarted).
func (s *Shell) dropStaleHold(v *wsView, k *taskView) {
	if k.meta.HeldBy == "" {
		return
	}
	if t := v.tasks[k.meta.HeldBy]; t != nil && t.term != nil && t.term.term != nil {
		return
	}
	k.meta.HeldBy = ""
	s.saveTask(v, k)
	s.App.SetHeld(v.ws.ID, k.meta.ID, "")
}

// stopIdleRuntime stops a runtime that cannot let go of one session, when
// none of its other tasks is at work.
func (s *Shell) stopIdleRuntime(p *alrt.Process, except string) error {
	busy := false
	s.now(func() {
		for _, v := range s.views {
			for _, t := range v.tasks {
				if t.meta.ID != except && t.runtimeID == p.ID && (t.session.Running() || t.starting) {
					busy = true
				}
			}
		}
	})
	if busy {
		return errors.New(tx("这个执行者进程里还有别的任务在跑，而它的版本不能单独放开一个会话：等那些任务结束再接手，或更新运行时插件"))
	}
	return p.Stop(0)
}

// notFound reports a runtime's answer that it knows no such session.
func notFound(err error) bool {
	var je *jsonrpc.Error
	return errors.As(err, &je) && je.Code == -32004
}

// notSupported reports a runtime's answer that it has no such method.
func notSupported(err error) bool {
	var je *jsonrpc.Error
	return errors.As(err, &je) && je.Code == jsonrpc.CodeMethodNotFound
}

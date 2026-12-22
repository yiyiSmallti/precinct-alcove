package shell

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/layers"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// 切换 Agent 继续: a task one agent is doing goes on with another, in the
// same folder or worktree. The old task stops (its turn cancelled, its
// terminal hung up) and takes no more input; a new task of the chosen
// runtime or agent starts there with a brief of what was done
// (agents.Handoff). The two point at each other, HandedTo and HandedFrom.
//
// Ways this can go wrong, and what guards against each:
//   - both agents write the folder at once: the old one is stopped first
//     (its turn cancelled and seen to end, or its terminal hung up), the
//     handover is refused while it is still starting, and its task refuses
//     input from then on, from the phone too (app.handedError);
//   - the new agent trusts a stale summary: the brief carries the folder's
//     git state and asks it to check the folder first;
//   - the shared worktree goes with the old task when that is removed:
//     DeleteTask keeps a worktree another task still names;
//   - a terminal opened from a task (在终端里打开) lets go of that task
//     when it is hung up: the task is handed over with it (linked);
//   - the old task's edits sit in its session layer, not yet in the folder
//     (ADR 0015): a runtime takes the layer over (Layers.Carry); a
//     terminal session, which runs in the folder itself, is refused until
//     they are merged back (layerPending).

// taskAgent is the composer kind of the agent doing tk: a runtime kind, or
// draftTerminal plus the terminal session's program.
func taskAgent(tk *taskView) string {
	if tk.isTerminal() {
		return draftTerminal + tk.meta.Terminal.Program
	}
	return tk.meta.RuntimeKind()
}

// switchBlocked says why tk cannot be handed over now; "-" hides the
// choice altogether.
func (s *Shell) switchBlocked(tk *taskView) string {
	switch {
	case s.isRemote() && !s.showsHost():
		return "-"
	case tk.isTerminal() && tk.meta.Terminal.Program == termsess.Shell:
		return "-"
	case tk.meta.PendingWorktree != nil:
		return tx("请先完成独立副本初始化")
	case tk.meta.HandedTo != "":
		return tx("已经切换给别的 Agent 了")
	case tk.meta.HeldBy != "":
		return tx("正在终端里人工接手")
	case tk.starting, tk.stopping,
		tk.isTerminal() && tk.term != nil && tk.term.launching:
		// A launch or stop under way would land after the handover: the
		// old agent would start, or go on, beside the new one.
		return tx("正在启动或停止，稍等再切换")
	}
	if k := s.linkedTaskOf(tk); k != nil && (k.session.Running() || k.starting || k.stopping) {
		// The terminal went on as a task (转成任务) that is working now:
		// handing the terminal over would leave that task running.
		return tx("它转成的任务正在执行，等这一轮结束或先停止")
	}
	switch {
	case tk.legacy, tk.meta.Source != "":
		// A plugin's task (a bot's) goes on as the plugin drives it.
		return "-"
	}
	return ""
}

// linkedTaskOf is the runtime task a terminal session was turned into or
// opened from, nil for none.
func (s *Shell) linkedTaskOf(tk *taskView) *taskView {
	if !tk.isTerminal() || tk.meta.Terminal.Task == "" {
		return nil
	}
	for _, v := range s.views {
		if k := v.tasks[tk.meta.Terminal.Task]; k != nil && !k.isTerminal() {
			return k
		}
	}
	return nil
}

// switchMenu fills a menu with the agents tk can be handed over to.
func (s *Shell) switchMenu(mn *ui.Menu, v *wsView, tk *taskView) {
	why := s.switchBlocked(tk)
	if why == "-" {
		return
	}
	mn.Submenu(tx("切换 Agent 继续"), func(sm *ui.Menu) {
		if why != "" {
			sm.Item(why).Disabled(true)
			return
		}
		cur := taskAgent(tk)
		n := 0
		for _, d := range s.agentDestinations() {
			if d.kind == cur {
				continue
			}
			n++
			if sm.Item(d.label).Chosen() {
				s.switchAgent(v, tk, d.kind)
			}
		}
		if n == 0 {
			sm.Item(tx("没有别的可用 Agent")).Disabled(true)
		}
		sm.Separator()
		if sm.Item(tx("管理 Agent…")).Chosen() {
			s.page, s.prefs.tab = PageSettings, tabAgents
		}
	})
}

// switchAgent hands tk over to dest (a composer kind): it stops tk, makes
// the brief off the UI thread, and starts the new task with it.
func (s *Shell) switchAgent(v *wsView, tk *taskView, dest string) {
	if s.switchBlocked(tk) != "" {
		return
	}
	if !strings.HasPrefix(dest, draftTerminal) && !s.isRuntimeReady(dest) {
		tk.err = fmt.Sprintf(tx("%s 运行时未就绪。"), s.destTitle(dest))
		return
	}
	if s.showsHost() {
		s.switchHostAgent(v, tk, dest)
		return
	}
	toTerminal := strings.HasPrefix(dest, draftTerminal)
	if toTerminal && !tk.session.Running() {
		if why := s.layerPending(v, tk, false); why != "" {
			tk.err = layerRefusal(why)
			return
		}
	}
	h := agents.Handoff{
		Title: tk.meta.Title,
		From:  s.destTitle(taskAgent(tk)),
		To:    s.destTitle(dest),
		Dir:   taskDir(v, tk),
	}
	if tk.isTerminal() && !tk.isACP() && !termsess.Rich(tk.meta.Terminal.Program) {
		if ts := tk.term; ts != nil && ts.term != nil {
			h.Screen = ts.term.Text()
		} else if ts != nil && ts.hist != nil {
			h.Screen = ts.hist.Text()
		}
	} else {
		h.Entries = append([]*events.Entry(nil), tk.session.Entries...)
	}
	// The old agent stops before the new one starts in its folder: a
	// terminal is hung up now; a runtime's turn is cancelled below, and the
	// new task waits until it has ended.
	running := false
	var exited func() <-chan struct{}
	if tk.isTerminal() {
		if tk.term.alive() {
			// Hung up is SIGHUP: the program may take a moment to go (it
			// is killed if it ignores it); the new one waits for it below.
			exited = tk.term.exited
			s.hangUp(v, tk)
		}
	} else if tk.session.Running() {
		running, tk.stopping, tk.err = true, true, ""
	}
	tk.queued, tk.pendingImmediate = nil, ""
	// Taken now, so that a second click or a message cannot race the brief.
	s.setHanded(v, tk, "-")
	from := tk
	rt := tk.runtimeID
	if rt == "" {
		rt = v.runtimeID
	}
	undo := func(why string) {
		s.post(func() {
			from.stopping, from.err = false, why
			s.setHanded(v, from, "")
		})
	}
	go func() {
		if exited != nil {
			select {
			case <-exited():
			case <-time.After(handoverStopWait / 3):
				undo(tx("没有切换：终端里的程序挂断后还没退出，原来的 Agent 可能还在改文件。"))
				return
			}
		}
		if running {
			if err := s.stopForHandover(rt, from); err != nil {
				undo(tx("没有切换：") + err.Error())
				return
			}
			if toTerminal {
				// The cancelled turn's edits go back to the folder after it
				// ends: the terminal agent works there.
				if why := s.awaitLayerMerged(v, from); why != "" {
					undo(layerRefusal(why))
					return
				}
			}
		}
		h.Git = agents.GitState(context.Background(), h.Dir)
		brief := h.Brief()
		s.post(func() { s.withLocalState(func() { s.startHandedTask(v, from, dest, brief) }) })
	}()
}

// handoverStopWait is how long a handover waits for the old agent's turn
// to end once cancelled.
var handoverStopWait = 30 * time.Second

// stopForHandover cancels tk's running turn and waits until the session
// says it has ended (off the UI thread). An error leaves the handover
// undone: the old agent may still be writing the folder.
func (s *Shell) stopForHandover(rt string, tk *taskView) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	err := s.App.CancelSession(ctx, rt, tk.meta.ID)
	cancel()
	if err != nil {
		return fmt.Errorf(tx("停不下 %s：%s"), tk.meta.Title, describe(err))
	}
	deadline := time.Now().Add(handoverStopWait)
	for {
		running := true
		s.now(func() { running = tk.session.Running() })
		if !running {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New(tx("取消后这一轮还没停下，原来的 Agent 可能还在改文件"))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// startHandedTask starts the task that takes from over (UI thread).
func (s *Shell) startHandedTask(v *wsView, from *taskView, dest, brief string) {
	title := from.meta.Title
	var to *taskView
	if program, ok := strings.CutPrefix(dest, draftTerminal); ok {
		to = s.newTerminalIn(v, program, from.meta.Worktree, title, from.meta.ID, brief)
	} else {
		kind := alrt.NormalizeKind(dest)
		perm := from.meta.Permission
		if from.isTerminal() || perm == permission.Workspace {
			perm = ""
		}
		id := "chat-" + newID()[:16]
		if from.meta.Worktree == nil && s.App != nil && s.App.Layers != nil {
			if _, ok := s.App.Layers.Get(v.ws.ID, from.meta.ID); ok {
				// Its layer opens on the old task's, edits not yet merged
				// back included.
				s.App.Layers.Carry(v.ws.ID, id, from.meta.ID)
			}
		}
		to = s.addTask(v, tasks.Task{ID: id, Title: title, Runtime: kind,
			Worktree: from.meta.Worktree, Permission: perm, HandedFrom: from.meta.ID})
		v.current = to.meta.ID
		s.focus(v.ws.ID)
		s.send(v, to, brief)
	}
	if to == nil {
		s.setHanded(v, from, "")
		return
	}
	s.setHanded(v, from, to.meta.ID)
}

// switchHostAgent hands tk over to dest on this computer's resident host:
// cancels the old session if running, builds the handoff brief from its
// entries and workspace git state, and starts the chosen agent on the host.
func (s *Shell) switchHostAgent(v *wsView, tk *taskView, dest string) {
	wsID, hostID, fromID := v.ws.ID, s.hostID, tk.meta.ID
	h := agents.Handoff{
		Title: tk.meta.Title,
		From:  s.destTitle(taskAgent(tk)),
		To:    s.destTitle(dest),
		Dir:   taskDir(v, tk),
	}
	if tk.isTerminal() && !tk.isACP() && !termsess.Rich(tk.meta.Terminal.Program) {
		if tk.hostScreen != nil && tk.hostScreen.term != nil {
			h.Screen = tk.hostScreen.term.Text()
		}
	} else {
		h.Entries = append([]*events.Entry(nil), tk.session.Entries...)
	}
	needCancel := tk.session.Running() || (tk.isTerminal() && tk.meta.Terminal != nil && !tk.meta.Terminal.Exited)
	tk.stopping, tk.err = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rc, err := s.App.Mesh.Connect(ctx, hostID)
		if err != nil {
			s.post(func() {
				tk.stopping = false
				tk.err = tx("连接本机宿主失败：") + describe(err)
			})
			return
		}
		if needCancel {
			_ = rc.Call(ctx, mesh.MethodTaskCancel, mesh.TaskCancelRequest{WorkspaceID: wsID, SessionID: fromID}, nil)
		}
		h.Git = agents.GitState(ctx, h.Dir)
		brief := h.Brief()
		if program, ok := strings.CutPrefix(dest, draftTerminal); ok {
			s.post(func() {
				tk.stopping = false
				s.startHostTerminal(v, program, brief)
			})
			return
		}
		var resp mesh.TaskSendResponse
		err = rc.Call(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{
			WorkspaceID: wsID,
			Text:        brief,
			RuntimeKind: alrt.NormalizeKind(dest),
		}, &resp)
		s.post(func() {
			tk.stopping = false
			if err != nil {
				tk.err = tx("切换 Agent 失败：") + describe(err)
				return
			}
			if vv := s.views[wsID]; vv != nil && resp.SessionID != "" {
				vv.pendingCurrent = resp.SessionID
			}
			s.focus(wsID)
			s.refreshActiveRemote()
		})
	}()
}

// setHanded records tk as handed over to (an id, "-" while under way, ""
// undone), and the task its terminal was opened from (在终端里打开) with
// it: hanging the terminal up gives that task back, and it would take
// input again beside the new agent.
func (s *Shell) setHanded(v *wsView, tk *taskView, to string) {
	tk.endWork("")
	tk.meta.HandedTo = to
	s.saveTask(v, tk)
	if tk.isTerminal() {
		if k := s.linkedTask(v, tk); k != nil && !k.isTerminal() {
			k.meta.HandedTo = to
			s.saveTask(v, k)
		}
	}
}

// handedNotes are the bars of a task that was handed over, or took over
// from another.
func (s *Shell) handedNotes(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	if to := tk.meta.HandedTo; to != "" {
		if to == "-" {
			noteBar(c, pal, icTerminal, tx("正在切换给别的 Agent…"), "", nil)
			return
		}
		name := tx("别的 Agent")
		if nt := v.tasks[to]; nt != nil {
			name = s.destTitle(taskAgent(nt))
		}
		noteBar(c, pal, icTerminal, fmt.Sprintf(tx("这个任务已经切换给 %s 接着做：这里不再接收输入。"), name), tx("去看"), func() {
			s.openTask(v, to)
		})
		return
	}
	if from := tk.meta.HandedFrom; from != "" {
		if ft := v.tasks[from]; ft != nil {
			noteBar(c, pal, icTerminal, fmt.Sprintf(tx("从 %s 接手：第一条消息是交接说明。"), s.destTitle(taskAgent(ft))), tx("看之前的"), func() {
				s.openTask(v, from)
			})
		}
	}
}

// layerPending says what of tk's edits is only in its session layer, not
// in the folder; "" when nothing is (or tk has no layer). A turn every
// merge back has reached carries Pub; an idle task's last turn without an
// end never sent its prompt, so wrote nothing, unless strict (right after
// a cancel, when its end is still to be recorded).
func (s *Shell) layerPending(v *wsView, tk *taskView, strict bool) string {
	if tk.isTerminal() || tk.meta.Worktree != nil || s.App == nil || s.App.Layers == nil {
		return ""
	}
	l, ok := s.App.Layers.Get(v.ws.ID, tk.meta.ID)
	if !ok {
		return ""
	}
	switch {
	case l.Deliver:
		return tx("这个任务的改动只在它的会话层里（由插件交付，不合回文件夹）")
	case l.State == layers.StateConflict:
		return tx("这个任务合回文件夹时有冲突，改动还在会话层里")
	case l.State == layers.StateWaiting:
		return tx("这个任务的改动在等写权限合回文件夹")
	case l.State == layers.StateError:
		return tx("这个任务的改动没能合回文件夹")
	}
	for i, t := range l.Turns {
		last := i == len(l.Turns)-1
		switch {
		case t.End == "" && last && !strict:
		case t.End == "":
			return tx("这个任务这一轮的改动还没合回文件夹")
		case t.Pub == "":
			return tx("这个任务的改动还在会话层里，没合回文件夹")
		}
	}
	return ""
}

// layerRefusal is the error of a handover to a terminal agent refused by
// layerPending's why.
func layerRefusal(why string) string {
	return fmt.Sprintf(tx("没有切换：%s，终端里的 Agent 看不到。先在任务里把它合回文件夹，或者切给运行时（会接着会话层做）。"), why)
}

// awaitLayerMerged waits (off the UI thread) until tk's cancelled turn has
// ended and gone back to the folder; it returns why not when it does not
// in time.
func (s *Shell) awaitLayerMerged(v *wsView, tk *taskView) string {
	deadline := time.Now().Add(handoverStopWait)
	for {
		why := s.layerPending(v, tk, true)
		if why == "" || time.Now().After(deadline) {
			return why
		}
		time.Sleep(200 * time.Millisecond)
	}
}

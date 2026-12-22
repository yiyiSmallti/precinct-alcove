package shell

import (
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Automatic hibernation: a task left idle for the minutes the settings say
// is put to sleep. A terminal agent's program is hung up, its session id
// kept, and the program resumes that session when the task is opened again
// or sent a message; a conversation's own runtime is stopped and starts
// again with the next message. Only what is plainly finished sleeps: its
// turn has ended and nothing waits on the user, it is not on the screen,
// orchestration does not count on it, no message waits to go to it and the
// user has not asked it to keep running. A terminal agent that cannot
// resume its session never sleeps.

// hibernateEvery is how often idle tasks are looked for.
const hibernateEvery = time.Minute

// What hibernation does to a terminal agent, set by the tests; nil hangs
// up its program and resumes it on its session.
var (
	hibernateHangUp func(s *Shell, v *wsView, tk *taskView)
	hibernateResume func(s *Shell, v *wsView, tk *taskView, first string)
)

// hibernateAfter is how long a task idles before it sleeps; 0 never.
func (s *Shell) hibernateAfter() time.Duration {
	return hibernateMinutes(s.settings.Chat.HibernateMinutes)
}

func hibernateMinutes(m int) time.Duration {
	switch {
	case m < 0:
		return 0
	case m == 0:
		m = app.DefaultHibernateMinutes
	}
	return time.Duration(m) * time.Minute
}

// hibernateFacts are what decides whether a task may sleep.
type hibernateFacts struct {
	terminal bool
	// alive: a terminal's program runs. resumable: it can take its
	// session up again after it is hung up.
	alive, resumable bool
	busy             bool // a turn, a launch, a stop, a merge or automatic work under way
	waiting          bool // a request waits on the user, or the terminal does
	shown            bool // on the screen
	managed          bool // a plugin's, held, handed over, or being set up
	orchestrated     bool // orchestration counts on it
	queued           bool // a message waits to go to it
	keepAwake        bool // the user said to keep it running
	hibernated       bool
}

// hold is why the task stays awake, "" when it may sleep.
func (f hibernateFacts) hold() string {
	switch {
	case f.hibernated:
		return "hibernated"
	case f.keepAwake:
		return "keep-awake"
	case f.managed:
		return "managed"
	case f.busy:
		return "busy"
	case f.waiting:
		return "waiting"
	case f.shown:
		return "shown"
	case f.orchestrated:
		return "orchestrated"
	case f.queued:
		return "queued"
	case f.terminal && !f.alive:
		return "not-running"
	case f.terminal && !f.resumable:
		return "not-resumable"
	}
	return ""
}

// hibernateDue reports whether a task idle since from has idled long
// enough by now.
func hibernateDue(from, now time.Time, after time.Duration) bool {
	return after > 0 && !from.IsZero() && now.Sub(from) >= after
}

// termResumable reports whether a terminal agent takes its session up
// again: it has one, and its program can be started on it.
func termResumable(m *tasks.Terminal, acp bool) bool {
	if m == nil || m.Program == termsess.Shell || m.AgentSession == "" {
		return false
	}
	return acp || historyResumeArgs(m.Program, m.AgentSession) != nil
}

// taskShown reports whether the task is on the screen: the page shown, or
// a terminal pane of the desk.
func (s *Shell) taskShown(v *wsView, tk *taskView) bool {
	return s.page == pageWS+v.ws.ID && v.current == tk.meta.ID || v.desk.terminalVisible(tk.meta.ID)
}

func (s *Shell) hibernateFacts(v *wsView, tk *taskView, held map[string]bool, known bool) hibernateFacts {
	p := tk.meta.Placement
	f := hibernateFacts{terminal: tk.isTerminal(), keepAwake: p.KeepAwake, hibernated: !p.Hibernated.IsZero()}
	f.managed = tk.meta.Source != "" || tk.meta.HeldBy != "" || tk.meta.HandedTo != "" || tk.meta.PendingWorktree != nil ||
		tk.copyCancel != nil || tk.removeOnStop || p.Sleeping || s.space.cleaning[spaceRef(v, tk)]
	f.orchestrated = !known || held[tk.meta.ID]
	f.queued = len(tk.queued) > 0 || len(tk.steering) > 0 || tk.pendingImmediate != "" ||
		s.App != nil && s.App.TaskQueued(v.ws.ID, tk.meta.ID)
	f.shown = s.taskShown(v, tk)
	sess := tk.session
	running := sess != nil && (sess.Running() || sess.AgentsRunning() > 0)
	if f.terminal {
		ts := tk.term
		f.alive = ts.alive()
		f.resumable = termResumable(tk.meta.Terminal, tk.isACP())
		f.busy = ts == nil || ts.launching || ts.rejoining || ts.installing || running || tk.stopping
		if ts != nil {
			f.waiting = v.waiting(tk) || ts.needsTerminal || ts.draft.Held() || len(ts.pending) > 0 || ts.ending
		}
		// A terminal holding a task the user took over in it.
		if linked := s.linkedTask(v, tk); linked != nil && linked.meta.HeldBy == tk.meta.ID {
			f.managed = true
		}
		return f
	}
	f.busy = running || tk.starting || tk.stopping || tk.merging || tk.run != nil || tk.branch != nil || s.waitingFor(v, tk)
	as, qs := v.pending(tk)
	f.waiting = len(as)+len(qs) > 0 || v.waiting(tk) || s.planPending(v, tk)
	return f
}

// hibernatedAwake reports whether a task marked asleep was woken some other
// way: its program or turn runs again.
func hibernatedAwake(tk *taskView) bool {
	if tk.isTerminal() {
		return tk.term != nil && (tk.term.alive() || tk.term.launching || tk.term.rejoining)
	}
	return tk.starting || tk.session != nil && tk.session.Running()
}

// StartHibernation looks for idle tasks to put to sleep until Alcove quits.
func (s *Shell) StartHibernation() {
	go func() {
		for range time.Tick(hibernateEvery) {
			if s.quitting.Load() {
				return
			}
			s.hibernateTick(time.Now())
		}
	}()
}

// hibernateTick reads what orchestration holds, then looks over the tasks
// on the UI thread.
func (s *Shell) hibernateTick(now time.Time) {
	if s.App == nil {
		return
	}
	held, known := s.App.OrchestratedSessions()
	s.post(func() {
		for _, ref := range s.hibernateSweep(now, held, known) {
			go s.hibernateChat(ref, now, held, known)
		}
	})
}

// hibernateSweep starts and ends each task's idle time, puts the terminal
// agents due to sleep and returns the conversations due, whose runtimes are
// looked at off the UI thread. Called under s.mu.
func (s *Shell) hibernateSweep(now time.Time, held map[string]bool, known bool) []tasks.Ref {
	if s.isRemote() || s.App == nil {
		return nil
	}
	after := s.hibernateAfter()
	var chats []tasks.Ref
	for _, v := range s.views {
		if v == nil {
			continue
		}
		for _, tk := range v.tasks {
			if !tk.meta.Placement.Hibernated.IsZero() && hibernatedAwake(tk) {
				s.setHibernated(v, tk, time.Time{})
			}
			f := s.hibernateFacts(v, tk, held, known)
			if f.hold() != "" {
				tk.idleFrom = time.Time{}
				continue
			}
			if tk.idleFrom.IsZero() {
				tk.idleFrom = now
			}
			from := tk.idleFrom
			if tk.meta.UpdatedAt.After(from) {
				from = tk.meta.UpdatedAt
			}
			if tk.term != nil && tk.term.lastStop.After(from) {
				from = tk.term.lastStop
			}
			if !hibernateDue(from, now, after) {
				continue
			}
			if !f.terminal {
				chats = append(chats, spaceRef(v, tk))
				continue
			}
			if hibernateHangUp != nil {
				hibernateHangUp(s, v, tk)
			} else {
				s.hangUp(v, tk)
			}
			s.setHibernated(v, tk, now)
		}
	}
	return chats
}

// hibernateChat stops a conversation's own runtime and marks it asleep, if
// it has one up and idle and is still idle once it is stopped.
func (s *Shell) hibernateChat(ref tasks.Ref, now time.Time, held map[string]bool, known bool) {
	if !s.App.TaskRuntimeIdle(ref) || s.App.SleepTask(ref) != nil || s.App.TaskRuntimeIdle(ref) {
		return
	}
	s.post(func() {
		v, tk := s.views[ref.Workspace], s.spaceTask(ref)
		if s.isRemote() || v == nil || tk == nil || s.hibernateFacts(v, tk, held, known).hold() != "" {
			return
		}
		s.setHibernated(v, tk, now)
	})
}

// setHibernated marks the task asleep since at, or awake (zero).
func (s *Shell) setHibernated(v *wsView, tk *taskView, at time.Time) {
	tk.idleFrom = time.Time{}
	p := tk.meta.Placement
	p.Hibernated = at
	s.setPlacement(spaceRef(v, tk), p)
}

// wakeTask wakes a task asleep: a terminal agent resumes its session, with
// first to paste once it is up. It reports whether first went to it.
func (s *Shell) wakeTask(v *wsView, tk *taskView, first string) bool {
	if tk == nil || tk.meta.Placement.Hibernated.IsZero() || s.isRemote() || s.App == nil {
		return false
	}
	s.setHibernated(v, tk, time.Time{})
	if !tk.isTerminal() || tk.term == nil || tk.term.alive() || tk.term.launching || tk.term.rejoining {
		return false
	}
	if hibernateResume != nil {
		hibernateResume(s, v, tk, first)
	} else {
		s.launchTerminal(v, tk, true, false, first)
	}
	return true
}

// hibernateTip is what a sleeping task's mark says on hover, "" for one
// awake.
func hibernateTip(tk *taskView) string {
	if tk == nil || tk.meta.Placement.Hibernated.IsZero() {
		return ""
	}
	return fmt.Sprintf(tx("%s因闲置自动休眠。打开或发消息即恢复"), when(tk.meta.Placement.Hibernated))
}

// stateTip is a task's mark's word on hover: why it sleeps, or its state.
func stateTip(tk *taskView, word string) string {
	if tip := hibernateTip(tk); tip != "" {
		return tip
	}
	return word
}

// keepAwakeItem is the task menu's switch that keeps it from sleeping.
func (s *Shell) keepAwakeItem(m *ui.Menu, v *wsView, tk *taskView) {
	if s.isRemote() || s.App == nil || tk.meta.Source != "" || tk.isTerminal() && tk.meta.Terminal.Program == termsess.Shell {
		return
	}
	on := tk.meta.Placement.KeepAwake
	if m.Item(tx("保持运行（不自动休眠）")).Checked(on).Chosen() {
		p := tk.meta.Placement
		p.KeepAwake = !on
		s.setPlacement(spaceRef(v, tk), p)
	}
}

// hibernateRow is the setting of how long tasks idle before they sleep.
func (s *Shell) hibernateRow(c *ui.Context, pal *palette) {
	if s.isRemote() {
		return
	}
	title := tx("闲置任务自动休眠")
	prefRow(c, pal, title, "", func() {
		minutes := []int{15, 0, 60, 240, app.IdleNever}
		labels := []string{tx("15 分钟"), tx("30 分钟"), tx("1 小时"), tx("4 小时"), tx("从不")}
		cur := s.settings.Chat.HibernateMinutes
		if cur == app.DefaultHibernateMinutes {
			cur = 0
		}
		i := slices.Index(minutes, cur)
		if i < 0 {
			i = len(minutes)
			minutes, labels = append(minutes, cur), append(labels, fmt.Sprintf(tx("%d 分钟"), cur))
		}
		pick := labels[i]
		if ui.Select(c, &pick, labels).Label(title).Width(132).Changed() {
			if i := slices.Index(labels, pick); i >= 0 {
				s.setChatHost(func(o *app.ChatOptions) { o.HibernateMinutes = minutes[i] })
			}
		}
	}).Tooltip(tx("任务这一轮做完、不在前台、也没有排队消息，闲置这么久后自动休眠：终端 Agent 停掉程序，对话任务停掉运行时。打开或发消息时接着原会话恢复。不能恢复会话的终端程序不会休眠；任务菜单里可以让单个任务保持运行。"))
}

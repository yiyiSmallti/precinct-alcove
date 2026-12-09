package shell

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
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
//   - both agents write the folder at once: the old one is stopped first,
//     and its task refuses input from then on;
//   - the new agent trusts a stale summary: the brief carries the folder's
//     git state and asks it to check the folder first;
//   - the shared worktree goes with the old task when that is removed:
//     DeleteTask keeps a worktree another task still names.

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
	case s.isRemote():
		return "-"
	case tk.isTerminal() && tk.meta.Terminal.Program == termsess.Shell:
		return "-"
	case tk.meta.HandedTo != "":
		return "已经切换给别的 Agent 了"
	case tk.meta.HeldBy != "":
		return "正在终端里人工接手"
	case tk.legacy, tk.meta.Source != "":
		// A plugin's task (a bot's) goes on as the plugin drives it.
		return "-"
	}
	return ""
}

// switchMenu fills a menu with the agents tk can be handed over to.
func (s *Shell) switchMenu(mn *ui.Menu, v *wsView, tk *taskView) {
	why := s.switchBlocked(tk)
	if why == "-" {
		return
	}
	mn.Submenu("切换 Agent 继续", func(sm *ui.Menu) {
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
			sm.Item("没有别的可用 Agent").Disabled(true)
		}
		sm.Separator()
		if sm.Item("管理 Agent…").Chosen() {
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
		tk.err = s.destTitle(dest) + " 运行时未就绪。"
		return
	}
	h := agents.Handoff{
		Title: tk.meta.Title,
		From:  s.destTitle(taskAgent(tk)),
		To:    s.destTitle(dest),
		Dir:   taskDir(v, tk),
	}
	if tk.isTerminal() && !termsess.Rich(tk.meta.Terminal.Program) {
		if ts := tk.term; ts != nil && ts.term != nil {
			h.Screen = ts.term.Text()
		} else if ts != nil && ts.hist != nil {
			h.Screen = ts.hist.Text()
		}
	} else {
		h.Entries = append([]*events.Entry(nil), tk.session.Entries...)
	}
	// The old agent stops before the new one starts in its folder.
	if tk.isTerminal() {
		if tk.term != nil && tk.term.term != nil {
			s.hangUp(v, tk)
		}
	} else if tk.session.Running() || tk.starting {
		s.stop(v, tk)
	}
	tk.queued, tk.pendingImmediate = nil, ""
	// Taken now, so that a second click or a message cannot race the brief.
	tk.meta.HandedTo = "-"
	s.saveTask(v, tk)
	from := tk
	go func() {
		h.Git = agents.GitState(context.Background(), h.Dir)
		brief := h.Brief()
		s.post(func() { s.withLocalState(func() { s.startHandedTask(v, from, dest, brief) }) })
	}()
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
		to = s.addTask(v, tasks.Task{ID: "chat-" + newID()[:16], Title: title, Runtime: kind,
			Worktree: from.meta.Worktree, Permission: perm, HandedFrom: from.meta.ID})
		v.current = to.meta.ID
		s.focus(v.ws.ID)
		s.send(v, to, brief)
	}
	if to == nil {
		from.meta.HandedTo = ""
		s.saveTask(v, from)
		return
	}
	from.meta.HandedTo = to.meta.ID
	s.saveTask(v, from)
}

// handedNotes are the bars of a task that was handed over, or took over
// from another.
func (s *Shell) handedNotes(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	if to := tk.meta.HandedTo; to != "" {
		if to == "-" {
			noteBar(c, pal, icTerminal, "正在切换给别的 Agent…", "", nil)
			return
		}
		name := "别的 Agent"
		if nt := v.tasks[to]; nt != nil {
			name = s.destTitle(taskAgent(nt))
		}
		noteBar(c, pal, icTerminal, "这个任务已经切换给 "+name+" 接着做：这里不再接收输入。", "去看", func() {
			s.openTask(v, to)
		})
		return
	}
	if from := tk.meta.HandedFrom; from != "" {
		if ft := v.tasks[from]; ft != nil {
			noteBar(c, pal, icTerminal, "从 "+s.destTitle(taskAgent(ft))+" 接手：第一条消息是交接说明。", "看之前的", func() {
				s.openTask(v, from)
			})
		}
	}
}

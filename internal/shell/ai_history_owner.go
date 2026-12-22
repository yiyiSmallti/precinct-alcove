package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/aivault"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// A session of the history may be one a task of Alcove's works on: the
// user's own claude and codex log there whoever runs them. Two processes
// must not write one session, so before a terminal resumes it
//
//	a terminal session on it is shown (and goes on if it ended);
//	a native executor's task on it is handed over as 在终端里打开 does:
//	not while it works, and held meanwhile (terminal_handover.go).
//
// A task's record names its agent session once its runtime told it; the
// tasks of the same folder that do not say yet are asked first.

// historyShown reports whether the history leaves a session out because
// task t shows the same conversation. A terminal session whose program
// never started, or one Alcove cannot read, shows nothing of it.
func historyShown(t tasks.Task) (agent, id string) {
	term := t.Terminal
	if term == nil {
		return programOfKind(t.RuntimeKind()), t.AgentSession
	}
	if term.View == viewACP {
		return term.Program, term.AgentSession // has an id once it connected
	}
	if !termsess.Rich(term.Program) || neverRan(term) || term.Program == termsess.Codex && term.Transcript == "" {
		return "", ""
	}
	return term.Program, term.AgentSession
}

// neverRan reports whether the session's program never started: one that
// did left when it ended.
func neverRan(t *tasks.Terminal) bool { return t.Exited && t.EndedAt.IsZero() }

// noteAgentSession keeps the agent session a native executor works on for
// task k.
func (s *Shell) noteAgentSession(v *wsView, k *taskView, id string) {
	if id == "" || k.meta.AgentSession == id {
		return
	}
	k.meta.AgentSession = id
	s.saveTask(v, k)
}

// nativeClaim is a task that may be working on a session of the history.
type nativeClaim struct {
	v     *wsView
	k     *taskView
	ws    string
	meta  tasks.Task
	title string
	proc  string // its runtime's process, when one runs
	busy  bool
	layer bool // runs in a session layer: not started only to ask
	sure  bool // its record names the session
	same  bool // the session holds what the user said to the task
}

func (s *Shell) nativeClaimOf(v *wsView, k *taskView) nativeClaim {
	return nativeClaim{v: v, k: k, ws: v.ws.ID, meta: k.meta, title: taskTitle(k), proc: k.runtimeID,
		busy:  k.session.Running() || k.starting || k.stopping,
		layer: k.meta.Worktree == nil && s.App.LayerStatus(v.ws.ID, k.meta.ID).Layer != nil}
}

// sameTalk reports whether the user said in row, in order, what they said
// in task k, as far as row goes.
func sameTalk(row aivault.Session, k *taskView) bool {
	var said []string
	for _, m := range row.Messages {
		if m.User {
			said = append(said, m.Text)
		}
	}
	at, found := 0, false
	for _, e := range k.session.Entries {
		text := strings.TrimSpace(e.Text)
		if e.Kind != events.User || text == "" {
			continue
		}
		next := at
		for next < len(said) && !strings.Contains(said[next], text) {
			next++
		}
		if next == len(said) {
			return found && at == len(said) // the log was read before this turn
		}
		at, found = next+1, true
	}
	return found
}

// nativeClaims lists the tasks that may hold row's session, the likeliest
// first (UI thread).
func (s *Shell) nativeClaims(row aivault.Session) []nativeClaim {
	if nativeKind(row.Agent) == "" {
		return nil
	}
	real := func(dir string) string {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			dir = r
		}
		return filepath.Clean(dir)
	}
	where := real(row.Dir)
	inside := func(dir string) bool {
		rel, err := filepath.Rel(real(dir), where)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	var out []nativeClaim
	for ws, items := range s.index {
		for _, item := range items {
			if programOfKind(item.RuntimeKind()) != row.Agent {
				continue
			}
			// A session last written before the task existed is none of its.
			if item.AgentSession != row.ID && row.Updated.Before(item.CreatedAt.Add(-time.Minute)) {
				continue
			}
			v := s.view(ws)
			if v == nil || v.tasks[item.ID] == nil {
				continue
			}
			c := s.nativeClaimOf(v, v.tasks[item.ID])
			c.sure = c.meta.AgentSession == row.ID
			c.same = sameTalk(row, c.k)
			if !c.sure && !c.same {
				if c.meta.AgentSession != "" || len(c.k.session.Entries) == 0 && !c.busy {
					continue
				}
				dir := taskDir(v, c.k)
				if c.layer {
					dir = s.App.LayerStatus(ws, item.ID).Layer.Mount
				}
				if row.Dir != "" && !inside(dir) {
					continue
				}
			}
			out = append(out, c)
		}
	}
	rank := func(c nativeClaim) int {
		switch {
		case c.sure:
			return 0
		case c.same:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out, func(a, b nativeClaim) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return b.meta.UpdatedAt.Compare(a.meta.UpdatedAt)
	})
	return out
}

// nativeOwner finds the task that holds agent session id among claims,
// asking their runtimes. It fails when that cannot be told and the session
// may well be a task's.
func (s *Shell) nativeOwner(ctx context.Context, claims []nativeClaim, id string) (*nativeClaim, error) {
	var unsure error
	failed := map[string]error{} // a runtime that does not start is tried once
	for i := range claims {
		c := &claims[i]
		if c.sure || c.busy && c.same {
			return c, nil
		}
		if c.busy {
			unsure = errors.New("同一项目里的本机任务「" + c.title + "」正在执行，还不能确认它用的是不是这个会话，请等这一轮结束再恢复")
			continue
		}
		p := s.App.Runtimes.ByID(c.proc)
		var err error
		if p == nil && !c.layer {
			key := c.ws
			if c.meta.Worktree != nil {
				key += "\x00" + c.meta.Worktree.Path
			}
			if err = failed[key]; err == nil {
				if p, err = s.openTaskProcess(ctx, c.ws, &c.meta); err != nil {
					failed[key] = err
				}
			}
		}
		agent := ""
		if p != nil && err == nil {
			agent, err = p.ResumeAgent(ctx, c.meta.ID, "")
		}
		if agent != "" {
			s.post(func() { s.withLocalState(func() { s.noteAgentSession(c.v, c.k, agent) }) })
			if agent == id {
				return c, nil
			}
			continue
		}
		if c.same && c.layer {
			return c, nil // openInTerminal says why it cannot
		}
		if c.same {
			unsure = errors.New("本机任务「" + c.title + "」的对话与此会话相同，而执行者没有说明会话编号，请在该任务里继续")
		}
	}
	return nil, unsure
}

// learnAgentSessions asks the runtimes that run now for the agent sessions
// of their idle tasks, so that the history leaves those out. It starts
// none.
func (s *Shell) learnAgentSessions(ctx context.Context) {
	var ask []nativeClaim
	s.now(func() {
		s.withLocalState(func() {
			for _, v := range s.views {
				for _, k := range v.tasks {
					if programOfKind(k.meta.RuntimeKind()) == "" || k.meta.AgentSession != "" || k.meta.HeldBy != "" || k.runtimeID == "" {
						continue
					}
					if c := s.nativeClaimOf(v, k); !c.busy {
						ask = append(ask, c)
					}
				}
			}
		})
	})
	for _, c := range ask {
		p := s.App.Runtimes.ByID(c.proc)
		if p == nil {
			continue
		}
		if agent, err := p.ResumeAgent(ctx, c.meta.ID, ""); err == nil && agent != "" {
			s.now(func() { s.withLocalState(func() { s.noteAgentSession(c.v, c.k, agent) }) })
		}
	}
}

// openOwned goes on with row in the task of Alcove's that has it, and
// reports whether one does (UI thread).
func (s *Shell) openOwned(row aivault.Session, view string) bool {
	if !termsess.Rich(row.Agent) {
		view = viewTerminal
	}
	for ws, items := range s.index {
		for _, item := range items {
			if item.Terminal == nil || item.Terminal.Program != row.Agent || item.Terminal.AgentSession != row.ID {
				continue
			}
			v := s.view(ws)
			if v == nil || v.tasks[item.ID] == nil {
				s.history.problem = tx("会话已在 Alcove 的其他任务中打开")
				return true
			}
			tk := v.tasks[item.ID]
			running := tk.term.alive() || tk.term != nil && tk.term.launching
			if k := s.linkedTask(v, tk); k != nil && !running {
				s.takeNative(v, k, view) // it went on as a task
				return true
			}
			s.openTask(v, item.ID)
			if !tk.isACP() { // an ACP session has no other view
				s.setTermView(v, tk, view)
			}
			if !running && tk.term != nil && tk.meta.HandedTo == "" {
				s.launchTerminal(v, tk, true, false, "")
			}
			return true
		}
	}
	for ws, items := range s.index {
		for _, item := range items {
			if item.AgentSession != row.ID || programOfKind(item.RuntimeKind()) != row.Agent {
				continue
			}
			if v := s.view(ws); v != nil && v.tasks[item.ID] != nil {
				s.takeNative(v, v.tasks[item.ID], view)
				return true
			}
			s.history.problem = tx("会话已在 Alcove 的其他任务中打开")
			return true
		}
	}
	return false
}

// takeNative opens native executor's task k in a terminal, by the handover
// that keeps the two from working on the session at once (UI thread).
func (s *Shell) takeNative(v *wsView, k *taskView, view string) {
	h := &s.history
	name := taskTitle(k)
	if by := k.meta.HeldBy; by != "" {
		t := v.tasks[by]
		if t == nil || t.meta.Terminal == nil {
			h.problem = fmt.Sprintf(tx("本机任务「%s」正在交接这个会话，请稍候"), name)
			return
		}
		s.openTask(v, by)
		s.setTermView(v, t, view)
		return
	}
	switch why := s.handoverBlocked(v, k); why {
	case "":
	case "-":
		h.problem = fmt.Sprintf(tx("本机任务「%s」的会话已交给其他执行者，请在接手的任务里继续"), name)
		return
	default:
		h.problem = fmt.Sprintf(tx("本机任务「%s」正在使用这个会话：%s"), name, tx(why))
		return
	}
	s.openInTerminal(v, k, view)
	if !k.starting {
		h.problem = k.err // refused at once
		return
	}
	s.openTask(v, k.meta.ID) // what comes of it is told there
}

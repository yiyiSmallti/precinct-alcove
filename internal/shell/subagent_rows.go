package shell

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A task's subagents in the sidebar: indented rows under the task's own
// while they work, each with what it was sent to do, how it is doing and
// how long it has run. They come from the subagent entries the task's
// conversation already holds (subagents), so a task whose transcript
// names none, as a terminal running Codex, has no rows.

// agentLinger is how long a finished subagent's row stays under a task
// still at work before it folds away.
const agentLinger = 30 * time.Second

// agentClock is when the window saw a subagent start and end. The entries
// carry no times: the window takes them as it sees them. A subagent first
// seen already over (a saved conversation) has no start.
type agentClock struct {
	start, end time.Time
}

// sideAgents is a task's subagent rows' state in the sidebar.
type sideAgents struct {
	clocks map[string]*agentClock // by subagent id (events.Entry.Agent)
	// folded is the user's choice to fold the rows under the task's.
	folded   bool
	stopping map[string]bool
}

// sideAgent is one subagent row.
type sideAgent struct {
	e   *events.Entry
	st  taskStatus
	ran time.Duration // how long it has run, or ran; 0 when not known
}

// observe notes the start and end of each subagent as of now.
func (sa *sideAgents) observe(agents []*events.Entry, now time.Time) {
	if sa.clocks == nil {
		sa.clocks = map[string]*agentClock{}
	}
	for _, e := range agents {
		ck := sa.clocks[e.Agent]
		if ck == nil {
			ck = &agentClock{}
			sa.clocks[e.Agent] = ck
			if e.AgentStatus == "running" {
				ck.start = now
			}
		}
		if e.AgentStatus != "running" && ck.end.IsZero() {
			ck.end = now
		}
	}
}

// rows are the subagents shown under a task, in launch order: those at
// work, and those the window saw finish less than agentLinger ago while
// the task's turn still goes on. next is when the list changes on its own
// (a finished row folding away); zero when it does not.
func (sa *sideAgents) rows(agents []*events.Entry, state func(*events.Entry) (mark, string), parentBusy bool, now time.Time) (out []sideAgent, next time.Time) {
	for _, e := range agents {
		ck := sa.clocks[e.Agent]
		if ck == nil {
			continue
		}
		var st taskStatus
		st.mark, st.word = state(e)
		row := sideAgent{e: e, st: st}
		if e.AgentStatus == "running" {
			if !ck.start.IsZero() {
				row.ran = now.Sub(ck.start)
			}
			out = append(out, row)
			continue
		}
		if ck.start.IsZero() || !parentBusy {
			continue
		}
		gone := ck.end.Add(agentLinger)
		if !now.Before(gone) {
			continue
		}
		row.ran = ck.end.Sub(ck.start)
		out = append(out, row)
		if next.IsZero() || gone.Before(next) {
			next = gone
		}
	}
	return out, next
}

// sideAgentRows are the rows under tk as the sidebar shows them now, and
// has the window draw again when one of them changes with time alone.
func (s *Shell) sideAgentRows(c *ui.Context, v *wsView, tk *taskView, parent taskStatus) []sideAgent {
	agents := subagents(tk)
	if len(agents) == 0 {
		return nil
	}
	now := s.nowT()
	tk.sideAgents.observe(agents, now)
	busy := parent.mark == markRun || parent.mark == markWait
	rows, next := tk.sideAgents.rows(agents, v.subagentState, busy, now)
	for _, r := range rows {
		if r.e.AgentStatus == "running" && r.ran > 0 {
			// The time it has run counts on in seconds, then minutes.
			if r.ran < time.Minute {
				c.After(time.Second - r.ran%time.Second)
			} else {
				c.After(time.Minute - r.ran%time.Minute)
			}
			break
		}
	}
	if !next.IsZero() {
		c.After(next.Sub(now))
	}
	return rows
}

// canStopSubagent reports whether a subagent of tk can be stopped by
// itself, the rest of the task going on. Index runs each subagent in a
// session of its own that session.cancel stops alone; other executors
// (dsh, plugin runtimes, the terminal's programs) stop only the whole task,
// so no row of theirs offers it.
func (s *Shell) canStopSubagent(tk *taskView, e *events.Entry) bool {
	return e.AgentStatus == "running" && e.Agent != "" && !s.isRemote() && !tk.isTerminal() && tk.term == nil &&
		tk.meta.RuntimeKind() == alrt.KindIndex
}

// cancelSubagent stops subagent sid in runtime rt; tests replace it.
var cancelSubagent = func(s *Shell, ctx context.Context, rt, sid string) error {
	return s.App.CancelSession(ctx, rt, sid)
}

func (s *Shell) stopSubagent(v *wsView, tk *taskView, e *events.Entry) {
	if tk.sideAgents.stopping == nil {
		tk.sideAgents.stopping = map[string]bool{}
	}
	id := e.Agent
	if tk.sideAgents.stopping[id] {
		return
	}
	tk.sideAgents.stopping[id] = true
	rt := tk.runtimeID
	if rt == "" {
		rt = v.runtimeID
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		err := cancelSubagent(s, ctx, rt, id)
		cancel()
		s.post(func() {
			delete(tk.sideAgents.stopping, id)
			if err != nil {
				s.notice = tx("子代理停不下来：") + describe(err)
			}
		})
	}()
}

// revealSubagent opens tk at the subagent's group in its conversation,
// the group and the subagent's step unfolded (agentGroup, subagentRow).
func (s *Shell) revealSubagent(v *wsView, tk *taskView, e *events.Entry) {
	s.openTask(v, tk.meta.ID)
	if tk.term != nil && tk.isTerminal() && termView(tk) == viewTerminal {
		// The group is in the conversation view, not on the screen.
		tk.meta.Terminal.View = viewConversation
		s.saveTask(v, tk)
	}
	tk.overview.show("", false)
	tk.agentReveal = e.Key
}

// sideAgentToggle folds or unfolds the subagent rows under a task's row,
// at the end of that row; nothing when there are none.
func (s *Shell) sideAgentToggle(c *ui.Context, pal *palette, tk *taskView, rows []sideAgent) {
	if len(rows) == 0 {
		return
	}
	folded := tk.sideAgents.folded
	label := tx("收起子代理")
	if folded {
		label = txn("展开 %d 个子代理", len(rows))
	}
	b := ui.Row(c).Key("side-agents").Height(20).Padding(0, 4).Gap(4).AlignItems(ui.Center).Radius(radS).
		Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(label).Shrink(0)
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Icon(c, icBranch).Size(12, 12).TextColor(pal.subtle)
		ui.Text(c, fmt.Sprint(len(rows))).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle)
		arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle)
		target := float32(0)
		if folded {
			target = -90
		}
		arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
	})
	if b.Clicked() {
		tk.sideAgents.folded = !folded
	}
}

// sideAgentList draws the rows under a task's row, indent being where the
// task's title starts.
func (s *Shell) sideAgentList(c *ui.Context, pal *palette, v *wsView, tk *taskView, rows []sideAgent, indent float32) {
	if len(rows) == 0 || tk.sideAgents.folded {
		return
	}
	for _, r := range rows {
		s.sideAgentRow(c, pal, v, tk, r, indent)
	}
}

func (s *Shell) sideAgentRow(c *ui.Context, pal *palette, v *wsView, tk *taskView, r sideAgent, indent float32) {
	e := r.e
	title := agentTitle(*e)
	label := tx("子代理 · ") + title
	row := ui.Row(c).Key("side-agent:"+v.ws.ID+tk.meta.ID+"/"+e.Agent).Height(28).Padding(0, 8, 0, indent+16).Gap(8).
		AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(title).Transition(fade)
	s.sideRowSeen(row)
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		ui.Icon(c, icBranch).Size(12, 12).TextColor(pal.subtle).Shrink(0)
		ui.Text(c, title).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if r.ran > 0 {
			ui.Text(c, tookWords(r.ran)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
		}
		if s.canStopSubagent(tk, e) {
			stop := smallIconButton(c, pal, icStop, tx("停止这个子代理")).Key("stop")
			if tk.sideAgents.stopping[e.Agent] {
				stop.Disabled(true)
			}
			if stop.Clicked() {
				s.stopSubagent(v, tk, e)
			}
		}
		stateMarkTip(c, pal, r.st.mark, tx(r.st.word))
	})
	if row.Clicked() {
		s.revealSubagent(v, tk, e)
	}
}

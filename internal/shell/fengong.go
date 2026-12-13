package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The 分工 panel of the right column: the subagents the task's executor
// started, one card each, hung under the executor that started them. A
// task that started none has no panel. The pull request and the changes
// are panels of their own beside it.

// subagents are the calls that started a subagent, in the order they came.
func subagents(tk *taskView) []*events.Entry {
	var out []*events.Entry
	for _, e := range tk.session.Entries {
		if e.Agent != "" {
			out = append(out, e)
		}
	}
	return out
}

// subagentWait is what a subagent waits on the user for, "" when it waits on
// nothing: its own session's approval or question.
func (v *wsView) subagentWait(id string) string {
	return v.asks(id)
}

// agentWait is what a task's subagents wait on the user for, "" when none of
// them does: the task itself may be at work still.
func (v *wsView) agentWait(t *taskView) string {
	for _, e := range subagents(t) {
		if w := v.asks(e.Agent); w != "" {
			return w
		}
	}
	return ""
}

// subagentState is how a subagent is doing, in the window's one vocabulary
// of state: a subagent whose own session asks the user waits with the task.
func (v *wsView) subagentState(e *events.Entry) (mark, string) {
	if w := v.subagentWait(e.Agent); w != "" {
		return markWait, w
	}
	switch e.AgentStatus {
	case "running":
		return markRun, wordRunning
	case "ok":
		return markDone, wordDone
	case "stopped":
		return markStop, wordStopped
	}
	return markFail, wordFailed
}

// agentPrompt is the task a subagent was given, as far as the call's
// arguments are written.
func agentPrompt(e *events.Entry) string {
	if p := jsonString(e.Args, "prompt"); p != "" {
		return p
	}
	return partialStrings(e.Args)["prompt"]
}

// agentTask is the task a subagent was given in one line: its prompt's first
// line, else the description the call carried.
func agentTask(e events.Entry) string {
	for _, line := range strings.Split(agentPrompt(&e), "\n") {
		if l := oneLine(line); l != "" {
			return l
		}
	}
	if d := jsonString(e.Args, "description"); d != "" {
		return oneLine(d)
	}
	return oneLine(toolSummary(e.Args))
}

// where is where a subagent runs: the task's device, and the model its
// executor runs with, as the composer's model picker names it. An org's
// workspace runs with what the org gives it: the personal default is not its
// own, and is not named here.
func (s *Shell) where(v *wsView) string {
	var parts []string
	if d := s.taskDevice(); d != "" {
		parts = append(parts, d)
	}
	if v == nil || v.ws.OwnerName() == workspace.Personal {
		if m := s.taskModel(); m != "" {
			parts = append(parts, m)
		}
	}
	return strings.Join(parts, " · ")
}

// taskDevice is the device a task runs on: this computer's, or the paired
// device the window mirrors.
func (s *Shell) taskDevice() string {
	if s.isRemote() {
		return s.remote.activeName
	}
	return s.localDeviceName()
}

// taskModel is the model a task's executor runs with, from the same place
// the composer's model picker takes it: the default service's model, "" when
// the window knows of none.
func (s *Shell) taskModel() string {
	if def := s.defaultCred(); def != nil {
		return credentials.ModelOf(*def)
	}
	return ""
}

// elapsedWords is how long a task has been at it: 42 秒, 12 分钟, 1 小时 4 分.
func elapsedWords(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	if m == 0 {
		return fmt.Sprintf("%d 小时", h)
	}
	return fmt.Sprintf("%d 小时 %d 分", h, m)
}

// taskElapsed is how long a task took, or has been going: to its last
// update once it is over, to now while it still runs.
func taskElapsed(tk *taskView) time.Duration {
	if tk.meta.CreatedAt.IsZero() {
		return 0
	}
	end := time.Now()
	if !tk.session.Running() && !tk.meta.UpdatedAt.IsZero() {
		end = tk.meta.UpdatedAt
	}
	return end.Sub(tk.meta.CreatedAt)
}

// fengongHead is the panel's head: what the subagents are doing, counted
// and barred.
func (s *Shell) fengongHead(c *ui.Context, pal *palette, v *wsView, agents []*events.Entry) {
	states := make([]mark, len(agents))
	run, wait, done := 0, 0, 0
	for i, e := range agents {
		m, _ := v.subagentState(e)
		states[i] = m
		switch m {
		case markRun:
			run++
		case markWait:
			wait++
		case markDone:
			done++
		}
	}
	ui.Column(c).Padding(12, 16, 8).Gap(8).Shrink(0).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "分工").FontSize(13).FontWeight(600)
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("%d 在跑 · %d 等你 · %d 完成", run, wait, done)).
				FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").SingleLine()
		})
		ui.Row(c).Gap(2).Height(5).Children(func() {
			for _, m := range states {
				// design-value: 胶囊: 半径是高度的一半
				ui.Box(c).Height(5).Radius(2.5).Grow(1).Background(fengongInk(c, pal, m))
			}
		})
	})
}

// fengongInk is a segment of the rail's bar: the state's color, quiet while
// the subagent rests.
func fengongInk(c *ui.Context, pal *palette, m mark) ui.Color {
	if m == markRest || m == markStop {
		return pal.hairline
	}
	return markColor(c, pal, m)
}

// fengongRoot is the executor that started the subagents: who it is, how
// long the task has taken, and how the task as a whole is going.
func (s *Shell) fengongRoot(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	card := cardBox(c, pal, cardPlain).Key("fg-root").Gap(2).Padding(12, 12)
	card.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if id := s.localAgent(tk); id != "" {
				agentMark(c, id, 22)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, s.executorName(tk)).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…")
				ui.Text(c, "已用 "+elapsedWords(taskElapsed(tk))).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").SingleLine()
			})
			if st, ok := s.statusOf(v, tk); ok {
				word := st.word
				if st.mark == markWait {
					// The task's row in the sidebar already says 等你确认: the
					// rail says the same wait another way.
					word = "在等你"
				}
				statusTag(c, pal, st.mark, word)
			}
		})
	})
}

// fengongKids hangs each subagent's card under the root, a branch of the
// rail's line each: down from the executor, a rounded turn into the card,
// and on to the card below; the last card's line stops at its turn.
func (s *Shell) fengongKids(c *ui.Context, pal *palette, v *wsView, tk *taskView, agents []*events.Entry) {
	line := threadColor(c, pal)
	ui.Column(c).Children(func() {
		for i, e := range agents {
			last := i == len(agents)-1
			ui.Row(c).Key("fg-kid:" + e.Key).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Width(fengongElbow).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
					fengongBranch(p, r, last, line)
				})
				ui.Column(c).Grow(1).MinWidth(0).Padding(8, 0, 8, 0).Children(func() {
					s.fengongCard(c, pal, v, tk, e)
				})
			})
		}
	})
}

// The room a card's branch of the rail takes beside it (the line down and
// the turn into the card), and how wide that turn rounds off.
const (
	fengongElbow float32 = 26
	fengongTurn  float32 = 7
)

// fengongBranch paints one card's branch of the rail: the line down from the
// executor, or from the card above, a rounded turn into the card's title,
// and — for a card with another below it — the line on to that one. The
// last card's line ends at its turn.
func fengongBranch(p *ui.Painter, r ui.Rect, last bool, col ui.Color) {
	x, turn := r.X+11, fengongTurn
	elbow := r.Y + 29
	branch := (&ui.Path{}).MoveTo(x, r.Y)
	if last {
		branch.LineTo(x, elbow-turn).QuadTo(x, elbow, x+turn, elbow).LineTo(x+fengongElbow, elbow)
	} else {
		branch.LineTo(x, r.Y+r.H).MoveTo(x, elbow).LineTo(x+fengongElbow, elbow)
	}
	p.StrokePath(branch, 1, col)
}

// fengongCard is one subagent on the rail: the task it was given, how it is
// doing, the step it is on, and where it runs. A click opens the task it was
// given in full, and its answer, under it.
func (s *Shell) fengongCard(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry) {
	t := c.Theme()
	open := tk.fengong[e.Key]
	m, word := v.subagentState(e)
	card := cardBox(c, pal, cardClick).Key("fg:"+e.Key).Gap(4).Padding(8, 12).Label(agentTask(*e))
	card.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, agentTask(*e)).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			statusTag(c, pal, m, word)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if e.AgentSteps > 0 {
				ui.Text(c, fmt.Sprintf("第 %d 步", e.AgentSteps)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
			}
			ui.Text(c, agentDoing(*e)).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		if where := s.where(v); where != "" {
			ui.Text(c, where).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		}
		if open {
			ui.Box(c).Height(1).Background(pal.hairline).Margin(2, 0)
			s.agentDetail(c, pal, e)
		}
	})
	if card.Clicked() {
		if tk.fengong == nil {
			tk.fengong = map[string]bool{}
		}
		tk.fengong[e.Key] = !open
	}
	if tk.fengongReveal == e.Key {
		card.ScrollIntoView()
		tk.fengongReveal = ""
	}
}

// fengongOpen opens a subagent's card on the rail, or closes it, and brings
// it into view.
func (s *Shell) fengongOpen(c *ui.Context, v *wsView, tk *taskView, key string) {
	if tk.fengong == nil {
		tk.fengong = map[string]bool{}
	}
	if tk.fengong[key] {
		tk.fengong[key] = false
		return
	}
	s.fengongShow(c, v, tk, key)
}

// fengongShow opens a subagent's card in the 分工 panel, whatever it was,
// and brings it into view: the way to it from a request the subagent makes.
func (s *Shell) fengongShow(c *ui.Context, v *wsView, tk *taskView, key string) {
	if tk.fengong == nil {
		tk.fengong = map[string]bool{}
	}
	tk.fengong[key] = true
	tk.fengongReveal = key
}

// agentSource is a request's provenance when a subagent made it: the task
// that subagent was given, as the rail's card reads, and a click that opens
// the card there. It draws nothing for a task's own request.
func (s *Shell) agentSource(c *ui.Context, pal *palette, v *wsView, sid string) {
	tk, agent, ok := v.owner(sid)
	if !ok || agent == nil {
		return
	}
	t := c.Theme()
	label := "子代理 · " + agentTask(*agent)
	row := ui.Row(c).Key("from:" + agent.Key).Gap(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label).Shrink(0)
	row.Children(func() {
		ui.Icon(c, icBranch).Size(12, 12).TextColor(t.TextMuted)
		ui.Text(c, label).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
	if row.Clicked() {
		s.openTask(v, tk.meta.ID)
		s.fengongShow(c, v, tk, agent.Key)
	}
}

// agentDetail is what a subagent was given and what it answered: the task's
// full prompt and its reply, on the conversation's step and on the rail.
func (s *Shell) agentDetail(c *ui.Context, pal *palette, e *events.Entry) {
	label := func(text string) {
		ui.Text(c, text).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
	}
	if p := agentPrompt(e); p != "" {
		label("交给子代理的任务")
		codeBox(c, pal, clip(p, 4000), false)
	}
	if e.AgentResult != "" {
		label("子代理的回答")
		well(c, pal).Padding(8, 12).Children(func() {
			markdown.View(c, clip(e.AgentResult, 4000), pal.md)
		})
	}
}

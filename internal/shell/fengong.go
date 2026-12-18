package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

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

// subagentState is how a subagent is doing, in the window's one vocabulary
// of state: a subagent whose own session asks the user waits with the task.
func (v *wsView) subagentState(e *events.Entry) (mark, string) {
	if v.asks(e.Agent) {
		return markWait, wordWaits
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
	if d := oneLine(jsonString(e.Args, "description")); d != "" {
		return d
	}
	return tx("子代理")
}

// agentSource links an approval or question to its row in the conversation.
func (s *Shell) agentSource(c *ui.Context, pal *palette, v *wsView, sid string) {
	tk, agent, ok := v.owner(sid)
	if !ok || agent == nil {
		return
	}
	t := c.Theme()
	label := tx("子代理 · ") + agentTask(*agent)
	row := ui.Row(c).Key("from:" + agent.Key).Height(hitMin).Gap(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label).Shrink(0)
	row.Children(func() {
		ui.Icon(c, icBranch).Size(12, 12).TextColor(t.TextMuted)
		ui.Text(c, label).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
	if row.Clicked() {
		s.openTask(v, tk.meta.ID)
		tk.overview.show("", false)
		tk.agentReveal = agent.Key
	}
}

// agentTitle favors a short description, keeping the full prompt for details.
func agentTitle(e events.Entry) string {
	if d := oneLine(jsonString(e.Args, "description")); d != "" {
		return d
	}
	return agentTask(e)
}

func agentGroupKey(agents []*events.Entry) string { return "agents:" + agents[0].Key }

// agentSummary lists only states that occur, with waits and failures first.
func agentSummary(states []taskStatus) (string, bool) {
	var counts [markStop + 1]int
	for _, st := range states {
		counts[st.mark]++
	}
	var parts []string
	for _, st := range []taskStatus{
		{markWait, wordWaits}, {markFail, wordFailed}, {markRun, wordRunning},
		{markStop, wordStopped}, {markDone, wordDone},
	} {
		if n := counts[st.mark]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", tx(st.word), n))
		}
	}
	return strings.Join(parts, " · "), counts[markWait]+counts[markFail]+counts[markRun] > 0
}

func agentArrow(c *ui.Context, pal *palette, open bool) {
	arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle).Shrink(0)
	target := float32(-90)
	if open {
		target = 0
	}
	arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
}

// agentGroup stays in launch order as progress arrives. The default fold
// follows the children, even when the parent's turn has already ended.
func (s *Shell) agentGroup(c *ui.Context, pal *palette, v *wsView, tk *taskView, agents []*events.Entry) {
	key := agentGroupKey(agents)
	states := make([]taskStatus, len(agents))
	for i, e := range agents {
		states[i].mark, states[i].word = v.subagentState(e)
		if tk.agentReveal == e.Key {
			tk.open[key], tk.open["step:"+e.Key] = true, true
		}
	}
	summary, active := agentSummary(states)
	open, seen := tk.open[key]
	if !seen {
		// The wide overview already lists every child. Keep a compact
		// summary in the turn until the user asks for more.
		open = active && !s.overviewDocked(c, v, &tk.overview)
	}
	title := txn("交给 %d 个子代理", len(agents))
	if !open && len(agents) == 1 {
		title = tx("子代理 · ") + agentTitle(*agents[0])
	}
	cardBox(c, pal, cardPlain).Key(key).Padding(4).Children(func() {
		head := ui.Row(c).Gap(8).Padding(8).Radius(radM).AlignItems(ui.Center).Wrap().
			Label(title).Cursor(ui.CursorPointer).Focusable().Transition(fade)
		if head.Hovered() {
			head.Background(pal.hover)
		}
		head.Children(func() {
			agentArrow(c, pal, open)
			ui.Icon(c, icBranch).Size(14, 14).TextColor(pal.subtle).Shrink(0)
			ui.Text(c, title).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(title)
			ui.Spacer(c)
			ui.Text(c, summary).FontSize(12).FontFeatures("tnum").TextColor(c.Theme().TextMuted)
		})
		if head.Clicked() {
			open = !open
			tk.open[key] = open
			head.ScrollIntoView()
		}
		if open {
			for i, e := range agents {
				ui.Box(c).Height(1).Margin(0, 8).Background(pal.hairline)
				s.subagentRow(c, pal, tk, key, e, states[i])
			}
		}
	})
}

// agentActivity shows the latest step or a short preview of the result.
// A waiting child must not claim its last tool is still running.
func agentActivity(e *events.Entry, st taskStatus) string {
	var parts []string
	if e.AgentSteps > 0 {
		parts = append(parts, txn("%d 步", e.AgentSteps))
	}
	if st.mark == markRun && e.AgentTool != "" {
		what := shortHomePaths(toolSummary(e.AgentArgs))
		if strings.HasPrefix(what, "{") {
			what = ""
		}
		// Only the latest call is reported, not when it finished.
		parts = append(parts, strings.TrimSpace(toolVerb(e.AgentTool)+" "+what))
	} else if text := strings.TrimSpace(e.AgentResult); text != "" {
		line, _, _ := strings.Cut(text, "\n")
		if preview := oneLine(strings.TrimLeft(line, "# ")); preview != "" {
			parts = append(parts, preview)
		}
	}
	return strings.Join(parts, " · ")
}

func (s *Shell) subagentRow(c *ui.Context, pal *palette, tk *taskView, group string, e *events.Entry, st taskStatus) {
	key := "step:" + e.Key
	open := tk.open[key]
	title := agentTitle(*e)
	row := ui.Row(c).Key(key).Gap(8).Padding(8).Radius(radM).AlignItems(ui.Center).
		Label(title).Cursor(ui.CursorPointer).Focusable().Transition(fade)
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		agentArrow(c, pal, open)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Tooltip(title)
			if activity := agentActivity(e, st); activity != "" {
				ui.Text(c, activity).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").Tooltip(activity)
			}
		})
		// A quiet mark and word: a subagent's state is a detail of the task
		// it serves, not a capsule louder than the task's own.
		status(c, pal, st.mark, tx(st.word))
	})
	if row.Clicked() {
		open = !open
		tk.open[group], tk.open[key] = true, open
		row.ScrollIntoView()
	}
	if tk.agentReveal == e.Key {
		row.ScrollIntoView()
		tk.agentReveal = ""
	}
	if open {
		ui.Column(c).Key("detail:"+e.Key).Padding(0, 8, 8, 28).Gap(8).Children(func() {
			railLink(c, pal, tx("查看子代理"), false, func() { tk.overview.show(e.Agent, false) })
			s.agentDetail(c, pal, tk, e, st)
		})
	}
}

func (s *Shell) agentDetail(c *ui.Context, pal *palette, tk *taskView, e *events.Entry, st taskStatus) {
	const previewBytes = 600
	section := func(name, text string, md bool) {
		key := name + ":" + e.Key
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, name).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
			if len(text) > previewBytes {
				label := tx("展开全文")
				if tk.open[key] {
					label = tx("收起全文")
				}
				button := smallButton(c, btnSecondary, label).Key(key)
				if button.Clicked() {
					tk.open[key] = !tk.open[key]
					button.ScrollIntoView()
				}
			}
		})
		if !tk.open[key] {
			text = clip(text, previewBytes)
		}
		if md {
			well(c, pal).Padding(8, 12).Children(func() { markdown.View(c, text, pal.md) })
		} else {
			codeBox(c, pal, text, false)
		}
	}
	p := strings.TrimSpace(agentPrompt(e))
	if p == "" {
		p = agentTitle(*e)
	}
	section(tx("交给子代理的任务"), p, false)
	if result := strings.TrimSpace(e.AgentResult); result != "" {
		label := tx("子代理的回答")
		if st.mark == markFail {
			label = tx("出错信息")
		}
		section(label, result, true)
	}
}

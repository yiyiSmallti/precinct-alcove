package shell

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Counts describe observed calls, not an estimate of how much work remains.
type activityPart struct {
	name  string
	count int
	color ui.Color
}

// activityBar is the parts in one bar, a click on a part filtering by it.
// legend adds a chip per part under the bar, for a bar whose counts are
// not said elsewhere.
func activityBar(c *ui.Context, pal *palette, parts []activityPart, selected *string, legend bool) {
	toggle := func(p activityPart) {
		if *selected == p.name {
			*selected = ""
		} else {
			*selected = p.name
		}
	}
	ui.Row(c).Height(8).Gap(2).Radius(radS).Clip().Children(func() {
		for _, p := range parts {
			if p.count > 0 {
				if ui.Box(c).Height(8).Basis(0).Grow(float32(p.count)).Background(p.color).Cursor(ui.CursorPointer).Focusable().Label(tx("筛选") + tx(p.name)).Tooltip(fmt.Sprintf("%s %d", tx(p.name), p.count)).Clicked() {
					toggle(p)
				}
			}
		}
	})
	if !legend {
		return
	}
	ui.Row(c).Wrap().Gap(4).Padding(4, 0).Children(func() {
		for _, p := range parts {
			if p.count == 0 {
				continue
			}
			b := ui.Row(c).Key(p.name).AlignItems(ui.Center).Gap(4).Padding(4, 8).Radius(radM).Label(tx("筛选") + tx(p.name)).Focusable().Cursor(ui.CursorPointer)
			if *selected == p.name {
				b.Background(p.color.Alpha(.15))
			} else if b.Hovered() {
				b.Background(pal.hover)
			} else {
				b.Background(pal.code)
			}
			b.Children(func() {
				ui.Box(c).Size(8, 8).Radius(radS).Background(p.color)
				ui.Text(c, fmt.Sprintf("%s %d", tx(p.name), p.count)).FontSize(12).TextColor(c.Theme().TextMuted).FontFeatures("tnum")
			})
			if b.Clicked() {
				toggle(p)
			}
		}
	})
}

type turnActivity struct{ done, running, failed, stopped, agents, childSteps int }

func (tk *taskView) stepStatus(e *events.Entry) string {
	switch {
	case e.Busy():
		return wordRunning
	case e.AgentStatus == "stopped" || tk.cut[e.Key]:
		return wordStopped
	case tk.unresolved(e) || e.AgentStatus == "error" || e.AgentStatus == "failed":
		return wordFailed
	default:
		return wordDone
	}
}

func (tk *taskView) latestActivity(es []*events.Entry) turnActivity {
	var a turnActivity
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		if e.Kind == events.User {
			break
		}
		if e.Kind != events.Tool {
			continue
		}
		if e.Agent != "" {
			a.agents++
			a.childSteps += e.AgentSteps
		}
		switch tk.stepStatus(e) {
		case wordRunning:
			a.running++
		case wordStopped:
			a.stopped++
		case wordFailed:
			a.failed++
		default:
			a.done++
		}
	}
	return a
}

// drawTurnActivity is the overview's one line on progress: the rounds of a
// 目标模式 or 循环模式 run, else the steps of the latest turn, its count
// and the bar adding up to the same number.
func (s *Shell) drawTurnActivity(c *ui.Context, pal *palette, v *wsView, tk *taskView) bool {
	if drawWorkRounds(c, pal, tk) {
		return true
	}
	es := displayEntries(tk)
	a := tk.latestActivity(es)
	n := a.done + a.running + a.failed + a.stopped
	if n == 0 {
		return false
	}
	// A plan waiting on the user's answer is no progress yet: the count
	// and the track say what waits, not that the turn is complete.
	planWait := s.planPending(v, tk)
	start := len(es) - 1
	for start >= 0 && es[start].Kind != events.User {
		start--
	}
	key := tk.meta.ID
	if start >= 0 {
		key += ":" + es[start].Key
	}
	anchor := ui.Column(c).Key("activity:" + key)
	filter := ui.Local(anchor, "filter", func() string { return "" })
	// Whether it waits is statusOf's reading, as its header and its row say
	// it, and how much of 待处理 it carries is that one count's (waitSum).
	st, _ := s.statusOf(v, tk)
	waiting := st.mark == markWait
	active := waiting || tk.starting || tk.session.Running() || a.running > 0 || tk.session.AgentsRunning() > 0
	summary := fmt.Sprintf(tx("完成 %d/%d 步"), a.done, n)
	if active {
		state := wordRunning
		if waiting {
			state = wordWaits
			if w := s.taskWaiting(tk); w.n > 1 {
				state = fmt.Sprintf(tx("%s %d 件"), tx(wordWaits), w.n)
			}
		} else if tk.session.AgentsRunning() > 0 && !tk.session.Running() {
			state = wordAgents
		} else if last := es[len(es)-1]; last.Kind == events.Assistant && last.Streaming {
			state = tx("正在写回复")
		}
		summary = fmt.Sprintf(tx("%s · 已执行 %d 步"), tx(state), n)
	}
	interrupted := false
	if !active {
		short := endedShort(tk.session)
		switch {
		case tk.err != "" || short != nil && short.IsError:
			summary = fmt.Sprintf(tx("执行失败 · 已执行 %d 步"), n)
			interrupted = true
		case short != nil || tk.workStopped:
			summary = fmt.Sprintf(tx("已停止 · 已执行 %d 步"), n)
			interrupted = true
		}
	}
	if !active && !interrupted && a.stopped > 0 {
		summary += fmt.Sprintf(tx(" · 停止 %d"), a.stopped)
	}
	if !active && !interrupted && a.failed > 0 {
		summary += fmt.Sprintf(tx(" · 出错 %d"), a.failed)
	}
	if a.agents > 0 {
		summary += fmt.Sprintf(tx(" · 含 %d 个子代理"), a.agents)
	}
	if planWait {
		summary = tx("计划等你确认")
	}
	overviewHeading(c, pal, tx("本轮执行"), func() {
		if *filter != "" && smallButton(c, btnGhost, tx("收起步骤")).Clicked() {
			*filter = ""
			return
		}
		ui.Text(c, summary).Tooltip(summary).MinWidth(0).Shrink(1).Ellipsis("…").FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).SingleLine()
	})
	if planWait {
		ui.Row(c).Height(8).Radius(radS).Clip().Children(func() {
			ui.Box(c).Height(8).Grow(1).Background(pal.hairline)
		})
		return true
	}
	parts := []activityPart{{wordDone, a.done, pal.done}, {wordRunning, a.running, pal.running}, {wordFailed, a.failed, c.Theme().Danger}, {wordStopped, a.stopped, pal.stopped}}
	if active || interrupted {
		// Work already observed is not a prediction of the remaining work.
		ui.Row(c).Wrap().Gap(4).Children(func() {
			for _, p := range parts {
				if p.count > 0 && smallButton(c, btnGhost, fmt.Sprintf("%s %d", tx(p.name), p.count)).Label(tx("筛选")+tx(p.name)).Clicked() {
					if *filter == p.name {
						*filter = ""
					} else {
						*filter = p.name
					}
				}
			}
		})
	} else {
		activityBar(c, pal, parts, filter, false)
	}
	if *filter != "" {
		ui.Scroll(c).MaxHeight(164).Padding(4, 0, 0).Children(func() {
			count := 0
			for _, e := range es[start+1:] {
				if e.Kind != events.Tool || tk.stepStatus(e) != *filter {
					continue
				}
				count++
				brief, _ := s.stepLabel(v, tk, e)
				if note := tk.commandNote(e); note != "" {
					brief += " · " + note
				}
				text := tx(toolVerb(e.ToolName))
				if e.Agent != "" {
					text = tx("子代理")
				}
				if brief != "" && brief != text {
					text += " · " + brief
				}
				ui.Text(c, text).SingleLine().Ellipsis("…").FontSize(12).Padding(4, 0).Tooltip(text)
			}
			if count == 0 {
				*filter = ""
			}
		})
	}
	return true
}

// workRounds are the round messages of the task's latest 目标模式 or
// 循环模式 run, oldest first, each with the entries after it. None when the
// latest message the user sent is not a round's.
func workRounds(es []*events.Entry) (rounds []int) {
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		if e.Kind != events.User {
			continue
		}
		if e.WorkRound == 0 {
			break
		}
		rounds = append([]int{i}, rounds...)
		if e.WorkRound == 1 {
			break
		}
	}
	return rounds
}

// drawWorkRounds counts a run in rounds, as its dividers do: one part per
// round in the color of how it went, the rounds still to go in the rule's.
func drawWorkRounds(c *ui.Context, pal *palette, tk *taskView) bool {
	es := tk.session.Entries
	rounds := workRounds(es)
	if len(rounds) == 0 {
		return false
	}
	last := es[rounds[len(rounds)-1]]
	// The composer head already names the mode and when the next round
	// runs; here the rounds alone.
	title := txn("共 %d 轮", last.WorkRound)
	limit := last.WorkRound
	if r := tk.run; r != nil {
		limit = max(limit, r.limit)
		title = fmt.Sprintf(tx("第 %d/%d 轮"), last.WorkRound, r.limit)
	}
	overviewHeading(c, pal, title, nil)
	ui.Row(c).Height(8).Gap(2).Radius(radS).Clip().Children(func() {
		for i, at := range rounds {
			result, ink := roundResult(c, pal, es[at+1:])
			if result == "" {
				result, ink = tx("没有结论"), pal.subtle
				if i == len(rounds)-1 && tk.session.Running() {
					result, ink = tx(wordRunning), pal.running
				}
			}
			ui.Box(c).Key(fmt.Sprint("round:", i)).Height(8).Basis(0).Grow(1).Background(ink).
				Tooltip(fmt.Sprintf(tx("第 %d 轮 · %s"), es[at].WorkRound, result))
		}
		for range limit - last.WorkRound {
			ui.Box(c).Height(8).Basis(0).Grow(1).Background(pal.hairline)
		}
	})
	return true
}

// Snapshot metadata contains only the latest update per task. states counts
// the tasks in each of taskGroups' states.
type projectActivity struct {
	states [groupDone + 1]int
	days   [7]int
}

// parts are the states the bar draws, in the board's order, each in its
// mark's color.
func (a projectActivity) parts(c *ui.Context, pal *palette) []activityPart {
	parts := make([]activityPart, len(taskGroups))
	for i, g := range taskGroups {
		parts[i] = activityPart{g.title, a.states[i], markColor(c, pal, g.m)}
	}
	return parts
}

// projectRows are the board's rows of the project: the overview counts what
// 看板 lists for it, with the board's own count (countRows).
func (s *Shell) projectRows(v *wsView) []taskRow {
	var out []taskRow
	for _, r := range s.boardRows() {
		if r.ws == v.ws.ID {
			out = append(out, r)
		}
	}
	return out
}

func (s *Shell) projectActivity(v *wsView, now time.Time) projectActivity {
	rows := s.projectRows(v)
	a := projectActivity{states: countRows(rows).group}
	for _, r := range rows {
		d := r.updated.In(now.Location())
		for i := range a.days {
			if day := now.AddDate(0, 0, i-6); day.Year() == d.Year() && day.YearDay() == d.YearDay() {
				a.days[i]++
				break
			}
		}
	}
	return a
}

// projectOverview is the header's 概览: the workspace's pane, docked at
// the right of the home page where the sheet has room for it beside the
// page, over the page under this button where it has not.
func (s *Shell) projectOverview(c *ui.Context, pal *palette, v *wsView) {
	label := tx("显示概览")
	if v.overview {
		label = tx("收起概览")
	}
	b := iconButton(c, pal, icList, label, v.overview)
	if b.Clicked() {
		v.overview = !v.overview
		if v.overview && s.sideShown(v) {
			was := s.browsing(v)
			s.sideOf(v).hide()
			s.sideChanged(v, was)
		}
	}
	if v.overview && !s.sideShown(v) && !s.sideRoom(c) {
		paneFloat(c, pal, "project-overview", b, &v.overview, paneOwn(v.homeSide.width), func() {
			s.projectOverviewPane(c, pal, v)
		})
	}
}

// projectOverviewDocked reports whether the overview stands beside the home
// page, in its pane.
func (s *Shell) projectOverviewDocked(c *ui.Context, v *wsView) bool {
	return v.overview && !s.sideShown(v) && s.sideRoom(c)
}

// projectOverviewPane is the project's overview in the page's pane: where
// the project's tasks stand and when they moved.
func (s *Shell) projectOverviewPane(c *ui.Context, pal *palette, v *wsView) {
	// The pane is named for the place, by its mark and name as the
	// sidebar and the crumb draw it.
	paneHead(c, pal, paneSpec{title: s.wsName(v.ws), icon: s.wsIcon(v.ws), closeLabel: tx("收起概览"), close: func() { v.overview = false }})
	paneBody(c, "project-overview-body", 8, func() { s.projectOverviewBody(c, pal, v) })
}

// projectOverviewBody is where the project's sessions stand and when they
// moved, docked or over the page.
func (s *Shell) projectOverviewBody(c *ui.Context, pal *palette, v *wsView) {
	open := &v.overview
	_, h := c.Size()
	filter := &v.overviewFilter
	now := s.nowT()
	rows := s.projectRows(v)
	a := s.projectActivity(v, now)
	// The count is this project's tasks only; 看板 counts every
	// project's, so the pane's title names whose these are.
	overviewHeading(c, pal, tx("任务分布"), func() {
		ui.Text(c, fmt.Sprintf(tx("%d 个"), len(rows))).FontSize(12).TextColor(c.Theme().TextMuted).FontFeatures("tnum")
	})
	if len(rows) == 0 {
		ui.Text(c, tx("这里还没有任务")).TextColor(pal.subtle)
		return
	}
	activityBar(c, pal, a.parts(c, pal), filter, true)
	ui.Box(c).Height(1).Background(pal.hairline)
	overviewHeading(c, pal, tx("近 7 天活动"), nil)
	peak := 1
	for _, n := range a.days {
		peak = max(peak, n)
	}
	// The days stand on one baseline drawn across them all: a quiet day is
	// that line alone, so a week of few tasks reads as a chart and not as
	// bars floating in a box.
	var base float32 // where the days' labels began the frame before
	days := ui.Row(c).AlignItems(ui.End)
	days.Draw(func(p *ui.Painter, r ui.Rect) {
		if base > r.Y {
			p.Line(r.X, base-2, r.X+r.W, base-2, 1, pal.edge)
		}
	})
	days.Children(func() {
		for i, n := range a.days {
			date := now.AddDate(0, 0, i-6)
			key := date.Format(time.DateOnly)
			day := date.Format("1/2")
			if i == 6 {
				day = tx("今天")
			}
			d := ui.Column(c).Grow(1).Basis(0).Height(124).Justify(ui.End).MinWidth(0).AlignItems(ui.Center).Padding(4, 2).Radius(radM).Gap(4).Focusable().Label(tx("筛选") + day).Cursor(ui.CursorPointer)
			if *filter == key {
				d.Background(pal.running.Alpha(.12))
			} else if d.Hovered() {
				d.Background(pal.hover)
			}
			if d.Clicked() {
				if *filter == key {
					*filter = ""
				} else {
					*filter = key
				}
			}
			d.Children(func() {
				// A quiet day is the baseline alone, not a row of zeros.
				if n > 0 {
					ui.Text(c, fmt.Sprint(n)).FontSize(12).FontFeatures("tnum")
				}
				// A quiet day draws no bar; a day with work keeps a
				// readable height however busy the busiest was.
				if n > 0 {
					ui.Box(c).Width(20).Height(max(12, 72*float32(n)/float32(peak))).Radius(radS).Background(pal.running).Margin(0, 0, -2)
				}
				lbl := ui.Text(c, day).FontSize(11).SingleLine().TextColor(pal.subtle)
				base = lbl.LayoutBounds().Y

			})
		}
	})
	if *filter != "" {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx(*filter)).FontSize(12).FontWeight(600)
			ui.Spacer(c)
			if smallButton(c, btnGhost, tx("清除筛选")).Clicked() {
				*filter = ""
			}
		})
		ui.Scroll(c).MaxHeight(min(220, h-420)).Children(func() {
			count := 0
			for _, r := range rows {
				if r.updated.In(now.Location()).Format(time.DateOnly) != *filter && taskGroups[r.group].title != *filter {
					continue
				}
				count++
				r := r
				if overviewRow(c, pal, "activity:"+r.key, tx("打开任务 ")+r.title, false, func() {
					ui.Icon(c, icChat).Size(14, 14).TextColor(pal.subtle)
					overviewLine(c, r.title)
					ui.Icon(c, icForward).Size(12, 12).TextColor(pal.subtle)
				}) {
					*open = false
					switch {
					case r.loose:
						s.openPending(r.firstPending)
					case r.open != nil:
						r.open()
					}
				}
			}
			if count == 0 {
				ui.Text(c, tx("没有匹配的任务")).FontSize(12).TextColor(pal.subtle)
			}
		})
	}
}

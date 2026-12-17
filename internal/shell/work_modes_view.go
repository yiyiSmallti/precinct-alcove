package shell

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

var icWorkMode = icon(`<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="5"/><circle cx="12" cy="12" r="1"/>`)

// icPlan is 计划模式's mark: a list to read before anything runs, not the
// shield of the permission tiers.
var icPlan = icon(`<path d="M9 6h11M9 12h11M9 18h11"/><path d="M4 6h.01M4 12h.01M4 18h.01"/>`)

func (s *Shell) showsWorkMode(v *wsView, t *taskView) bool {
	if s.isRemote() || !s.showsPermission(v, t) {
		return false
	}
	if t == nil {
		_, bot := s.draftBot(v)
		return !bot
	}
	return t.meta.HeldBy == "" && t.meta.HandedTo == "" && !s.readOnly(t)
}

// workHead is the bar a task's mode puts over its composer, and the
// placeholder the box says under it: the mode, how far the run is, what comes
// next, and the way out, so the settings and the stop are there without
// reopening a menu. stop ends the round running now (nil between rounds); a
// task in no mode has no bar.
func (s *Shell) workHead(c *ui.Context, pal *palette, v *wsView, t *taskView, placeholder string, stop func()) (*composerHead, string) {
	o := v.workOptions(t)
	mode := s.workMode(v, t)
	if t != nil && t.run != nil {
		r := t.run
		h := &composerHead{icon: icWorkMode, mode: r.mode, tip: r.text, action: "停止自动执行",
			parts: []string{fmt.Sprintf("第 %d/%d 轮", r.round, r.limit)}}
		switch {
		case r.timer != nil:
			h.parts = append(h.parts, "下一轮 "+r.next.Format("15:04"))
			h.note = "发新消息会停止自动执行"
		case t.session.Running():
			h.parts = append(h.parts, "这一轮进行中")
		}
		// While a round runs the stop ends it and the run with it, the
		// same as the composer's stop; between rounds nothing runs, and
		// this ends the run.
		h.onAct = func() { t.endWork("已停止自动执行") }
		if t.session.Running() {
			h.onAct = stop
		}
		return h, placeholder
	}
	switch mode {
	case "":
		if t != nil && t.workNote != "" {
			return &composerHead{icon: icWorkMode, mode: t.workNote, action: "知道了", close: true,
				onAct: func() { t.workNote = "" }}, placeholder
		}
		return nil, placeholder
	case workPlan:
		// The foot's chip already names 计划模式 — it is the tier's own
		// word — so no banner says it a second time; the placeholder still
		// says what to write.
		switch {
		case t != nil && s.planPending(v, t):
			// The plan waits on its card: what is written here changes it.
			placeholder = "要改计划，直接在这里说"
		case t == nil || !t.session.Running():
			placeholder = "描述需求，先出计划给你看"
		}
		return nil, placeholder
	}
	h := &composerHead{icon: icWorkMode, mode: mode, action: "退出模式", close: true,
		onAct: func() { s.chooseWorkMode(v, t, "") }}
	if mode == workLoop {
		placeholder = "输入每轮重复执行的任务，发送后立即开始"
	} else {
		placeholder = "描述目标和验收条件，遇到阻碍时会停下来"
	}
	h.extras = func() {
		ui.Text(c, "·").FontSize(12).TextColor(pal.subtle).Shrink(0)
		limit := smallButton(c, btnGhost, fmt.Sprintf("最多 %d 轮", o.limit)).Label("轮数上限").Tooltip("包含首轮，退出 Alcove 后停止")
		limit.PopoverMenuButton(func(m *ui.Menu) {
			for _, n := range []int{2, 3, 5, 10, 20} {
				if m.Item(fmt.Sprintf("%d 轮", n)).Radio(o.limit == n).Chosen() {
					o.limit = n
				}
			}
		})
		if mode != workLoop {
			return
		}
		ui.Text(c, "·").FontSize(12).TextColor(pal.subtle).Shrink(0)
		delay := smallButton(c, btnGhost, fmt.Sprintf("间隔 %d 分钟", int(o.interval.Minutes()))).Label("循环间隔").Tooltip("从上一轮结束时开始计时")
		delay.PopoverMenuButton(func(m *ui.Menu) {
			for _, n := range []int{1, 5, 15, 30, 60} {
				d := time.Duration(n) * time.Minute
				if m.Item(fmt.Sprintf("%d 分钟", n)).Radio(o.interval == d).Chosen() {
					o.interval = d
				}
			}
		})
	}
	return h, placeholder
}

// planPending reports that the task's last turn ended on a plan in 计划模式
// that waits on the user's answer: 按计划执行 or 修改计划.
func (s *Shell) planPending(v *wsView, tk *taskView) bool {
	es := tk.session.Entries
	if len(es) == 0 || s.taskPermission(v, tk) != permission.Plan || !s.indexTask(v, tk) || !s.showsWorkMode(v, tk) {
		return false
	}
	last := es[len(es)-1]
	return last.Kind == events.Assistant && !last.Streaming && !tk.session.Running() && !tk.starting && !v.waiting(tk)
}

// planActions follow a plan the model wrote in 计划模式 and stopped on: the
// plan itself, which is what the user confirms, in the card that waits on
// them, with the 等你 edge and the ⌘↵ the approvals share; carry it out
// (confirmPlan) or tell it what to change in the box.
func (s *Shell) planActions(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	if !s.planPending(v, tk) {
		return
	}
	t := c.Theme()
	es := tk.session.Entries
	plan := es[len(es)-1].Text
	waitCard(c, pal, "plan-actions").Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			stateMark(c, pal, markWait)
			ui.Text(c, "计划写好了，等你确认").FontSize(13).FontWeight(500).TextColor(t.Text).Grow(1)
		})
		ui.Column(c).Key("plan").Padding(2, 0, 4, slotW+slotGap).Children(func() {
			s.planBody(c, pal, v, tk, plan, -1, false)
		})
		ui.Row(c).Key("answers").Gap(8).Padding(2, 0, 0).AlignItems(ui.Center).Children(func() {
			if s.slipButton(c, pal, planSlip{v, tk}, "按计划执行").Clicked() {
				s.confirmPlan(v, tk)
			}
			if button(c, btnSecondary, "修改计划").Tooltip("在输入框里说要改哪里").Clicked() {
				refocusInput = &tk.input
			}
		})
	})
}

// planGoText is what 按计划执行 sends: the runtime's cue to carry the plan
// out. The conversation draws it as the line 计划已确认 (planLine), never as
// a message the user wrote.
const planGoText = "按计划执行"

// planSlip is a plan waiting on its card, as the slip ⌘↵ answers.
type planSlip struct {
	v  *wsView
	tk *taskView
}

// confirmPlan carries a plan out: the task goes back to the mode it had
// before 计划模式, as the mode menu does, and the plan's cue goes.
func (s *Shell) confirmPlan(v *wsView, tk *taskView) {
	s.chooseWorkMode(v, tk, "")
	tk.planBack = permission.Labels[s.taskPermission(v, tk)]
	s.send(v, tk, planGoText)
}

// planConfirm reports whether a user message is a plan's confirmation.
func planConfirm(e *events.Entry) bool {
	return e.Kind == events.User && e.WorkRound == 0 && strings.TrimSpace(e.Text) == planGoText
}

// planGoing reports whether a plan's confirmation is on its way, not yet
// back in the transcript.
func (s *Shell) planGoing(v *wsView, tk *taskView) bool {
	return tk.sending == planGoText && s.sendingShown(v, tk)
}

// planBefore is the plan a confirmation answers: the last reply before it.
func planBefore(es []*events.Entry) string {
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == events.User {
			break
		}
		if es[i].Kind == events.Assistant && !es[i].Streaming {
			return es[i].Text
		}
	}
	return ""
}

// planLine is a plan the user confirmed, where its card stood: one row of
// the timeline that says so and how far the work after it has come, the plan
// under it as a checklist — its items ticked as the steps after it finish,
// in their order, the one at work lit, the rest to come — and the mode the
// task went back to in a small line under that. The checklist stays open
// while the work goes on and folds once every item is done. after is the
// transcript after the confirmation (nil while it is on its way).
func (s *Shell) planLine(c *ui.Context, pal *palette, v *wsView, tk *taskView, key, plan string, after []*events.Entry) {
	t := c.Theme()
	items := planItems(plan)
	var run []*events.Entry
	for _, e := range after {
		if e.Kind == events.User {
			break
		}
		run = append(run, e)
	}
	// Only the last confirmation names the mode the task went back to.
	latest := !slices.ContainsFunc(after, planConfirm)
	running := len(run) == len(after) && (tk.session.Running() || tk.starting)
	done := 0
	for _, e := range run {
		if e.Kind == events.Tool && e.Done && !e.IsError && !e.Busy() {
			done++
		}
	}
	if !running && len(run) > 0 && settled(run) && run[len(run)-1].Kind == events.Assistant {
		done = len(items)
	}
	done = min(done, len(items))
	parts := []string{wordPlanOK}
	if n := len(items); n > 0 {
		switch {
		case done == n:
			parts = append(parts, fmt.Sprintf("%d 项都完成了", n))
		case running:
			parts = append(parts, fmt.Sprintf("做到第 %d/%d 项", done+1, n))
		default:
			parts = append(parts, fmt.Sprintf("完成 %d/%d 项", done, n))
		}
	}
	label := strings.Join(parts, " · ")
	k := "plan:" + key
	open, seen := tk.open[k]
	if !seen {
		open = done < len(items) || len(items) == 0 && running
	}
	ui.Column(c).Key(k).Gap(2).Children(func() {
		row := fadeBlock(timelineRow(c).Label(label).Cursor(ui.CursorPointer).Focusable().Transition(fade))
		if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			stepGutter(c, pal, gutterDone)
			ui.Text(c, label).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			stepChevron(c, pal, open)
			ui.Spacer(c)
		})
		if row.Clicked() {
			tk.open[k] = !open
		}
		if open {
			stepBody(c, func() { s.planBody(c, pal, v, tk, plan, done, running) })
		}
		if latest && tk.planBack != "" {
			ui.Text(c, "已切回「"+tk.planBack+"」").FontSize(11.5).TextColor(pal.subtle).SingleLine().Padding(0, 0, 0, slotW+slotGap)
		}
	})
}

// planItem matches a plan's item: a numbered line or a bullet.
var planItem = regexp.MustCompile(`^\s*(?:\d+[.)、]|[-*+])\s+(.+)$`)

// planItems are a plan's items, in order.
func planItems(plan string) []string {
	var out []string
	for _, line := range strings.Split(plan, "\n") {
		if m := planItem.FindStringSubmatch(line); m != nil {
			out = append(out, plainInline(m[1]))
		}
	}
	return out
}

// plainInline is a line of markdown without its inline marks.
func plainInline(s string) string {
	return strings.TrimSpace(strings.NewReplacer("**", "", "__", "", "`", "").Replace(s))
}

// planBody draws a plan: its heading, its items and the lines around them.
// done < 0 is a plan still waiting, its items numbered; else the first done
// items are ticked, the next one turning while running. A plan with no
// items reads as the reply it is.
func (s *Shell) planBody(c *ui.Context, pal *palette, v *wsView, tk *taskView, plan string, done int, running bool) {
	t := c.Theme()
	if len(planItems(plan)) == 0 {
		markdown.View(c, plan, s.replyMarkdown(pal, v, tk))
		return
	}
	ui.Column(c).Gap(4).Children(func() {
		n := 0
		for i, line := range strings.Split(strings.TrimSpace(plan), "\n") {
			line := strings.TrimSpace(line)
			switch m := planItem.FindStringSubmatch(line); {
			case line == "":
			case strings.HasPrefix(line, "#"):
				ui.Text(c, plainInline(strings.TrimLeft(line, "# "))).Key(i).FontSize(13.5).FontWeight(600).Selectable()
			case m != nil:
				at := n
				n++
				ui.Row(c).Key(i).Gap(8).AlignItems(ui.Start).Children(func() {
					ui.Row(c).Size(slotW+4, 20).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						switch {
						case done < 0:
							ui.Text(c, fmt.Sprintf("%d.", at+1)).FontSize(12.5).FontFeatures("tnum").TextColor(pal.subtle)
						case at < done:
							ui.Icon(c, icCheck).Size(12, 12).TextColor(pal.done)
						case at == done && running:
							ui.Spinner(c).Size(11, 11).TextColor(t.TextMuted)
						default:
							stateMark(c, pal, markRest)
						}
					})
					// Done and to come step back; the item at work is lit.
					txt := ui.Text(c, plainInline(m[1])).FontSize(13).LineHeight(1.5).Selectable().Grow(1).MinWidth(0)
					switch {
					case done < 0:
					case at == done && running:
						txt.FontWeight(500)
					default:
						txt.TextColor(t.TextMuted)
					}
				})
			default:
				ui.Text(c, plainInline(line)).Key(i).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).Selectable()
			}
		}
	})
}

// roundDivider opens each round of 目标模式 or Loop 模式: a rule with the
// round and how it went, a failed round in the danger color. rest is the
// transcript after the round's message.
func roundDivider(c *ui.Context, pal *palette, e *events.Entry, rest []*events.Entry) {
	t := c.Theme()
	result, ink := roundResult(c, pal, rest)
	row := ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 0, 4)
	if e.WorkRound > 1 {
		row.Tooltip(e.Text)
	}
	row.Children(func() {
		ui.Box(c).Height(1).Grow(1).Background(pal.hairline)
		ui.Text(c, fmt.Sprintf("第 %d 轮", e.WorkRound)).FontSize(12).FontWeight(600).TextColor(t.TextMuted).SingleLine()
		if result != "" {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(radS).Background(ink)
				ui.Text(c, result).FontSize(12).FontWeight(500).TextColor(ink).SingleLine()
			})
		}
		ui.Box(c).Height(1).Grow(1).Background(pal.hairline)
	})
}

// roundResult is how a round went, from the transcript after its message:
// "" while it has no outcome yet.
func roundResult(c *ui.Context, pal *palette, rest []*events.Entry) (string, ui.Color) {
	t := c.Theme()
	result, ink := "", pal.subtle
	for _, x := range rest {
		if x.Kind == events.User {
			break
		}
		switch {
		case x.Kind == events.Notice && stoppedByUser(x):
			result, ink = "已停止", pal.stopped
		case x.Kind == events.Notice:
			result, ink = "出错", t.Danger
		case x.Kind == events.Assistant && !x.Streaming:
			switch _, m := workMarker(x.Text); m {
			case "【目标达成】":
				result, ink = "目标达成", pal.done
			case "【需要协助】":
				result, ink = "需要你协助", pal.waiting
			case "【继续推进】":
				result, ink = "未达成，继续", pal.waiting
			case "【正常】":
				result, ink = "正常", pal.done
			case "【异常】":
				result, ink = "异常", t.Danger
			}
		}
	}
	return result, ink
}

package shell

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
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
		if t == nil || !t.session.Running() {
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

// planActions follow a plan the model wrote in 计划模式 and stopped on:
// carry it out (leaving plan mode for the mode the task had before, as the
// mode menu does) or tell it what to change in the box. The card waits on
// the user, so it wears the 等你 edge the approvals share.
func (s *Shell) planActions(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	if !s.planPending(v, tk) {
		return
	}
	t := c.Theme()
	waitCard(c, pal, "plan-actions").Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			stateMark(c, pal, markWait)
			ui.Text(c, "计划写好了，等你确认").FontSize(13).FontWeight(500).TextColor(t.Text).Grow(1)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if button(c, btnPrimary, "按计划执行").Clicked() {
				s.chooseWorkMode(v, tk, "")
				s.send(v, tk, "按计划执行")
			}
			if button(c, btnSecondary, "修改计划").Tooltip("在输入框里说要改哪里").Clicked() {
				refocusInput = &tk.input
			}
		})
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

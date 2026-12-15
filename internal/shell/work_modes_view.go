package shell

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

var icWorkMode = icon(`<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="5"/><circle cx="12" cy="12" r="1"/>`)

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

func (s *Shell) workChip(c *ui.Context, pal *palette, v *wsView, t *taskView, fit composerFit) {
	cur := s.workMode(v, t)
	busy := t != nil && (t.session.Running() || t.starting || t.run != nil)
	title := "任务模式"
	if busy {
		title = "任务结束或停止后可切换模式"
	}
	chip := composerChip(c, pal, "work-mode", "任务模式", cur != "").Tooltip(title).Shrink(0)
	ink := c.Theme().TextMuted
	if cur != "" {
		ink = c.Theme().Accent
	}
	chip.Children(func() {
		ui.Icon(c, icWorkMode).Size(14, 14).TextColor(ink)
		if fit.chevron {
			ui.Text(c, "模式").FontSize(12).FontWeight(500).TextColor(ink).SingleLine()
			ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle)
		}
	})
	if busy {
		chip.Disabled(true)
		return
	}
	chip.PopoverMenuButton(func(m *ui.Menu) {
		for _, item := range []struct{ mode, label string }{
			{"", "常规模式 · 执行一次"},
			{workGoal, "目标模式 · 逐轮推进，验证后结束"},
			{workPlan, "计划模式 · 先出方案，确认后执行"},
			{workLoop, "Loop 模式 · 按间隔重复执行"},
		} {
			if item.mode == workPlan && !s.indexTask(v, t) {
				continue
			}
			label := item.label
			if cur == workPlan && item.mode != workPlan {
				label += " · " + permission.Labels[v.workOptions(t).afterPlan()]
			}
			if m.Item(label).Radio(cur == item.mode).Chosen() && cur != item.mode {
				s.chooseWorkMode(v, t, item.mode)
			}
		}
	})
}

// Keep the settings and the way to stop visible without reopening a menu.
func (s *Shell) workBar(c *ui.Context, pal *palette, v *wsView, t *taskView, placeholder string) string {
	o := v.workOptions(t)
	mode := s.workMode(v, t)
	if t != nil && t.run != nil {
		r := t.run
		label := fmt.Sprintf("%s · 第 %d/%d 轮", r.mode, r.round, r.limit)
		if r.timer != nil {
			label = fmt.Sprintf("%s · %d/%d 轮 · 下轮 %s", r.mode, r.round, r.limit, r.next.Format("15:04:05"))
			placeholder = "发送新消息会停止自动执行"
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(c.Theme().Accent).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Tooltip(r.text)
			if smallButton(c, btnSecondary, "停止自动执行").Clicked() {
				t.endWork("已停止自动执行")
			}
		})
		return placeholder
	}
	if mode == "" || mode == workPlan {
		if t != nil && t.workNote != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t.workNote).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if smallButton(c, btnGhost, "知道了").Clicked() {
					t.workNote = ""
				}
			})
		}
		if mode == workPlan && (t == nil || !t.session.Running()) {
			return "描述需求，先审阅计划再决定是否执行"
		}
		return placeholder
	}
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, mode).FontSize(12).FontWeight(600).TextColor(c.Theme().Accent).SingleLine()
		if mode == workLoop {
			placeholder = "输入每轮重复执行的任务，发送后立即开始"
			delay := smallButton(c, btnGhost, fmt.Sprintf("间隔 %d 分钟", int(o.interval.Minutes()))).Label("循环间隔").Tooltip("从上一轮结束时开始计时")
			delay.PopoverMenuButton(func(m *ui.Menu) {
				for _, n := range []int{1, 5, 15, 30, 60} {
					d := time.Duration(n) * time.Minute
					if m.Item(fmt.Sprintf("%d 分钟", n)).Radio(o.interval == d).Chosen() {
						o.interval = d
					}
				}
			})
		} else {
			placeholder = "描述目标和验收条件，遇到阻碍时会停下来"
		}
		limit := smallButton(c, btnGhost, fmt.Sprintf("最多 %d 轮", o.limit)).Label("轮数上限").Tooltip("包含首轮，退出 Alcove 后停止")
		limit.PopoverMenuButton(func(m *ui.Menu) {
			for _, n := range []int{2, 3, 5, 10, 20} {
				if m.Item(fmt.Sprintf("%d 轮", n)).Radio(o.limit == n).Chosen() {
					o.limit = n
				}
			}
		})
		ui.Spacer(c)
		if iconButton(c, pal, icClose, "退出模式", false).Clicked() {
			s.chooseWorkMode(v, t, "")
		}
	})
	return placeholder
}

// planActions follow a plan the model wrote in 计划模式 and stopped on:
// carry it out (leaving plan mode for the mode the task had before, as the
// mode menu does) or tell it what to change in the box.
func (s *Shell) planActions(c *ui.Context, v *wsView, tk *taskView) {
	es := tk.session.Entries
	if len(es) == 0 || s.taskPermission(v, tk) != permission.Plan || !s.indexTask(v, tk) || !s.showsWorkMode(v, tk) {
		return
	}
	if last := es[len(es)-1]; last.Kind != events.Assistant || last.Streaming || tk.session.Running() || tk.starting || v.waiting(tk) {
		return
	}
	ui.Row(c).Key("plan-actions").Gap(8).AlignItems(ui.Center).Children(func() {
		if button(c, btnPrimary, "按计划执行").Clicked() {
			s.chooseWorkMode(v, tk, "")
			s.send(v, tk, "按计划执行")
		}
		if button(c, btnSecondary, "修改计划").Tooltip("在输入框里说要改哪里").Clicked() {
			refocusInput = &tk.input
		}
	})
}

// roundDivider opens each round of 目标模式 or Loop 模式: a rule with the
// round and how it went, a failed round in the danger color. rest is the
// transcript after the round's message.
func roundDivider(c *ui.Context, pal *palette, e *events.Entry, rest []*events.Entry) {
	t := c.Theme()
	result, ink := "", pal.subtle
	for _, x := range rest {
		if x.Kind == events.User {
			break
		}
		switch {
		case x.Kind == events.Notice && stoppedByUser(x):
			result, ink = "已停止", pal.subtle
		case x.Kind == events.Notice:
			result, ink = "出错", t.Danger
		case x.Kind == events.Assistant && !x.Streaming:
			switch _, m := workMarker(x.Text); m {
			case "【目标达成】":
				result, ink = "目标达成", pal.done
			case "【需要协助】":
				result, ink = "需要你协助", pal.waiting
			case "【继续推进】":
				result, ink = "继续推进", pal.subtle
			case "【正常】":
				result, ink = "正常", pal.done
			case "【异常】":
				result, ink = "异常", t.Danger
			}
		}
	}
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

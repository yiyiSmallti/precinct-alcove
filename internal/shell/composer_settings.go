package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
)

// directoryChip stays available even when a bot or terminal has no run settings.
func (s *Shell) directoryChip(c *ui.Context, pal *palette, v *wsView, fit composerFit) {
	name := s.wsName(v.ws)
	chip := composerChip(c, pal, "directory", tx("选择目录"), false).
		Tooltip(tx("选择目录：") + name + "\n" + shortDir(v.ws.Dir)).Shrink(1)
	chip.Children(func() {
		ui.Icon(c, s.wsIcon(v.ws)).Size(14, 14).TextColor(s.wsTint(c, v.ws.ID, c.Theme().TextMuted))
		if fit.directory > 0 {
			ui.Text(c, name).FontSize(12).FontWeight(600).SingleLine().Ellipsis("…").MaxWidth(fit.directory).MinWidth(0)
			if fit.chevron {
				ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle)
			}
		}
	})
	chip.PopoverMenuButton(func(m *ui.Menu) {
		s.worktreeMenu(m, v)
		s.workspaceChoices(m, v.ws.ID)
	})
}

// runSettingsChip groups the task's permission and work mode.
func (s *Shell) runSettingsChip(c *ui.Context, pal *palette, v *wsView, tk *taskView, fit composerFit) {
	t := c.Theme()
	_, toBot := s.draftBot(v)
	if (tk == nil && toBot) || !s.showsPermission(v, tk) {
		return
	}
	mode := s.showsWorkMode(v, tk)
	cur := s.taskPermission(v, tk)
	curMode := ""
	if mode {
		curMode = s.workMode(v, tk)
	}
	label := tx(permission.Labels[cur])
	tip := tx("权限：") + label + "，" + tx(permission.Hints[cur])
	// Other modes already have a banner above the box.
	if curMode == workPlan {
		label = tx(curMode)
		tip += tx("\n模式：") + tx(curMode)
	}
	wt := tk == nil && s.newTaskWorktree(v)
	if wt {
		tip += tx("\n在自己的独立副本里运行")
	}
	ink, icInk := t.Text, t.TextMuted
	chip := composerChip(c, pal, "run-settings", tx("运行设置"), false).Tooltip(tip).Shrink(1)
	switch {
	case cur == permission.Full:
		ink, icInk = t.Danger, t.Danger
		chip.Background(t.Danger.Alpha(0.1))
	case curMode != "":
		ink, icInk = t.Accent, t.Accent
		chip.Background(t.Accent.Alpha(0.1))
	}
	ic := icShield
	switch {
	case curMode == workPlan:
		ic = icPlan
	case curMode != "":
		ic = icWorkMode
	}
	chip.Children(func() {
		ui.Icon(c, ic).Size(14, 14).TextColor(icInk).Shrink(0)
		if fit.permission {
			// Squeezed by a narrow card it keeps a word or two before the
			// ellipsis, never a lone letter that names nothing.
			txt := ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(ink).SingleLine().Ellipsis("…").MinWidth(min(composerCtlH*2, fit.wide(240)))
			if fit.nameMax > 0 {
				txt.MaxWidth(fit.nameMax + 40)
			} else {
				txt.MaxWidth(240)
			}
		}
		if fit.chevron {
			ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
		}
	})
	chip.PopoverMenuButton(func(mn *ui.Menu) {
		mn.Submenu(tx("权限 · ")+tx(permission.Labels[cur]), func(m *ui.Menu) { s.permissionItems(m, v, tk) })
		if mode {
			busy := tk != nil && (tk.session.Running() || tk.starting || tk.run != nil)
			label := tx("任务模式 · 常规")
			if curMode != "" {
				label = tx("任务模式 · ") + tx(curMode)
			}
			if busy {
				mn.Item(label + tx("（任务结束或停止后可切换）")).Disabled(true)
			} else {
				mn.Submenu(label, func(m *ui.Menu) { s.workModeItems(m, v, tk, curMode) })
			}
		}
		if tk == nil && !s.isRemote() && s.worktreeReason(v) == "" {
			mn.Separator()
			s.worktreeMenu(mn, v)
		}
	})
}

// permissionItems are the tiers the 权限 submenu offers: Index's modes for an
// Index task, the executors' tiers otherwise, the default named and each
// with what it means. Raising a task to 完全放行 asks once more
// (fullConfirm).
func (s *Shell) permissionItems(mn *ui.Menu, v *wsView, tk *taskView) {
	cur := s.taskPermission(v, tk)
	def := s.settings.ProjectPermission(v.ws.ID)
	tiers := permission.ExecutorTiers
	if s.indexTask(v, tk) {
		tiers = permission.IndexModes
	}
	for _, tier := range tiers {
		label := tx(permission.Labels[tier])
		if tier == def {
			label += tx("（默认）")
		}
		label += " · " + tx(permission.Hints[tier])
		if mn.Item(label).Radio(tier == cur).Chosen() {
			s.setPermission(v, tk, tier)
		}
	}
	if tk != nil && !s.indexTask(v, tk) {
		mn.Separator()
		mn.Item(tx("这个执行者从下一轮起按新档位运行")).Disabled(true)
	}
}

// workModeItems are the modes the 任务模式 submenu offers; 计划模式 only for
// a task Index runs.
func (s *Shell) workModeItems(m *ui.Menu, v *wsView, t *taskView, cur string) {
	for _, item := range []struct{ mode, label string }{
		{"", tx("常规模式 · 执行一次")},
		{workGoal, tx("目标模式 · 逐轮推进，验证后结束")},
		{workPlan, tx("计划模式 · 先出计划，确认后执行")},
		{workLoop, tx("循环模式 · 按间隔重复执行")},
	} {
		if item.mode == workPlan && !s.indexTask(v, t) {
			continue
		}
		label := item.label
		if cur == workPlan && item.mode != workPlan {
			label += " · " + tx(permission.Labels[v.workOptions(t).afterPlan()])
		}
		if m.Item(label).Radio(cur == item.mode).Chosen() && cur != item.mode {
			s.chooseWorkMode(v, t, item.mode)
		}
	}
}

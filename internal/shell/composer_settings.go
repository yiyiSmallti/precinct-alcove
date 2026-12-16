package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
)

// runSettingsChip is the composer's one chip for how a message runs: what
// the executor may do without asking (权限), the task's mode (常规、目标、计划、
// Loop) and, for a task not started yet, the folder it starts in. Each is a
// submenu of the chip's menu, and the chip says what is set in words: the
// tier, then the mode and the folder when they say something. The foot is
// then 交给 · 运行设置 on the left and the model on the right on every page,
// whatever of the three the page offers; a chip with nothing to set is not
// drawn.
func (s *Shell) runSettingsChip(c *ui.Context, pal *palette, v *wsView, tk *taskView, fit composerFit) {
	t := c.Theme()
	_, toBot := s.draftBot(v)
	perm := (tk != nil || !toBot) && s.showsPermission(v, tk)
	mode := perm && s.showsWorkMode(v, tk)
	folder := tk == nil
	if !perm && !folder {
		return
	}
	var words, tips []string
	cur := s.taskPermission(v, tk)
	curMode := ""
	if mode {
		curMode = s.workMode(v, tk)
	}
	if perm {
		// 计划模式 is a tier and a mode at once: said once.
		if curMode != workPlan {
			words = append(words, permission.Labels[cur])
		}
		tips = append(tips, "权限："+permission.Labels[cur]+"，"+permission.Hints[cur])
	}
	// 计划模式 names itself nowhere else (no banner above the box), so the
	// chip keeps its word; the other modes already stand in the banner.
	if curMode == workPlan {
		words = append(words, curMode)
		tips = append(tips, "模式："+curMode)
	}
	wt := perm && s.newTaskWorktree(v) && tk == nil
	if folder {
		// The page's title and line already name the folder: the chip says
		// it only when it has nothing else to say, so its words are the
		// task's own from the new-task page to the run.
		if !perm {
			words = append(words, s.wsName(v.ws))
		}
		tips = append(tips, "工作区："+s.wsName(v.ws)+" · "+shortDir(v.ws.Dir))
	}
	if wt {
		tips = append(tips, "在自己的独立副本里运行")
	}
	ink, icInk := t.Text, t.TextMuted
	chip := composerChip(c, pal, "run-settings", "运行设置", false).Tooltip(strings.Join(tips, "\n")).Shrink(1)
	switch {
	case perm && cur == permission.Full:
		ink, icInk = t.Danger, t.Danger
		chip.Background(t.Danger.Alpha(0.1))
	case curMode != "":
		ink, icInk = t.Accent, t.Accent
		chip.Background(t.Accent.Alpha(0.1))
	}
	// The chip's mark is what its first words are: the tier's shield, the
	// mode's own mark when a mode is set, the folder when only it is.
	ic := icShield
	switch {
	case curMode == workPlan:
		ic = icPlan
	case curMode != "":
		ic = icWorkMode
	case !perm:
		ic = s.wsIcon(v.ws)
	}
	chip.Children(func() {
		ui.Icon(c, ic).Size(14, 14).TextColor(icInk).Shrink(0)
		if fit.permission {
			// Squeezed by a narrow card it keeps a word or two before the
			// ellipsis, never a lone letter that names nothing.
			txt := ui.Text(c, strings.Join(words, " · ")).FontSize(12).FontWeight(600).TextColor(ink).SingleLine().Ellipsis("…").MinWidth(min(composerCtlH*2, fit.wide(240)))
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
		if perm {
			mn.Submenu("权限 · "+permission.Labels[cur], func(m *ui.Menu) { s.permissionItems(m, v, tk) })
		}
		if mode {
			busy := tk != nil && (tk.session.Running() || tk.starting || tk.run != nil)
			label := "任务模式 · 常规"
			if curMode != "" {
				label = "任务模式 · " + curMode
			}
			if busy {
				mn.Item(label + "（任务结束或停止后可切换）").Disabled(true)
			} else {
				mn.Submenu(label, func(m *ui.Menu) { s.workModeItems(m, v, tk, curMode) })
			}
		}
		if folder {
			mn.Submenu("工作区 · "+s.wsName(v.ws), func(m *ui.Menu) { s.workspaceChoices(m, v.ws.ID) })
		}
		if wt {
			mn.Separator()
			mn.Item("每个任务都在自己的独立副本里运行").Disabled(true)
		}
	})
}

// permissionItems are the tiers the 权限 submenu offers: Index's modes for an
// Index task, the executors' tiers otherwise, the default named and each
// with what it means. Raising a task to 完全放行 asks once more
// (fullConfirm).
func (s *Shell) permissionItems(mn *ui.Menu, v *wsView, tk *taskView) {
	cur := s.taskPermission(v, tk)
	def := s.defaultPermission()
	tiers := permission.ExecutorTiers
	if s.indexTask(v, tk) {
		tiers = permission.IndexModes
	}
	for _, tier := range tiers {
		label := permission.Labels[tier]
		if tier == def {
			label += "（默认）"
		}
		label += " · " + permission.Hints[tier]
		if mn.Item(label).Radio(tier == cur).Chosen() {
			s.setPermission(v, tk, tier)
		}
	}
	if tk != nil && !s.indexTask(v, tk) {
		mn.Separator()
		mn.Item("这个执行者从下一轮起按新档位运行").Disabled(true)
	}
}

// workModeItems are the modes the 任务模式 submenu offers; 计划模式 only for
// a task Index runs.
func (s *Shell) workModeItems(m *ui.Menu, v *wsView, t *taskView, cur string) {
	for _, item := range []struct{ mode, label string }{
		{"", "常规模式 · 执行一次"},
		{workGoal, "目标模式 · 逐轮推进，验证后结束"},
		{workPlan, "计划模式 · 先出方案，确认后执行"},
		{workLoop, "循环模式 · 按间隔重复执行"},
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
}

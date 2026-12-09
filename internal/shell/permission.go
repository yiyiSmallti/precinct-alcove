package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
)

// Executors' permission tiers on the window (ADR 0018): a chip by the
// runtime in the composer picks a new task's tier and changes a task's;
// the task's top bar says when it is not the default, and when its executor
// runs it at a stricter tier than chosen.

// defaultPermission is the tier new tasks get on this device.
func (s *Shell) defaultPermission() string {
	if t := permission.Norm(s.settings.DefaultPermission); t != permission.Full {
		return t
	}
	return permission.Workspace
}

// taskPermission is a task's tier; a draft's when tk is nil.
func (s *Shell) taskPermission(v *wsView, tk *taskView) string {
	if tk != nil {
		return permission.Norm(tk.meta.Permission)
	}
	if v.draftPermission != "" {
		return v.draftPermission
	}
	return s.defaultPermission()
}

// permissionChip is the composer's tier picker. Raising a task to 完全放行
// asks once more; a change applies from the next turn, on a process of the
// tier's own.
func (s *Shell) permissionChip(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	if tk != nil && tk.isTerminal() {
		return // the user's own TUI: no tiers (ADR 0014)
	}
	t := c.Theme()
	cur := s.taskPermission(v, tk)
	chip := ui.Row(c).Key("perm-pick").Height(26).Padding(0, 7, 0, 9).Gap(4).AlignItems(ui.Center).Radius(13).
		Cursor(ui.CursorPointer).Focusable().Label("权限").Tooltip("执行者不经你确认就能做的事").Shrink(0).Transition(fade)
	if chip.Hovered() {
		chip.Background(pal.hover)
	}
	ink := t.Text
	if cur == permission.Full {
		ink = t.Danger
		chip.Background(t.Danger.Alpha(0.1))
	}
	chip.Children(func() {
		ui.Text(c, permission.Labels[cur]).FontSize(12).FontWeight(600).TextColor(ink).SingleLine()
		ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
	})
	chip.PopoverMenuButton(func(mn *ui.Menu) {
		def := s.defaultPermission()
		for _, tier := range permission.Tiers {
			label := permission.Labels[tier]
			if tier == def {
				label += "（默认）"
			}
			if mn.Item(label).Radio(tier == cur).Chosen() {
				s.setPermission(v, tk, tier)
			}
		}
	})
	if tk != nil && tk.confirmFull {
		if ui.Button(c, "确认完全放行").Key("perm-full").Tooltip("执行者做什么都不再问你，直到你调回来").Clicked() {
			tk.confirmFull = false
			s.applyPermission(v, tk, permission.Full)
		}
	}
}

// setPermission picks a draft's tier, or changes a task's; raising a task
// to 完全放行 waits for its confirmation.
func (s *Shell) setPermission(v *wsView, tk *taskView, tier string) {
	if tk == nil {
		v.draftPermission = tier
		if tier == s.defaultPermission() {
			v.draftPermission = ""
		}
		return
	}
	tk.confirmFull = tier == permission.Full && permission.Norm(tk.meta.Permission) != permission.Full
	if !tk.confirmFull {
		s.applyPermission(v, tk, tier)
	}
}

func (s *Shell) applyPermission(v *wsView, tk *taskView, tier string) {
	tk.meta.Permission = tier
	if tier == permission.Workspace {
		tk.meta.Permission = ""
	}
	s.saveTask(v, tk)
}

// permissionPill is the task's tier in its top bar when it is not the
// default, and the tier it runs at when its executor could not keep to it.
func (s *Shell) permissionPill(c *ui.Context, pal *palette, tk *taskView) {
	want := permission.Norm(tk.meta.Permission)
	if tk.isTerminal() {
		return
	}
	if got := s.App.RuntimePermission(tk.runtimeID); got != "" && got != want {
		statusPill(c, pal, markWait, "执行者做不到「"+permission.Labels[want]+"」，按「"+permission.Labels[got]+"」运行")
		return
	}
	switch want {
	case permission.Full:
		statusPill(c, pal, markFail, "完全放行")
	case permission.ReadOnly, permission.Ask:
		statusPill(c, pal, markRest, permission.Labels[want])
	}
}

// permissionSettings is the 新任务的默认权限 row of the settings page.
func (s *Shell) permissionSettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, "权限", func() {
		prefRow(c, pal, "新任务的默认权限", "执行者不经你确认就能做的事；每个任务可以在输入框旁单独调。「完全放行」只能逐个任务选。", func() {
			cur := s.defaultPermission()
			ui.Row(c).Gap(6).Children(func() {
				for _, tier := range permission.Tiers[:3] {
					b := flatButton(c, permission.Labels[tier])
					if tier == cur {
						b.Background(pal.code).Border(1, pal.hairline)
					}
					if b.Clicked() && tier != cur {
						s.saveDefaultPermission(tier)
					}
				}
			})
		})
	})
}

// saveDefaultPermission saves this device's Settings.DefaultPermission.
func (s *Shell) saveDefaultPermission(tier string) {
	if tier == permission.Workspace {
		tier = ""
	}
	s.settings.DefaultPermission = tier
	go func() {
		st, err := s.App.Settings()
		if err == nil {
			st.DefaultPermission = tier
			err = s.App.SaveSettings(st)
		}
		if err != nil {
			s.post(func() { s.notice = "保存设置失败：" + describe(err) })
		}
	}()
}

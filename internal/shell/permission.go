package shell

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Executors' permission tiers on the window (ADR 0018): a chip by the
// runtime in the composer picks a new task's tier and changes a task's;
// the task's top bar says when it is not the default, and when its executor
// runs it at a stricter tier than chosen. For Index tasks the chip offers
// modes like Claude Code's (permission.IndexModes), and a change reaches a
// running turn at its next tool call.

// defaultPermission is the tier new tasks get on this device.
func (s *Shell) defaultPermission() string {
	return permission.Norm(s.settings.DefaultPermission)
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

// permissionNow is tk's tier as the window has it, read off the UI thread.
func (s *Shell) permissionNow(tk *taskView) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return permission.Norm(tk.meta.Permission)
}

// indexTask reports whether tk, or the draft when tk is nil, runs on Index.
func (s *Shell) indexTask(v *wsView, tk *taskView) bool {
	if tk != nil {
		return alrt.NormalizeKind(tk.meta.RuntimeKind()) == alrt.KindIndex
	}
	kind := v.draftRuntime
	if kind == "" {
		kind = s.settings.RuntimeFor("")
	}
	return alrt.NormalizeKind(kind) == alrt.KindIndex
}

// permissionChip is the composer's tier picker. Raising a task to 完全放行
// asks once more. Another executor's task takes a change from its next
// turn, on a process of the tier's own; an Index task's session at once.
func (s *Shell) permissionChip(c *ui.Context, pal *palette, v *wsView, tk *taskView, fit composerFit) {
	t := c.Theme()
	cur := s.taskPermission(v, tk)
	name := permission.Labels[cur]
	chip := composerChip(c, pal, "perm-pick", "权限", false).Tooltip(name + "：" + permission.Hints[cur]).Shrink(0)
	ink := t.Text
	if cur == permission.Full {
		ink = t.Danger
		chip.Background(t.Danger.Alpha(0.1))
	}
	chip.Children(func() {
		ui.Icon(c, icShield).Size(14, 14).TextColor(ink).Shrink(0)
		// Its name while the foot has room, its sign alone after: the
		// tooltip and the menu still say which tier it is.
		if fit.permission {
			txt := ui.Text(c, name).FontSize(12).FontWeight(600).TextColor(ink).SingleLine().Ellipsis("…").MinWidth(0)
			if fit.nameMax > 0 {
				txt.MaxWidth(fit.nameMax)
			}
		}
		if fit.chevron {
			ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
		}
	})
	chip.PopoverMenuButton(func(mn *ui.Menu) {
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
			// What the tier means, beside its name: four tiers are not
			// self-explaining.
			label += " · " + permission.Hints[tier]
			if mn.Item(label).Radio(tier == cur).Chosen() {
				s.setPermission(v, tk, tier)
			}
		}
		if tk != nil && !s.indexTask(v, tk) {
			mn.Separator()
			mn.Item("这个执行者从下一轮起按新档位运行").Disabled(true)
		}
	})
}

// showsPermission reports whether a composer offers the tier picker at all: a
// terminal session, the user's own agent on their own account, has no tiers
// (ADR 0014), and neither has one being started in such a session.
func (s *Shell) showsPermission(v *wsView, tk *taskView) bool {
	if tk != nil {
		return !tk.isTerminal()
	}
	kind := v.draftRuntime
	if kind == "" {
		kind = s.settings.RuntimeFor("")
	}
	return !strings.HasPrefix(kind, draftTerminal)
}

// fullConfirm is the bar above the composer that asks once more before a
// task goes to 完全放行: in its own row, the composer's foot keeps its room.
func (s *Shell) fullConfirm(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	if tk == nil || !tk.confirmFull {
		return
	}
	t := c.Theme()
	ui.Row(c).Key("perm-full-bar").Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(radL).
		Background(t.Danger.Alpha(0.08)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, "切到「完全放行」？").FontSize(13).FontWeight(600).TextColor(t.Danger)
			ui.Text(c, permission.Hints[permission.Full]+"，直到你调回来。").FontSize(12).TextColor(pal.subtle)
		})
		if button(c, btnSecondary, "取消").Key("perm-full-cancel").Clicked() {
			tk.confirmFull = false
		}
		if button(c, btnDanger, "确认完全放行").Key("perm-full").Clicked() {
			tk.confirmFull = false
			s.applyPermission(v, tk, permission.Full)
		}
	})
}

// setPermission picks a draft's tier, or changes a task's; raising a task
// to 完全放行 waits for its confirmation.
func (s *Shell) setPermission(v *wsView, tk *taskView, tier string) {
	if tier == permission.Plan && s.taskPermission(v, tk) != permission.Plan {
		*v.workOptions(tk) = workOptions{beforePlan: s.taskPermission(v, tk)}
	}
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
	before := tk.meta.Permission
	if permission.Norm(before) != tier && tk.run != nil {
		tk.endWork("权限已更改，已停止自动执行")
	}
	tk.meta.Permission = tier
	if tier == permission.Workspace {
		tk.meta.Permission = ""
	}
	if s.isRemote() {
		// The task is the other device's: it saves the change and
		// switches its running session.
		rc := s.remote.activeClient
		if rc == nil {
			tk.meta.Permission, s.notice = before, "远程连接已断开"
			return
		}
		wsID, id := v.ws.ID, tk.meta.ID
		s.pushMode(tk, func(ctx context.Context, mode string) error {
			return rc.Call(ctx, mesh.MethodTaskPermissionSet, mesh.TaskPermissionRequest{WorkspaceID: wsID, TaskID: id, Permission: mode}, nil)
		}, func(mode string, err error) {
			// mode is normalized ("workspace"), the stored one is not ("").
			if permission.Norm(tk.meta.Permission) == mode {
				tk.meta.Permission = before
			}
			tk.err = "切换模式失败：" + describe(err)
		})
		return
	}
	s.saveTask(v, tk)
	if rt := tk.runtimeID; rt != "" && s.indexTask(v, tk) {
		// The running session switches now, from its next tool call.
		s.pushSessionMode(tk, rt, tk.meta.ID)
	}
}

// pushSessionMode switches the task's session on runtime rt to the task's
// mode, from its next tool call.
func (s *Shell) pushSessionMode(tk *taskView, rt, sid string) {
	s.pushMode(tk, func(ctx context.Context, mode string) error {
		return s.App.SetSessionMode(ctx, rt, sid, mode)
	}, func(_ string, err error) {
		tk.err = "切换模式没送到正在跑的会话，下一条消息时生效：" + describe(err)
	})
}

// pushMode sends tk's mode as it is when the send goes out, one send of
// the task's at a time: quick changes in a row end with the last one, never
// with an earlier one that overtook it. failed runs on the UI thread.
func (s *Shell) pushMode(tk *taskView, send func(ctx context.Context, mode string) error, failed func(mode string, err error)) {
	go func() {
		tk.modeSend.Lock()
		defer tk.modeSend.Unlock()
		mode := s.permissionNow(tk)
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		if err := send(ctx, mode); err != nil {
			s.post(func() { failed(mode, err) })
		}
	}()
}

// permissionPill is the task's tier in its top bar when it is not the
// default, and the tier it runs at when its executor could not keep to it.
func (s *Shell) permissionPill(c *ui.Context, pal *palette, tk *taskView) {
	want := permission.Norm(tk.meta.Permission)
	if tk.isTerminal() {
		return
	}
	if alrt.NormalizeKind(tk.meta.RuntimeKind()) == alrt.KindIndex {
		if got := s.App.IndexMode(tk.runtimeID, want); got != want {
			statusTag(c, pal, markWait, "组织上限是「"+permission.Labels[got]+"」，按「"+permission.Labels[got]+"」运行")
			return
		}
	} else if got := s.App.RuntimePermission(tk.runtimeID); got != "" && got != want {
		statusTag(c, pal, markWait, "执行者做不到「"+permission.Labels[want]+"」，按「"+permission.Labels[got]+"」运行")
		return
	}
	switch want {
	case permission.Full:
		statusTag(c, pal, markFail, "完全放行")
	case permission.ReadOnly, permission.Plan, permission.Ask, permission.AcceptEdits:
		statusTag(c, pal, markRest, permission.Labels[want])
	}
}

// permissionSettings is the 新任务的默认权限 row of the settings page.
// Making 完全放行 the default asks once more, as raising a task to it does.
func (s *Shell) permissionSettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, "权限", func() {
		prefRow(c, pal, "新任务的默认权限", "", func() {
			cur := s.defaultPermission()
			t := c.Theme()
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for _, tier := range []string{permission.ReadOnly, permission.Ask, permission.AcceptEdits, permission.Plan, permission.Workspace, permission.Full} {
						b := button(c, btnGhost, permission.Labels[tier]).Key("perm-default-" + tier)
						if tier == cur {
							// The chosen tier reads at a glance.
							tint := t.Accent
							if tier == permission.Full {
								tint = t.Danger
							}
							b.Background(tint.Alpha(0.14)).Border(1, tint.Alpha(0.5)).TextColor(tint)
						}
						if b.Clicked() && tier != cur {
							s.confirmDefaultFull = tier == permission.Full
							if !s.confirmDefaultFull {
								s.saveDefaultPermission(tier)
							}
						}
					}
				})
				if s.confirmDefaultFull {
					ui.Row(c).Key("perm-default-full-bar").Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(radL).
						Background(t.Danger.Alpha(0.08)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, "新任务默认「完全放行」？").FontSize(13).FontWeight(600).TextColor(t.Danger)
							ui.Text(c, "之后新建的任务"+permission.Hints[permission.Full]+"；插件发起的任务也能要这一档。").FontSize(12).TextColor(pal.subtle)
						})
						if button(c, btnSecondary, "取消").Key("perm-default-full-cancel").Clicked() {
							s.confirmDefaultFull = false
						}
						if button(c, btnDanger, "确认").Key("perm-default-full").Clicked() {
							s.confirmDefaultFull = false
							s.saveDefaultPermission(permission.Full)
						}
					})
				}
				ui.Text(c, permission.Hints[cur]).FontSize(12).TextColor(pal.subtle)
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

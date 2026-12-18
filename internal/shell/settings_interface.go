package shell

import (
	"fmt"
	"runtime"
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/appicon"
)

// The interface settings are this computer's, whichever device the window
// shows: they are about the window (deviceSettings, setInterface).

// The keys of the sidebar's and the rail's entries that are not a page's own.
const (
	navBoard       = "tasks"
	navAutomations = "automations"
	navHistory     = "history"
	navPlugins     = "plugins"
	navFeedback    = "feedback"
)

// navEntries are the entries that can be put away, as they stand from the top
// of the sidebar to the foot of the rail. Each is also in the palette
// (commands).
func (s *Shell) navEntries() []struct{ key, label, keywords string } {
	type entry = struct{ key, label, keywords string }
	out := []entry{
		{navBoard, tx("看板"), "board tasks"},
		{navAutomations, tx("自动化"), "automations"},
		{PageIssues, "Issue", "issues"},
	}
	if s.cloisterMember.joined() {
		out = append(out, entry{PageCloister, tx("连廊"), "cloister"})
	}
	return append(out,
		entry{navHistory, tx("历史"), "history"},
		entry{PageArtifacts, tx("成果"), "artifacts"},
		entry{navPlugins, tx("插件"), "plugins"},
		entry{pageSkills, tx("技能"), "skills"},
		entry{pageMCP, "MCP", "mcp"},
		entry{navFeedback, tx("反馈"), "feedback"},
	)
}

// navHidden reports whether the user put the entry key away.
func (s *Shell) navHidden(key string) bool {
	return slices.Contains(s.deviceSettings().Interface.HiddenNav, key)
}

func (s *Shell) setNavHidden(key string, hidden bool) {
	s.setInterface(func(o *app.InterfaceOptions) {
		list := slices.DeleteFunc(slices.Clone(o.HiddenNav), func(k string) bool { return k == key })
		if hidden {
			list = append(list, key)
		}
		o.HiddenNav = list
	})
}

const (
	sidebarNarrow = "narrow"
	sidebarWide   = "wide"
)

// sidebarWidth is the sidebar's width as chosen.
func (s *Shell) sidebarWidth() float32 {
	switch s.deviceSettings().Interface.SidebarWidth {
	case sidebarNarrow:
		return 224
	case sidebarWide:
		return 320
	}
	return sideW
}

// taskDetail is a sidebar task's second line: its state while it has one to
// say, else when it last changed, and the branch it works on.
func taskDetail(tk *taskView, st taskStatus) string {
	line := tx(st.word)
	if line == "" || st.mark == markRest || st.mark == markDone {
		line = when(tk.meta.UpdatedAt)
	}
	if wt := tk.meta.Worktree; wt != nil && wt.Branch != "" {
		line += " · " + wt.Branch
	}
	return line
}

// sideFirstShown opens the right column the first time a task is shown, when
// the user asked for that: with nothing in it, it shows the file tree. A
// window without room for it leaves it folded.
func (s *Shell) sideFirstShown(tk *taskView, st *sideState) {
	if tk == nil || st.met {
		return
	}
	st.met = true
	if s.deviceSettings().Interface.SideOpen && !st.narrow && !st.folded && !st.hasContent() && s.localFiles() {
		st.treeOn = true
	}
}

// interfaceToggle is a row with one switch, called name.
func (s *Shell) interfaceToggle(c *ui.Context, pal *palette, label, hint, name string, on bool, set func(*app.InterfaceOptions, bool)) {
	prefRow(c, pal, label, hint, func() {
		if toggle(c, &on).Label(name).Changed() {
			s.setInterface(func(o *app.InterfaceOptions) { set(o, on) })
		}
	})
}

// interfaceSettings draws the 界面 and 确认提示 settings, at the foot of 外观.
func (s *Shell) interfaceSettings(c *ui.Context, pal *palette) {
	o := s.deviceSettings().Interface

	settingsGroup(c, pal, tx("界面"), func() {
		prefRow(c, pal, tx("侧栏宽度"), "", func() {
			widths := []string{sidebarNarrow, "", sidebarWide}
			cur := max(slices.Index(widths, o.SidebarWidth), 0)
			if segmentPick(c, pal, "sidebar-width", tx("侧栏宽度"), &cur, tx("窄"), tx("标准"), tx("宽")) {
				s.setInterface(func(o *app.InterfaceOptions) { o.SidebarWidth = widths[cur] })
			}
		})
		prefRow(c, pal, tx("任务条目"), tx("详细会多一行，显示状态或时间，以及分支"), func() {
			cur := boolIndex(o.TaskDetail)
			if segmentPick(c, pal, "task-detail", tx("任务条目"), &cur, tx("简洁"), tx("详细")) {
				s.setInterface(func(o *app.InterfaceOptions) { o.TaskDetail = cur == 1 })
			}
		})
		s.interfaceToggle(c, pal, tx("默认展开右栏"), tx("第一次打开任务时，在右侧显示文件树"), tx("打开任务时展开右栏"), o.SideOpen,
			func(o *app.InterfaceOptions, on bool) { o.SideOpen = on })
		prefRow(c, pal, tx("标签切换顺序"), tx("按 Ctrl+Tab 切换主区标签时的顺序"), func() {
			cur := boolIndex(o.TabsInOrder)
			if segmentPick(c, pal, "tab-order", tx("标签切换顺序"), &cur, tx("最近使用"), tx("标签位置")) {
				s.setInterface(func(o *app.InterfaceOptions) { o.TabsInOrder = cur == 1 })
			}
		})
		if s.localFiles() {
			prefRow(c, pal, tx("被 Git 忽略的文件"), tx("在文件树里显示"), func() {
				on := !s.settings.Files.HideIgnored
				if toggle(c, &on).Label(tx("显示被 Git 忽略的文件")).Changed() {
					st := s.settings
					st.Files.HideIgnored = !on
					s.settings = st
					s.saveSettings(st)
				}
			})
		}
		if s.usageHere() {
			prefRow(c, pal, tx("额度百分比"), tx("底部状态栏和账号页里的额度"), func() {
				ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					cur := boolIndex(o.UsageLeft)
					if segmentPick(c, pal, "usage-left", tx("额度百分比"), &cur, tx("已用"), tx("剩余")) {
						s.setInterface(func(o *app.InterfaceOptions) { o.UsageLeft = cur == 1 })
					}
					if smallButton(c, btnGhost, tx("选择状态栏显示哪些")).Clicked() {
						s.cliOpen(usageBar)
					}
				})
			})
		}
	})

	entries := s.navEntries()
	hidden := 0
	for _, e := range entries {
		if s.navHidden(e.key) {
			hidden++
		}
	}
	summary := tx("全部显示")
	if hidden > 0 {
		summary = fmt.Sprintf(tx("隐藏了 %d 个"), hidden)
	}
	s.collapsibleGroup(c, pal, "look:nav", tx("侧栏入口"), summary, false, func() {
		ui.Text(c, tx("隐藏的入口仍可以用命令面板和快捷键打开。")).FontSize(12).TextColor(pal.subtle).Padding(12, 16, 4)
		for _, e := range entries {
			prefRowKey(c, pal, "nav:"+e.key, e.label, "", func() {
				on := !s.navHidden(e.key)
				if toggle(c, &on).Label(tx("显示入口 ") + e.label).Changed() {
					s.setNavHidden(e.key, !on)
				}
			})
		}
	})

	if s.ApplyPresence != nil {
		settingsGroup(c, pal, tx("窗口与图标"), func() {
			prefRow(c, pal, tx("关闭窗口时"), tx("留在后台时，任务会继续运行"), func() {
				cur := boolIndex(o.CloseQuits)
				if segmentPick(c, pal, "close-window", tx("关闭窗口时"), &cur, tx("留在后台"), tx("退出 Alcove")) {
					s.setInterface(func(o *app.InterfaceOptions) { o.CloseQuits = cur == 1 })
				}
			})
			if runtime.GOOS == "darwin" {
				s.interfaceToggle(c, pal, tx("菜单栏图标"), tx("隐藏后，可以点 Dock 图标打开窗口"), tx("显示菜单栏图标"), !o.HideMenuBarIcon,
					func(o *app.InterfaceOptions, on bool) { o.HideMenuBarIcon = !on })
			}
			prefRow(c, pal, tx("应用图标"), tx("Alcove 运行时使用的图标"), func() { s.appIconPick(c, pal, o.AppIcon) })
		})
	}

	s.confirmSettings(c, pal, o.Confirm)
}

func boolIndex(b bool) int {
	if b {
		return 1
	}
	return 0
}

// usageHere reports whether the quotas are shown: those of this computer.
func (s *Shell) usageHere() bool { return s.App != nil && s.App.CLI != nil }

// appIconPick shows the icon in each style, to choose one.
func (s *Shell) appIconPick(c *ui.Context, pal *palette, cur string) {
	if !appicon.Known(cur) {
		cur = appicon.Default
	}
	if s.iconPreviews == nil {
		s.iconPreviews = map[string]*ui.Bitmap{}
	}
	ui.Row(c).Gap(8).Children(func() {
		for _, o := range []struct{ style, label string }{
			{appicon.Default, tx("深色")}, {appicon.Light, tx("浅色")}, {appicon.Blue, tx("蓝色")},
		} {
			img := s.iconPreviews[o.style]
			if img == nil {
				img = ui.NewBitmap(appicon.Preview(o.style))
				s.iconPreviews[o.style] = img
			}
			label := tx("应用图标") + " " + o.label
			b := ui.Box(c).Key("app-icon:"+o.style).Size(56, 56).Padding(4).Radius(radL).Border(1, ui.Transparent).
				Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(o.label).Transition(fade)
			switch {
			case cur == o.style:
				b.Background(pal.selected).BorderColor(c.Theme().Accent)
			case b.Hovered():
				b.Background(pal.hover)
			}
			b.Children(func() { ui.Image(c, img).Fit(ui.Contain).Size(46, 46) })
			if b.Clicked() && cur != o.style {
				s.setInterface(func(opts *app.InterfaceOptions) { opts.AppIcon = o.style })
			}
		}
	})
}

// confirmRow is one question that can be turned on and off.
type confirmRow struct {
	label, hint, keywords string
	asks                  func(app.ConfirmOptions) bool
	set                   func(*app.ConfirmOptions, bool)
}

func confirmRows() []confirmRow {
	return []confirmRow{
		{tx("结束正在运行的会话"), tx("在资源管理器或运行时列表里结束时"), "结束 停止 运行 会话 end session stop running",
			func(o app.ConfirmOptions) bool { return !o.SkipEndSession },
			func(o *app.ConfirmOptions, on bool) { o.SkipEndSession = !on }},
		{tx("关闭固定标签"), tx("右键主区标签可以固定它"), "固定标签 关闭 close pinned tab",
			func(o app.ConfirmOptions) bool { return !o.SkipPinnedTab },
			func(o *app.ConfirmOptions, on bool) { o.SkipPinnedTab = !on }},
		{tx("移除任务"), tx("不询问时，移除后几秒内可以撤销"), "删除会话 移除任务 delete chat task",
			func(o app.ConfirmOptions) bool { return o.AskRemoveTask },
			func(o *app.ConfirmOptions, on bool) { o.AskRemoveTask = on }},
		{tx("移除带独立副本的任务"), tx("关闭后，副本里还有没合并的内容或本地文件时仍会询问"), "工作树 副本 删除 delete worktree", // ui-word: 搜索词
			func(o app.ConfirmOptions) bool { return !o.SkipCleanCopy },
			func(o *app.ConfirmOptions, on bool) { o.SkipCleanCopy = !on }},
		{tx("移除工作区"), tx("含有独立副本的工作区总会询问"), "删除工作区 delete workspace",
			func(o app.ConfirmOptions) bool { return o.AskRemoveWorkspace },
			func(o *app.ConfirmOptions, on bool) { o.AskRemoveWorkspace = on }},
		{tx("删除成果"), tx("已经发布到网上的成果总会询问"), "删除成果 delete artifact",
			func(o app.ConfirmOptions) bool { return !o.SkipDeleteArtifact },
			func(o *app.ConfirmOptions, on bool) { o.SkipDeleteArtifact = !on }},
		{tx("删除自动化"), "", "删除自动化 delete automation",
			func(o app.ConfirmOptions) bool { return !o.SkipDeleteAutomation },
			func(o *app.ConfirmOptions, on bool) { o.SkipDeleteAutomation = !on }},
	}
}

func (s *Shell) confirmSettings(c *ui.Context, pal *palette, o app.ConfirmOptions) {
	rows := confirmRows()
	asking := 0
	for _, r := range rows {
		if r.asks(o) {
			asking++
		}
	}
	s.collapsibleGroup(c, pal, "look:confirm", tx("确认提示"), fmt.Sprintf(tx("%d 项会先询问"), asking), false, func() {
		ui.Row(c).Padding(12, 16, 4).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("打开后，操作前会先问一下。强推和丢弃没提交的改动总会询问。")).FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0)
			if o != (app.ConfirmOptions{}) && smallButton(c, btnSecondary, tx("恢复默认询问")).Clicked() {
				s.setInterface(func(o *app.InterfaceOptions) { o.Confirm = app.ConfirmOptions{} })
			}
		})
		for _, r := range rows {
			prefRow(c, pal, r.label, r.hint, func() {
				on := r.asks(o)
				if toggle(c, &on).Label(tx("先询问 ") + r.label).Changed() {
					s.setInterface(func(o *app.InterfaceOptions) { r.set(&o.Confirm, on) })
				}
			})
		}
	})
}

// interfaceSettingRows indexes what interfaceSettings draws.
func (s *Shell) interfaceSettingRows(add settingIndex) {
	row := func(fold, label, keywords string) { add(fold, label, label, keywords) }
	row("", tx("侧栏宽度"), "侧栏 宽度 窄 宽 sidebar width")
	row("", tx("任务条目"), "侧栏 任务 卡片 样式 详细 简洁 task card style")
	row("", tx("默认展开右栏"), "右栏 右侧面板 文件树 默认 right sidebar panel open")
	row("", tx("标签切换顺序"), "标签 切换 最近使用 位置 ctrl tab recent order")
	if s.localFiles() {
		row("", tx("被 Git 忽略的文件"), "文件树 隐藏 显示 gitignore ignored files")
	}
	if s.usageHere() {
		row("", tx("额度百分比"), "用量 额度 已用 剩余 状态栏 usage percentage remaining used")
	}
	add("look:nav", "look:nav", tx("侧栏入口"), "侧栏 入口 隐藏 显示 sidebar navigation hide")
	for _, e := range s.navEntries() {
		add("look:nav", "nav:"+e.key, tx("侧栏入口")+" · "+e.label, "侧栏 入口 隐藏 显示 sidebar hide "+e.keywords)
	}
	if s.ApplyPresence != nil {
		row("", tx("关闭窗口时"), "关闭 退出 托盘 菜单栏 后台 close window quit tray")
		if runtime.GOOS == "darwin" {
			row("", tx("菜单栏图标"), "菜单栏 图标 隐藏 menu bar icon")
		}
		row("", tx("应用图标"), "图标 Dock 任务栏 app icon")
	}
	add("look:confirm", "look:confirm", tx("确认提示"), "确认 询问 不再询问 confirm ask")
	for _, r := range confirmRows() {
		row("look:confirm", r.label, "确认 询问 "+r.keywords)
	}
}

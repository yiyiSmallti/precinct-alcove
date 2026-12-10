package shell

import (
	"fmt"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// 任务页右边的唯一栏位：浏览器、文件、终端、改动、分工、后台、摘要都在
// 这里打开，不再各自占一块。栏里没打开任何东西时是一列菜单（图标 + 名字
// + 快捷键，有的带一行小字）；点一项就在这个栏里打开它，栏顶一排标签，
// 可以开多个、切换、关掉，关到最后一个回到菜单。标题栏的右栏开关控制整
// 个栏的显隐，窄窗口下栏盖在对话上方。
//
// 每个任务记住自己打开了哪些面板、当前是哪个标签、栏是否收起；新任务页
// 用工作区自己的一份。面板里的内容沿用各处的组件（文件树、预览、diff、
// 浏览器、分工卡片、终端），这里只换容器。

// sidePanel names a panel the column can show.
type sidePanel string

const (
	sideChanges    sidePanel = "changes"
	sideBrowser    sidePanel = "browser"
	sideFiles      sidePanel = "files"
	sideTerminal   sidePanel = "terminal"
	sideFengong    sidePanel = "fengong"
	sideBackground sidePanel = "background"
	sideSummary    sidePanel = "summary"
)

// sideState is what a task remembers of the column.
type sideState struct {
	open   []sidePanel // the panels opened, in the order they were opened
	cur    sidePanel   // the tab shown; "" while none is open
	folded bool        // the column is folded away
	// float is set while the column covers the page, and narrow while the
	// window has no room for it beside the conversation (said when it is
	// laid out). A narrow window does not cover the page until the column
	// is asked for; a press outside it or Escape takes it away again.
	float  bool
	narrow bool
}

// sidePanelW is the column's width; sideConv the least room the conversation
// keeps beside it: narrower than both, the column covers the page.
const (
	sidePanelW float32 = 320
	sideConv   float32 = 460
)

// isOpen reports whether p is open in the column.
func (st *sideState) isOpen(p sidePanel) bool {
	for _, q := range st.open {
		if q == p {
			return true
		}
	}
	return false
}

// show opens p, brings it to the front and unfolds the column.
func (st *sideState) show(p sidePanel) {
	if !st.isOpen(p) {
		st.open = append(st.open, p)
	}
	st.cur = p
	st.folded = false
	st.float = true
}

// hide folds the column away, wherever it shows.
func (st *sideState) hide() { st.folded, st.float = true, false }

// close shuts p; the tab before it comes to the front, and the last tab
// closed leaves the menu.
func (st *sideState) close(p sidePanel) {
	kept := st.open[:0]
	for _, q := range st.open {
		if q != p {
			kept = append(kept, q)
		}
	}
	st.open = kept
	if st.cur != p {
		return
	}
	st.cur = ""
	if len(st.open) > 0 {
		st.cur = st.open[len(st.open)-1]
	}
}

// sideOf is the column's state for what the workspace shows: the current
// task's, or the workspace's own on the new-task page.
func (s *Shell) sideOf(v *wsView) *sideState {
	if v == nil {
		return nil
	}
	if tk := v.tasks[v.current]; tk != nil {
		return &tk.side
	}
	return &v.homeSide
}

// sideShown reports whether the column shows: beside the conversation, or
// over it once it was asked for in a window too narrow for both.
func (s *Shell) sideShown(v *wsView) bool {
	st := s.sideOf(v)
	if st == nil || st.folded {
		return false
	}
	return !st.narrow || st.float
}

// browsing reports whether the workspace's browser page is on screen: it
// is, while the column shows it. paneChanged reads it to tell the app what
// the workspace's page shows.
func (s *Shell) browsing(v *wsView) bool {
	st := s.sideOf(v)
	return s.sideShown(v) && st.cur == sideBrowser
}

// sideChanged tells the app when the browser's page came to the screen or
// left it: was is what browsing said before the change.
func (s *Shell) sideChanged(v *wsView, was bool) {
	if v != nil && was != s.browsing(v) {
		s.paneChanged(v.ws.ID)
	}
}

// sideShow opens p in the workspace's column and brings it to the front.
// It runs on the UI thread.
func (s *Shell) sideShow(v *wsView, p sidePanel) {
	st := s.sideOf(v)
	if st == nil {
		return
	}
	was := s.browsing(v)
	st.show(p)
	s.sideOpened(v, p)
	s.sideChanged(v, was)
}

// sideOpened does what opening a panel needs beyond the state: the
// browser's page is made when it has none yet.
func (s *Shell) sideOpened(v *wsView, p sidePanel) {
	if p != sideBrowser || s.browsers[v.ws.ID] != nil {
		return
	}
	ws := v.ws.ID
	go func() {
		if _, err := s.browserTab(ws, true); err != nil {
			s.post(func() { s.notice = err.Error() })
		}
	}()
}

// sideEntry is one line of the menu.
type sideEntry struct {
	panel sidePanel
	name  string
	icon  *ui.SVG
	key   string // the shortcut's letter
	shift bool
	info  string // the small print beside the name
	show  bool   // a panel with nothing to show here is not listed
	why   string // set when it is listed but cannot be opened: the reason
}

func sideName(p sidePanel) string {
	switch p {
	case sideChanges:
		return "改动"
	case sideBrowser:
		return "浏览器"
	case sideFiles:
		return "文件"
	case sideTerminal:
		return "终端"
	case sideFengong:
		return "分工"
	case sideBackground:
		return "后台"
	case sideSummary:
		return "摘要"
	}
	return string(p)
}

func sideIcon(p sidePanel) *ui.SVG {
	switch p {
	case sideChanges:
		return icPencil
	case sideBrowser:
		return icGlobe
	case sideFiles:
		return icFolder
	case sideTerminal:
		return icTerminal
	case sideFengong:
		return icBranch
	case sideBackground:
		return icReload
	case sideSummary:
		return icList
	}
	return icFile
}

func sideKey(p sidePanel) (string, bool) {
	switch p {
	case sideChanges:
		return "D", true
	case sideBrowser:
		return "B", true
	case sideFiles:
		return "F", true
	case sideTerminal:
		return "J", false
	case sideFengong:
		return "G", true
	case sideBackground:
		return "K", true
	case sideSummary:
		return "I", true
	}
	return "", false
}

// railRunning counts the commands the task runs in the background now.
func railRunning(v *wsView, tk *taskView) int {
	waiting := waitingAnswer(v, tk)
	n := 0
	for _, e := range tk.session.Entries {
		if e.Busy() && commandTool(e.ToolName) && !waiting[e] {
			n++
		}
	}
	return n
}

// sideEntries is the menu: what the column can show for this page. A panel
// with nothing to show here is not listed; one that is listed but cannot be
// opened says why.
func (s *Shell) sideEntries(v *wsView, tk *taskView) []sideEntry {
	browser := sideEntry{panel: sideBrowser, name: "浏览器", icon: icGlobe, show: true}
	files := sideEntry{panel: sideFiles, name: "文件", icon: icFolder, show: true}
	if tk == nil {
		return []sideEntry{browser, files}
	}
	ch := changesIn(tk.session.Entries)
	changes := sideEntry{panel: sideChanges, name: "改动", icon: icPencil, show: true}
	if n := len(ch.files); n == 0 {
		changes.why = "这个任务还没有改动"
	} else {
		changes.info = fmt.Sprintf("%d 个文件 +%d −%d", n, ch.added, ch.removed)
	}
	running := railRunning(v, tk)
	background := sideEntry{panel: sideBackground, name: "后台", icon: icReload, show: true}
	if running == 0 {
		background.why = "没有正在运行的命令"
	} else {
		background.info = fmt.Sprintf("%d 个正在运行", running)
	}
	summary := sideEntry{panel: sideSummary, name: "摘要", icon: icList, show: true}
	out := []sideEntry{changes, browser, files}
	if tk.isTerminal() {
		term := sideEntry{panel: sideTerminal, name: "终端", icon: icTerminal, show: true}
		if !s.sideTerminalFree(v, tk) {
			term.why = "终端正在页面上显示"
		}
		out = append(out, term)
	}
	if agents := subagents(tk); len(agents) > 0 {
		run, wait := 0, 0
		for _, e := range agents {
			switch m, _ := v.subagentState(e); m {
			case markRun:
				run++
			case markWait:
				wait++
			}
		}
		out = append(out, sideEntry{panel: sideFengong, name: "分工", icon: icBranch, show: true,
			info: fmt.Sprintf("%d 个子代理", len(agents)) + subagentBrief(run, wait)})
	}
	return append(out, background, summary)
}

// subagentBrief says what the subagents are doing in a few words, "" when
// none is at work or waiting.
func subagentBrief(run, wait int) string {
	switch {
	case run > 0 && wait > 0:
		return fmt.Sprintf("，%d 个在跑，%d 个等你", run, wait)
	case run > 0:
		return fmt.Sprintf("，%d 个在跑", run)
	case wait > 0:
		return fmt.Sprintf("，%d 个等你", wait)
	}
	return ""
}

// sideUsable reports whether p can be opened here.
func (s *Shell) sideUsable(v *wsView, tk *taskView, p sidePanel) bool {
	for _, e := range s.sideEntries(v, tk) {
		if e.panel == p {
			return e.show && e.why == ""
		}
	}
	return false
}

// sideShortcut is a key that opens p in the column, or brings it to the
// front; pressed again while it shows, it folds the column away. It works
// anywhere on a workspace's page.
func (s *Shell) sideShortcut(c *ui.Context, mods ui.Modifiers, key ui.Key, p sidePanel) bool {
	if !c.Shortcut(mods, key) {
		return false
	}
	v := s.pageView()
	if v == nil || s.page != pageWS+v.ws.ID {
		return true
	}
	tk := v.tasks[v.current]
	if !s.sideUsable(v, tk, p) {
		return true
	}
	st := s.sideOf(v)
	was := s.browsing(v)
	if s.sideShown(v) && st.cur == p {
		st.hide()
	} else {
		st.show(p)
		s.sideOpened(v, p)
	}
	s.sideChanged(v, was)
	return true
}

// sideToggleButton is the title bar's switch for the whole column.
func (s *Shell) sideToggleButton(c *ui.Context, pal *palette, v *wsView) {
	st := s.sideOf(v)
	if st == nil {
		return
	}
	shown := s.sideShown(v)
	label := "显示右栏"
	if shown {
		label = "收起右栏"
	}
	b := iconButton(c, pal, icPanel, label, shown)
	if b.Clicked() {
		was := s.browsing(v)
		if shown {
			st.hide()
		} else {
			st.folded, st.float = false, true
		}
		s.sideChanged(v, was)
	}
	if !st.narrow || !s.sideShown(v) {
		return
	}
	// A window too narrow for both: the column hangs under the switch and
	// covers the page.
	tk := v.tasks[v.current]
	if tk != nil {
		s.refreshPR(v, tk)
	}
	_, h := c.Size()
	ui.PopoverBase(c, b, &st.float, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(b, ui.AnchorBottomRight, ui.AnchorTopRight).
			Margin(6, 0, 0, 0).Width(sidePanelW).Height(max(320, h-64-6-12)).Clip())
		ui.Column(c).Key("side-panel").Grow(1).MinHeight(0).Children(func() {
			s.sideContent(c, pal, v, tk, st)
		})
	})
}

// sideRoom reports whether the page has room for the conversation and the
// column side by side: the window's gutters, the sidebar and the sheet's
// own edges take their room first.
func sideRoom(c *ui.Context) bool {
	w, _ := c.Size()
	return w-2*gutter-sideW-gutter >= sideConv+sidePanelW
}

// sideColumn lays a page with its body and, beside it, the column; folded
// away, the body keeps the page. In a window too narrow for both, the
// column covers the body once it is asked for: a press outside it or
// Escape takes it away.
func (s *Shell) sideColumn(c *ui.Context, pal *palette, v *wsView, tk *taskView, body func()) {
	st := s.sideOf(v)
	if st == nil {
		body()
		return
	}
	st.narrow = !sideRoom(c)
	if st.narrow {
		// No room for both: the switch in the title bar carries the column
		// over the page (sideToggleButton).
		body()
		return
	}
	st.float = false
	if !s.sideShown(v) {
		body()
		return
	}
	if tk != nil {
		s.refreshPR(v, tk)
	}
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(body)
		ui.Column(c).Key("side-panel").Width(sidePanelW).Shrink(0).MinHeight(0).Background(pal.canvas).
			BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
			s.sideContent(c, pal, v, tk, st)
		})
	})
}

// sideContent is what the column shows: the tabs of the open panels over
// the one in front, or the menu when none is open.
func (s *Shell) sideContent(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	if len(st.open) == 0 {
		s.sideMenu(c, pal, v, tk, st)
		return
	}
	s.sideTabs(c, pal, v, tk, st)
	s.sideBody(c, pal, v, tk, st)
}

// sideMenu is the column with nothing open: one list in the middle, each
// line an icon, a name, what there is to say about it in small print, and
// its shortcut at the end.
func (s *Shell) sideMenu(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	t := c.Theme()
	ui.Column(c).Key("side-menu").Grow(1).MinHeight(0).Padding(16, 12).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Column(c).Width(272).MaxWidthPercent(100).Gap(2).Children(func() {
			for _, e := range s.sideEntries(v, tk) {
				if !e.show {
					continue
				}
				usable := e.why == ""
				key, shift := sideKey(e.panel)
				hint := keyHint(key, shift)
				r := ui.Row(c).Key("side-menu:"+string(e.panel)).Height(42).Gap(10).Padding(0, 10).AlignItems(ui.Center).Radius(9).
					Label(e.name).Tooltip(e.name + "（" + hint + "）")
				if usable {
					r.Cursor(ui.CursorPointer).Focusable().Transition(fade)
					if r.Hovered() {
						r.Background(pal.hover)
					}
				} else {
					r.Opacity(0.55)
				}
				r.Children(func() {
					ui.Icon(c, e.icon).Size(16, 16).TextColor(t.TextMuted).Shrink(0)
					ui.Column(c).Gap(1).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, e.name).FontSize(13.5).SingleLine().Shrink(0)
						small := e.info
						if !usable {
							small = e.why
						}
						if small != "" {
							ui.Text(c, small).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
						}
					})
					if hint != "" {
						ui.Text(c, hint).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").SingleLine().Shrink(0)
					}
				})
				if usable && r.Clicked() {
					was := s.browsing(v)
					st.show(e.panel)
					s.sideOpened(v, e.panel)
					s.sideChanged(v, was)
				}
			}
		})
	})
}

// sideTabs is the row of open panels at the top of the column: each tab
// switches to its panel and closes it; the switch at the end folds the
// whole column away.
func (s *Shell) sideTabs(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	t := c.Theme()
	ui.Row(c).Key("side-tabs").Height(40).Shrink(0).Padding(0, 6).Gap(2).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		for _, p := range st.open {
			p := p
			name := sideName(p)
			sel := p == st.cur
			ui.Row(c).Key("side-tab:" + string(p)).Height(28).Gap(2).AlignItems(ui.Center).Radius(7).Children(func() {
				tab := ui.Row(c).Key("side-tab-open:"+string(p)).Height(28).Gap(6).Padding(0, 4, 0, 8).AlignItems(ui.Center).Radius(7).
					Cursor(ui.CursorPointer).Focusable().Label(name).Tooltip(name).Transition(fade)
				if sel {
					tab.Background(pal.selected)
				} else if tab.Hovered() {
					tab.Background(pal.hover)
				}
				tab.Children(func() {
					col := t.TextMuted
					if sel {
						col = t.Text
					}
					ui.Icon(c, sideIcon(p)).Size(13, 13).TextColor(col).Shrink(0)
					ui.Text(c, name).FontSize(12.5).FontWeight(550).SingleLine().Shrink(0)
					switch p {
					case sideChanges:
						if tk != nil {
							ch := changesIn(tk.session.Entries)
							changeStat(c, pal, pal.content, ch.added, ch.removed)
						}
					case sideBackground:
						if tk != nil {
							if n := railRunning(v, tk); n > 0 {
								ui.Text(c, fmt.Sprintf("%d 个正在运行", n)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Shrink(0)
							}
						}
					}
				})
				if tab.Clicked() && !sel {
					was := s.browsing(v)
					st.cur = p
					s.sideChanged(v, was)
				}
				if smallIconButton(c, pal, icClose, "关闭「"+name+"」").Clicked() {
					was := s.browsing(v)
					st.close(p)
					s.sideChanged(v, was)
				}
			})
		}
		ui.Spacer(c)
		// What is not open yet is one click away, as in the menu.
		iconButton(c, pal, icPlus, "打开面板", false).PopoverMenuButton(func(m *ui.Menu) {
			any := false
			for _, e := range s.sideEntries(v, tk) {
				if !e.show || st.isOpen(e.panel) {
					continue
				}
				any = true
				if m.Item(e.name).Disabled(e.why != "").Chosen() {
					was := s.browsing(v)
					st.show(e.panel)
					s.sideOpened(v, e.panel)
					s.sideChanged(v, was)
				}
			}
			if !any {
				m.Item("没有别的面板可开").Disabled(true)
			}
		})
		if iconButton(c, pal, icHide, "收起右栏", false).Clicked() {
			was := s.browsing(v)
			st.hide()
			s.sideChanged(v, was)
		}
	})
}

// sideBody is the panel in front.
func (s *Shell) sideBody(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	switch st.cur {
	case sideBrowser:
		s.browserPanel(c, pal, v)
	case sideFiles:
		s.sideFiles(c, pal, v, tk)
	case sideChanges:
		s.sideChanges(c, pal, v, tk)
	case sideTerminal:
		s.sideTerminal(c, pal, v, tk)
	case sideFengong:
		s.sideFengong(c, pal, v, tk)
	case sideBackground:
		s.sideBackground(c, pal, v, tk)
	case sideSummary:
		s.sideSummary(c, pal, v, tk)
	}
}

// sideFiles is the 文件 panel: the tree of the task's directory (the
// worktree's when it has one), and the preview of the file opened in it.
func (s *Shell) sideFiles(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	dir := v.ws.Dir
	if tk != nil {
		dir = taskDir(v, tk)
	}
	if v.filePreview != nil {
		s.filePreviewBody(c, pal, v)
		return
	}
	ui.Column(c).Key("side-files").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
		cardHead(c, pal, icFolder, "文件", func() {
			if iconButton(c, pal, icReload, "刷新文件", false).Size(26, 26).Clicked() {
				s.panels.dirs = nil
			}
			if s.Reveal != nil && iconButton(c, pal, icOpen, "在文件夹中显示", false).Size(26, 26).Clicked() {
				go s.Reveal(dir)
			}
		})
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(6).Children(func() { s.dirRows(c, pal, v.ws.ID, dir, 0) })
		})
		if tk == nil {
			s.homeLayerBar(c, pal, v)
		}
	})
}

// sideChanges is the 改动 panel: what the task changed and the way into
// its whole diff.
func (s *Shell) sideChanges(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ui.Scroll(c).Key("side-changes").Grow(1).Children(func() {
		ui.Column(c).Background(pal.content).Padding(14, 16).Children(func() {
			if tk.isTerminal() && tk.term != nil {
				s.terminalChanges(c, pal, v, tk)
				return
			}
			s.railChanges(c, pal, v, tk)
		})
	})
}

// sideBackground is the 后台 panel: the commands running now.
func (s *Shell) sideBackground(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ui.Scroll(c).Key("side-background").Grow(1).Children(func() {
		ui.Column(c).Background(pal.content).Padding(14, 16).Children(func() {
			if railRunning(v, tk) == 0 {
				railHead(c, pal, "后台", nil)
				ui.Text(c, "没有正在运行的命令").FontSize(12).TextColor(pal.subtle).Padding(2, 0)
				return
			}
			s.railBackground(c, pal, v, tk)
		})
	})
}

// sideSummary is the 摘要 panel: where the task runs and its pull request.
func (s *Shell) sideSummary(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ui.Scroll(c).Key("side-summary").Grow(1).Children(func() {
		ui.Column(c).Children(func() {
			railSection(c, pal, func() { s.railEnv(c, pal, v, tk) })
			if tk.isTerminal() && tk.term != nil {
				if prShown(tk) {
					railSection(c, pal, func() { s.prCard(c, pal, v, tk) })
				}
			} else if prShown(tk) {
				railSection(c, pal, func() { s.railPR(c, pal, tk) })
			}
			ui.Box(c).Height(6).Background(pal.canvas)
		})
	})
}

// sideFengong is the 分工 panel: the subagents the task started, one card
// each. The pull request and the changes are panels of their own now.
func (s *Shell) sideFengong(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	agents := subagents(tk)
	if len(agents) == 0 {
		ui.Column(c).Key("side-fengong").Grow(1).Background(pal.content).Padding(14, 16).Children(func() {
			ui.Text(c, "这个任务没有子代理").FontSize(12).TextColor(pal.subtle)
		})
		return
	}
	ui.Column(c).Key("side-fengong").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
		s.fengongHead(c, pal, v, agents)
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			ui.Scroll(c).Children(func() {
				ui.Column(c).Padding(2, 16, 16).Children(func() {
					s.fengongRoot(c, pal, v, tk)
					s.fengongKids(c, pal, v, tk, agents)
				})
			})
		})
	})
}

// sideTerminalFree reports whether the page leaves the terminal's screen
// to the column: a terminal session's own page shows it when its view is
// the terminal, or when the resident host's screen is on.
func (s *Shell) sideTerminalFree(v *wsView, tk *taskView) bool {
	if !tk.isTerminal() {
		return false
	}
	if tk.term != nil {
		return termView(tk) != viewTerminal
	}
	if s.showsHost() && tk.meta.Terminal != nil {
		return tk.meta.Terminal.Program != termsess.Shell && !tk.hostScreenOn
	}
	return false
}

// sideTerminal is the 终端 panel: the session's screen, while the page
// shows its conversation.
func (s *Shell) sideTerminal(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ui.Column(c).Key("side-terminal").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
		switch {
		case tk.term != nil && termView(tk) != viewTerminal:
			s.terminalPane(c, pal, v, tk)
		case s.showsHost() && tk.meta.Terminal != nil && !tk.hostScreenOn && tk.meta.Terminal.Program != termsess.Shell:
			hs := s.hostScreenFor(v, tk)
			switch {
			case hs.err != "":
				ui.Text(c, "看不到宿主上的终端："+hs.err).FontSize(12.5).TextColor(c.Theme().Danger).Padding(12, 16)
			case hs.term != nil:
				ui.Column(c).Key("side-hostterm:"+tk.meta.ID).Grow(1).MinHeight(0).Padding(6, 8).Children(func() {
					vterm.View(c, hs.term).Fill()
				})
			}
		default:
			ui.Text(c, "终端正在页面上显示").FontSize(12.5).TextColor(pal.subtle).Padding(14, 16)
		}
	})
}

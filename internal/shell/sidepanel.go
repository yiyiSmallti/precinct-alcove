package shell

import (
	"fmt"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// 任务页右边的唯一栏位：照 Eta 的做法，栏顶是一排固定标签，各有内容时
// 出现，默认打开「上下文」。标签有：上下文、改动、文件、浏览器、终端、
// 后台、待处理、分工。栏里只换容器，面板内容沿用各处的组件。
//
// 标题栏的右栏开关控制整栏显隐，窄窗口下栏盖在对话上方，按 Esc 收起。
// 栏宽可拖（320–720），每个任务记住自己的宽度和当前标签；打开文件预览时
// 自动加宽到够放文件树和预览。每个任务也记住自己有没有预览的文件。

// sidePanel names a tab of the column.
type sidePanel string

const (
	sideContext    sidePanel = "context" // 上下文
	sideChanges    sidePanel = "changes" // 改动
	sideFiles      sidePanel = "files"   // 文件
	sideBrowser    sidePanel = "browser" // 浏览器
	sideTerminal   sidePanel = "terminal"
	sideBackground sidePanel = "background"
	sidePending    sidePanel = "pending" // 待处理
	sideFengong    sidePanel = "fengong" // 分工
)

// sideState is what a task remembers of the column.
type sideState struct {
	cur    sidePanel // the tab in front
	folded bool      // the column is folded away
	// float is set while the column covers the page, and narrow while the
	// window has no room for it beside the conversation (said when it is
	// laid out). A narrow window does not cover the page until the column
	// is asked for; a press outside it or Escape folds it away.
	float  bool
	narrow bool
	// width is the column's width (0: sidePanelW), within sidePanelW and
	// sideColMax; treeW the file tree's width in the 文件 tab (0: 220),
	// treeFolded holds it as a narrow strip.
	width      float32
	treeW      float32
	treeFolded bool
	// filePreview is the file previewed in this task's 文件 tab, and
	// previewSeq/previewCancel invalidate an in-flight plugin preview when a
	// newer one or an explicit action supersedes it.
	filePreview   *filePreviewState
	previewSeq    uint64
	previewCancel func()
}

// The column's width at rest and the widest it drags to; the least room the
// conversation keeps beside it. Narrower than both, the column covers the
// page.
const (
	sidePanelW float32 = 320
	sideColMax float32 = 720
	sideConv   float32 = 460
	sideTreeW  float32 = 220
)

// show brings p to the front and unfolds the column; a narrow window covers
// the page with it.
func (st *sideState) show(p sidePanel) {
	st.cur = p
	st.folded = false
	if st.narrow {
		st.float = true
	}
}

// hide folds the column away, wherever it shows.
func (st *sideState) hide() { st.folded, st.float = true, false }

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

// previewOf is the file previewed in what the workspace shows, nil when none.
func (s *Shell) previewOf(v *wsView) *filePreviewState {
	st := s.sideOf(v)
	if st == nil {
		return nil
	}
	return st.filePreview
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
	s.sideShowTask(v, v.tasks[v.current], p)
}

// sideShowTask opens p in tk's column of the workspace.
func (s *Shell) sideShowTask(v *wsView, tk *taskView, p sidePanel) {
	if v == nil {
		return
	}
	st := &v.homeSide
	if tk != nil {
		st = &tk.side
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

// sideName is a tab's name.
func sideName(p sidePanel) string {
	switch p {
	case sideContext:
		return "上下文"
	case sideChanges:
		return "改动"
	case sideFiles:
		return "文件"
	case sideBrowser:
		return "浏览器"
	case sideTerminal:
		return "终端"
	case sideBackground:
		return "后台"
	case sidePending:
		return "待处理"
	case sideFengong:
		return "分工"
	}
	return string(p)
}

// sideIcon is a tab's icon.
func sideIcon(p sidePanel) *ui.SVG {
	switch p {
	case sideContext:
		return icList
	case sideChanges:
		return icPencil
	case sideFiles:
		return icFolder
	case sideBrowser:
		return icGlobe
	case sideTerminal:
		return icTerminal
	case sideBackground:
		return icReload
	case sidePending:
		return icInbox
	case sideFengong:
		return icBranch
	}
	return icFile
}

// sideKey is a tab's shortcut letter, and whether it takes shift.
func sideKey(p sidePanel) (key string, shift bool) {
	switch p {
	case sideContext:
		return "I", true
	case sideChanges:
		return "D", true
	case sideFiles:
		return "F", true
	case sideBrowser:
		return "B", true
	case sideTerminal:
		return "J", false
	case sideBackground:
		return "K", true
	case sidePending:
		return "P", true
	case sideFengong:
		return "G", true
	}
	return "", false
}

// railRunning counts the commands the task runs in the background now.
func railRunning(v *wsView, tk *taskView) int {
	if tk == nil {
		return 0
	}
	waiting := waitingAnswer(v, tk)
	n := 0
	for _, e := range tk.session.Entries {
		if e.Busy() && commandTool(e.ToolName) && !waiting[e] {
			n++
		}
	}
	return n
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

// pendingCount is how many decisions a task waits on the user for: its own
// approvals and questions, and its subagents'.
func pendingCount(v *wsView, tk *taskView) int {
	as, qs := v.pending(tk)
	return len(as) + len(qs)
}

// stepsOf is how many steps a task has taken: its tool calls.
func stepsOf(tk *taskView) int {
	if tk == nil {
		return 0
	}
	n := 0
	for _, e := range tk.session.Entries {
		if e.Kind == events.Tool {
			n++
		}
	}
	return n
}

// sideChangeFiles is how many files the task changed: the terminal's git
// status for a terminal session, its tool calls' files otherwise.
func sideChangeFiles(v *wsView, tk *taskView) int {
	if tk == nil {
		return 0
	}
	if tk.isTerminal() && tk.term != nil {
		return len(tk.term.changes)
	}
	return len(changesIn(tk.session.Entries).files)
}

// sideTabsFor is the column's tabs for this page, in order: only those with
// something to show. 上下文 and 文件 are always there.
func (s *Shell) sideTabsFor(v *wsView, tk *taskView) []sidePanel {
	out := []sidePanel{sideContext}
	if sideChangeFiles(v, tk) > 0 {
		out = append(out, sideChanges)
	}
	out = append(out, sideFiles, sideBrowser)
	if tk != nil && tk.isTerminal() && s.sideTerminalFree(v, tk) {
		out = append(out, sideTerminal)
	}
	if railRunning(v, tk) > 0 {
		out = append(out, sideBackground)
	}
	if pendingCount(v, tk) > 0 {
		out = append(out, sidePending)
	}
	if tk != nil && len(subagents(tk)) > 0 {
		out = append(out, sideFengong)
	}
	return out
}

// sideUsable reports whether p is a tab of the column here.
func (s *Shell) sideUsable(v *wsView, tk *taskView, p sidePanel) bool {
	for _, q := range s.sideTabsFor(v, tk) {
		if q == p {
			return true
		}
	}
	return false
}

// sideShortcut is a key that brings p to the front; pressed again while it
// shows, it folds the column away. It works anywhere on a workspace's page.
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
	// covers the page; Escape or a press outside folds it away.
	tk := v.tasks[v.current]
	if tk != nil {
		s.refreshPR(v, tk)
	}
	w, h := c.Size()
	pw := min(w-24, s.sideWidth(c, v, st))
	if pw < sidePanelW {
		pw = sidePanelW
	}
	ui.PopoverBase(c, b, &st.float, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(b, ui.AnchorBottomRight, ui.AnchorTopRight).
			Margin(6, 0, 0, 0).Width(pw).Height(max(320, h-64-6-12)).Clip())
		ui.Column(c).Key("side-panel").Grow(1).MinHeight(0).Children(func() {
			s.sideContent(c, pal, v, tk, st)
		})
	})
	if !st.float {
		st.hide()
	}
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
// Escape folds it away.
func (s *Shell) sideColumn(c *ui.Context, pal *palette, v *wsView, tk *taskView, body func()) {
	st := s.sideOf(v)
	if st == nil {
		body()
		return
	}
	wasBrowsing := s.browsing(v)
	defer func() {
		if wasBrowsing != s.browsing(v) {
			s.paneChanged(v.ws.ID)
		}
	}()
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
	// The current tab comes back to 上下文 when it left the tabs it had.
	s.sideNormalize(v, tk, st)
	col := s.sideWidth(c, v, st)
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(body)
		// The column's left edge: dragged, it widens or narrows the column.
		edge := ui.Box(c).Key("side-edge").Width(5).Shrink(0).Cursor(ui.CursorResizeEW)
		if edge.Hovered() || edge.Dragging() {
			edge.Background(pal.hairline)
		}
		if dx, _, ok := edge.Dragged(); ok {
			st.width = max(sidePanelW, min(sideColMax, col-dx))
		}
		ui.Column(c).Key("side-panel").Width(col).Shrink(0).MinHeight(0).Background(pal.canvas).
			BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
			s.sideContent(c, pal, v, tk, st)
		})
	})
}

// sideNormalize brings a task's current tab to one it has, 上下文 by
// default.
func (s *Shell) sideNormalize(v *wsView, tk *taskView, st *sideState) {
	if s.sideUsable(v, tk, st.cur) {
		return
	}
	st.cur = sideContext
}

// sideWidth is the column's width: its own, between sidePanelW and
// sideColMax, grown to fit the file tree and the preview while a file is
// open, and never more than the window leaves the conversation.
func (s *Shell) sideWidth(c *ui.Context, v *wsView, st *sideState) float32 {
	w, _ := c.Size()
	col := st.width
	if col == 0 {
		col = sidePanelW
	}
	if fp := s.previewOf(v); fp != nil {
		tree := st.treeW
		if tree == 0 {
			tree = sideTreeW
		}
		col = max(col, tree+300)
	}
	col = max(sidePanelW, min(col, sideColMax))
	room := w - 2*gutter - sideW - gutter
	return max(sidePanelW, min(col, room-320))
}

// sideContent is the column: its tabs over the one in front.
func (s *Shell) sideContent(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	s.sideNormalize(v, tk, st)
	s.sideTabs(c, pal, v, tk, st)
	s.sideBody(c, pal, v, tk, st)
}

// sideTabs is the row of the column's tabs at its top: each brings its
// panel to the front; the switch at the end folds the whole column away.
func (s *Shell) sideTabs(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	t := c.Theme()
	// A column too narrow for every name shows icons and their counts, with
	// the name as the accessible label (so a click still finds it).
	compact := s.sideWidth(c, v, st) < 440
	ui.Row(c).Key("side-tabs").Height(40).Shrink(0).Padding(0, 6).Gap(2).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Clip().Children(func() {
		for _, p := range s.sideTabsFor(v, tk) {
			p := p
			name := sideName(p)
			sel := p == st.cur
			key, shift := sideKey(p)
			pad := float32(7)
			if compact {
				pad = 6
			}
			tab := ui.Row(c).Key("side-tab:"+string(p)).Height(28).Gap(5).Padding(0, pad).AlignItems(ui.Center).Radius(7).
				Cursor(ui.CursorPointer).Focusable().Label(name).Tooltip(name + "（" + keyHint(key, shift) + "）").Transition(fade).Shrink(0)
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
				ui.Icon(c, sideIcon(p)).Size(14, 14).TextColor(col).Shrink(0)
				if !compact {
					ui.Text(c, name).FontSize(12.5).FontWeight(550).TextColor(col).SingleLine().Shrink(0)
				}
				switch p {
				case sideChanges:
					s.sideChangeBadge(c, pal, v, tk)
				case sideBackground:
					if n := railRunning(v, tk); n > 0 {
						ui.Text(c, fmt.Sprintf("%d", n)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").SingleLine().Shrink(0)
					}
				case sidePending:
					if n := pendingCount(v, tk); n > 0 {
						ui.Text(c, fmt.Sprintf("%d", n)).FontSize(11.5).TextColor(pal.waiting).FontFeatures("tnum").SingleLine().Shrink(0)
					}
				}
			})
			if tab.Clicked() && !sel {
				was := s.browsing(v)
				st.show(p)
				s.sideOpened(v, p)
				s.sideChanged(v, was)
			}
		}
		ui.Spacer(c)
		if iconButton(c, pal, icHide, "收起右栏", false).Clicked() {
			was := s.browsing(v)
			st.hide()
			s.sideChanged(v, was)
		}
	})
}

// sideChangeBadge is the 改动 tab's +a −b, or a terminal's file count.
func (s *Shell) sideChangeBadge(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	if tk != nil && tk.isTerminal() && tk.term != nil {
		if n := len(tk.term.changes); n > 0 {
			ui.Text(c, fmt.Sprintf("%d 个文件", n)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Shrink(0)
		}
		return
	}
	if tk == nil {
		return
	}
	ch := changesIn(tk.session.Entries)
	changeStat(c, pal, pal.content, ch.added, ch.removed)
}

// sideBody is the panel in front.
func (s *Shell) sideBody(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	switch st.cur {
	case sideContext:
		s.sideContextPanel(c, pal, v, tk)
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
	case sidePending:
		s.sidePendingPanel(c, pal, v, tk)
	}
}

// sideFiles is the 文件 tab: the tree of the task's directory (the
// worktree's when it has one), and the preview of the file opened in it,
// side by side.
func (s *Shell) sideFiles(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	dir := v.ws.Dir
	if tk != nil {
		dir = taskDir(v, tk)
	}
	st := s.sideOf(v)
	if s.previewOf(v) == nil {
		ui.Column(c).Key("side-files").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
			s.fileTree(c, pal, v, dir, false)
			if tk == nil {
				s.homeLayerBar(c, pal, v)
			}
		})
		return
	}
	// A file is open: the tree stays on the left, the preview on the right.
	if st.treeW == 0 {
		st.treeW = sideTreeW
	}
	if st.treeFolded {
		ui.Row(c).Key("side-files").Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Width(34).Shrink(0).Background(pal.content).AlignItems(ui.Center).Padding(6, 0).Children(func() {
				if iconButton(c, pal, icHide, "展开文件树", false).Clicked() {
					st.treeFolded = false
				}
			})
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				s.filePreviewBody(c, pal, v, tk)
			})
		})
		return
	}
	ui.Split(c, &st.treeW, func() {
		ui.Column(c).Key("side-files").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
			s.fileTree(c, pal, v, dir, true)
		})
	}, func() {
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			s.filePreviewBody(c, pal, v, tk)
		})
	}).Grow(1).MinHeight(0)
}

// fileTree is the tree of dir under its head; foldable adds the button
// that holds it as a narrow strip beside the preview.
func (s *Shell) fileTree(c *ui.Context, pal *palette, v *wsView, dir string, foldable bool) {
	cardHead(c, pal, icFolder, "文件", func() {
		if foldable && iconButton(c, pal, icHide, "折叠文件树", false).Size(26, 26).Clicked() {
			s.sideOf(v).treeFolded = true
		}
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
}

// selectedFile is the file shown in the workspace's preview, "" when none.
func (s *Shell) selectedFile(ws string) string {
	v := s.views[ws]
	if v == nil {
		return ""
	}
	if fp := s.previewOf(v); fp != nil {
		return fp.path
	}
	return ""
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

// sideContextPanel is the 上下文 panel: where the task runs, its pull
// request, and how much of its context it took and how many steps it ran.
func (s *Shell) sideContextPanel(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ui.Scroll(c).Key("side-context").Grow(1).Children(func() {
		ui.Column(c).Background(pal.content).Padding(14, 16).Gap(14).Children(func() {
			s.sideContextSection(c, pal, func() { s.railEnv(c, pal, v, tk) })
			if tk != nil && tk.isTerminal() && tk.term != nil {
				if prShown(tk) {
					s.sideContextSection(c, pal, func() { s.prCard(c, pal, v, tk) })
				}
			} else if tk != nil && prShown(tk) {
				s.sideContextSection(c, pal, func() { s.railPR(c, pal, tk) })
			}
			if tk != nil {
				s.sideContextSection(c, pal, func() { s.sideContextUsage(c, pal, v, tk) })
			}
		})
	})
}

// sideContextSection is one group of the 上下文 tab, divided from the next
// by a thin line rather than a band of the window's ground.
func (s *Shell) sideContextSection(c *ui.Context, pal *palette, body func()) {
	ui.Column(c).Children(func() {
		body()
		ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 0, -6)
	})
}

// sideContextUsage says how full a task's context is and how it split, and
// how many steps the task has run.
func (s *Shell) sideContextUsage(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	railHead(c, pal, "用量", nil)
	used := tk.session.Context
	limit := 0
	if v.ws.OwnerName() == workspace.Personal {
		if def := s.defaultCred(); def != nil {
			_, limit = s.runModel(*def)
		}
	}
	line := func(label, value string) {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(1, 0).Children(func() {
			ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).Grow(1).MinWidth(0)
			ui.Text(c, value).FontSize(12).FontFeatures("tnum").Shrink(0)
		})
	}
	if used == 0 {
		ui.Text(c, "发出消息后显示这个任务占用了多少。").FontSize(12).TextColor(pal.subtle).LineHeight(1.45)
	} else {
		frac := 0.0
		if limit > 0 {
			frac = min(1, float64(used)/float64(limit))
		}
		// The ring, as the composer's meter draws it.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(2, 0, 6).Children(func() {
			if limit > 0 {
				col := contextColor(c, pal, frac, s.settings.Compaction)
				f := float32(frac)
				ui.Box(c).Size(16, 16).Radius(8).BorderWidth(2).Shrink(0).BorderConicGradient(ui.ConicGradient{Stops: []ui.GradientStop{
					{Color: col, At: 0}, {Color: col, At: f}, {Color: pal.hairline, At: f}, {Color: pal.hairline, At: 1},
				}})
				ui.Text(c, fmt.Sprintf("%.0f%%", frac*100)).FontSize(13).FontWeight(600).TextColor(contextColor(c, pal, frac, s.settings.Compaction)).Shrink(0)
			}
			ui.Text(c, tokens(used)).FontSize(12.5).TextColor(t.Text).FontFeatures("tnum").Shrink(0)
			if limit > 0 {
				ui.Text(c, "/ "+tokens(limit)).FontSize(12).TextColor(pal.subtle).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		})
		if u := tk.session.Usage; u != (events.Usage{}) {
			in := u.Input + u.CacheRead + u.CacheWrite
			line("输入", tokens(in))
			if u.CacheRead > 0 {
				line("其中缓存", tokens(u.CacheRead))
			}
			line("输出", tokens(u.Output))
		}
	}
	line("步数", fmt.Sprintf("%d", stepsOf(tk)))
}

// sidePendingPanel is the 待处理 panel: what the task waits on the user
// for, the same approvals and questions the composer shows.
func (s *Shell) sidePendingPanel(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	as, qs := v.pending(tk)
	ui.Scroll(c).Key("side-pending").Grow(1).Children(func() {
		ui.Column(c).Background(pal.content).Padding(14, 16).Gap(10).Children(func() {
			if len(as)+len(qs) == 0 {
				ui.Text(c, "这个任务没有等你处理的事。").FontSize(12).TextColor(pal.subtle)
				return
			}
			for _, a := range as {
				s.approvalCard(c, pal, v, a)
			}
			for _, q := range qs {
				s.questionCard(c, pal, v, q)
			}
		})
	})
}

// sideFengong is the 分工 panel: the subagents the task started, one card
// each.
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

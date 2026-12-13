package shell

import (
	"fmt"
	"path/filepath"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// 任务页右边的栏位，照编辑器做成多标签（结构 v2）：标签可以是文件、改动、
// 终端（可多个）、浏览器（可多个）、后台任务、Office 文档。每个标签有图标、
// 名字、未保存点和关闭；右边「＋」是打开菜单；左边文件夹按钮切文件树，点树
// 里的文件在新标签打开，已开就切过去。关掉当前标签切到相邻的，全关显示空状
// 态和几个打开按钮。每个任务记住自己的标签、当前标签和宽度。

// tabKind is what a tab shows.
type tabKind string

const (
	tabFile       tabKind = "file"
	tabOffice     tabKind = "office" // a file through a plugin's editor
	tabChanges    tabKind = "changes"
	tabTerminal   tabKind = "terminal"
	tabBrowser    tabKind = "browser"
	tabBackground tabKind = "background"
)

// sideTab is one tab of the column. id is unique among a task's tabs: the
// path for files, the session for a terminal, the page's number for a
// browser.
type sideTab struct {
	kind tabKind
	id   string
	path string // file and office tabs
	task string // terminal tabs: the terminal session's task
	url  string // browser tabs: the address it was asked to show
}

// sideState is what a task remembers of the column.
type sideState struct {
	tabs   []sideTab
	cur    string // the id of the tab in front
	folded bool   // the column is folded away
	// float is set while the column covers the page, and narrow while the
	// window has no room for it beside the conversation (said when it is
	// laid out). A narrow window does not cover the page until the column
	// is asked for; a press outside it or Escape folds it away.
	float  bool
	narrow bool
	// width is the column's width (0: sidePanelW), within sidePanelW and
	// sideColMax; treeW the file tree's width (0: sideTreeW); treeOn shows
	// the tree beside the tab in front.
	width  float32
	treeW  float32
	treeOn bool
	// previews is each file tab's preview, by tab id; previewSeq and
	// previewCancel invalidate an in-flight plugin preview when a newer one
	// or an explicit action supersedes it.
	previews      map[string]*filePreviewState
	previewSeq    uint64
	previewCancel func()
}

// The column's width at rest and the widest it drags to; the least room the
// conversation keeps beside it. Narrower than both, or in a window at or
// under narrowWin, the column covers the page.
const (
	sidePanelW float32 = 320
	sideColMax float32 = 720
	sideConv   float32 = 520
	sideTreeW  float32 = 220
	narrowWin  float32 = 1100
	// sideEdgeW is the strip between the page and the column that drags it.
	sideEdgeW float32 = 5
)

// tab appends t, unless it is open, and brings it to the front; a narrow
// window covers the page with the column.
func (st *sideState) tab(t sideTab) {
	st.open(t)
	st.cur = t.id
	st.folded = false
	if st.narrow {
		st.float = true
	}
}

// open appends t unless a tab with its id is there.
func (st *sideState) open(t sideTab) {
	for _, q := range st.tabs {
		if q.id == t.id {
			return
		}
	}
	st.tabs = append(st.tabs, t)
}

// find is the tab with id, nil when none.
func (st *sideState) find(id string) *sideTab {
	for i := range st.tabs {
		if st.tabs[i].id == id {
			return &st.tabs[i]
		}
	}
	return nil
}

// front is the tab in front, nil when none is open.
func (st *sideState) front() *sideTab {
	if st.cur == "" {
		return nil
	}
	return st.find(st.cur)
}

// closeTab shuts the tab id: the next one comes to the front, else the one
// before. With nothing left in front the column keeps only its tree, or
// folds away when the tree is off too.
func (st *sideState) closeTab(id string) {
	i := -1
	for k, t := range st.tabs {
		if t.id == id {
			i = k
			break
		}
	}
	if i < 0 {
		return
	}
	delete(st.previews, id)
	st.tabs = append(st.tabs[:i], st.tabs[i+1:]...)
	if st.cur != id {
		return
	}
	st.cur = ""
	switch {
	case i < len(st.tabs):
		st.cur = st.tabs[i].id
	case i > 0:
		st.cur = st.tabs[i-1].id
	}
}

// hide folds the column away, wherever it shows.
func (st *sideState) hide() { st.folded, st.float = true, false }

// ensurePreviews makes the previews map.
func (st *sideState) ensurePreviews() {
	if st.previews == nil {
		st.previews = map[string]*filePreviewState{}
	}
}

// previewByPath is the preview of path's tab, nil when none.
func (st *sideState) previewByPath(path string) *filePreviewState {
	for _, fp := range st.previews {
		if fp.path == path {
			return fp
		}
	}
	return nil
}

// preview is a tab's preview.
func (st *sideState) preview(id string) *filePreviewState {
	return st.previews[id]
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

// previewOf is the file previewed in what the workspace shows, nil when none.
func (s *Shell) previewOf(v *wsView) *filePreviewState {
	st := s.sideOf(v)
	if st == nil {
		return nil
	}
	if t := st.front(); t != nil && (t.kind == tabFile || t.kind == tabOffice) {
		return st.preview(t.id)
	}
	return nil
}

// hasContent reports whether the column has something to show: a tab, or the
// file tree on its own.
func (st *sideState) hasContent() bool { return len(st.tabs) > 0 || st.treeOn }

// sideShown reports whether the column shows: beside the conversation, or
// over it once it was asked for in a window too narrow for both. With
// nothing in it it stays out of the page's way.
func (s *Shell) sideShown(v *wsView) bool {
	st := s.sideOf(v)
	if st == nil || st.folded || !st.hasContent() {
		return false
	}
	return !st.narrow || st.float
}

// sideAsk opens the column where it was folded away: with nothing in it, the
// file tree is what it shows.
func (s *Shell) sideAsk(v *wsView) {
	st := s.sideOf(v)
	if st == nil {
		return
	}
	st.folded, st.float = false, true
	if !st.hasContent() {
		st.treeOn = true
	}
}

// browsing reports whether a browser page of the workspace is on screen.
func (s *Shell) browsing(v *wsView) bool {
	st := s.sideOf(v)
	if st == nil || !s.sideShown(v) {
		return false
	}
	t := st.front()
	return t != nil && t.kind == tabBrowser
}

// sideChanged tells the app when a browser page came to the screen or left
// it: was is what browsing said before the change.
func (s *Shell) sideChanged(v *wsView, was bool) {
	if v != nil && was != s.browsing(v) {
		s.paneChanged(v.ws.ID)
	}
}

// sideOpen opens a tab in the column of what the workspace shows.
func (s *Shell) sideOpen(v *wsView, t sideTab) {
	if v == nil {
		return
	}
	tk := v.tasks[v.current]
	st := &v.homeSide
	if tk != nil {
		st = &tk.side
	}
	was := s.browsing(v)
	st.tab(t)
	if t.kind == tabBrowser {
		ws, id := v.ws.ID, t.id
		go func() { _, _ = s.webTab(ws, id, true) }()
	}
	s.sideChanged(v, was)
}

// sideOpenTab opens t in tk's column (or the home's), for a task that is not
// the one on screen.
func (s *Shell) sideOpenTab(v *wsView, tk *taskView, t sideTab) {
	if v == nil {
		return
	}
	st := &v.homeSide
	if tk != nil {
		st = &tk.side
	}
	st.open(t)
}

// sideShowTask opens t in tk's column, and brings it to the front when tk is
// the task on screen.
func (s *Shell) sideShowTask(v *wsView, tk *taskView, t sideTab) {
	if v == nil || tk == nil {
		return
	}
	s.sideOpenTab(v, tk, t)
	if tk.meta.ID == v.current {
		s.sideChanged(v, s.browsing(v))
	}
}

// tabIDFile is a file tab's id.
func tabIDFile(path string) string { return "file:" + path }

// tabIDTerminal is a terminal tab's id.
func tabIDTerminal(task string) string { return "term:" + task }

// tabIDBrowser is a browser tab's id; "" is the workspace's own page.
func tabIDBrowser(page string) string {
	if page == "" {
		return "web"
	}
	return "web:" + page
}

// tabTitle is a tab's name, as its title shows.
func (s *Shell) tabTitle(t sideTab, v *wsView) string {
	switch t.kind {
	case tabFile, tabOffice:
		return filepath.Base(t.path)
	case tabChanges:
		return "改动"
	case tabTerminal:
		if tk := v.tasks[t.task]; tk != nil {
			return taskTitle(tk)
		}
		return "终端"
	case tabBrowser:
		if bt := s.webTabOf(v.ws.ID, t.id); bt != nil && bt.title != "" {
			return bt.title
		}
		return "浏览器"
	case tabBackground:
		return "后台任务"
	}
	return string(t.kind)
}

// tabIcon is a tab's icon.
func tabIcon(k tabKind) *ui.SVG {
	switch k {
	case tabFile:
		return icFile
	case tabOffice:
		return icRead
	case tabChanges:
		return icPencil
	case tabTerminal:
		return icTerminal
	case tabBrowser:
		return icGlobe
	case tabBackground:
		return icReload
	}
	return icFile
}

// railRunning counts the commands the task runs in the background now.
func (s *Shell) railRunning(v *wsView, tk *taskView) int {
	if tk == nil {
		return 0
	}
	waiting := waitingAnswer(v, tk)
	n := 0
	for _, e := range tk.session.Entries {
		if s.backgroundStep(tk, e, waiting) {
			n++
		}
	}
	return n
}

// bgMinAge is how long a command must have run to be a background task: one
// that ends at once (cd, git status) is not one.
const bgMinAge = 1500 * time.Millisecond

// backgroundStep reports whether e is a command still running in the
// background: a command tool, not one waiting on the user, running for at
// least bgMinAge.
func (s *Shell) backgroundStep(tk *taskView, e *events.Entry, waiting map[*events.Entry]bool) bool {
	if !e.Busy() || !commandTool(e.ToolName) || waiting[e] {
		return false
	}
	at, ok := tk.stepAt[e.Key]
	return ok && s.nowT().Sub(at) >= bgMinAge
}

// nowT is the clock the window reads: the wall clock, or the one a test
// sets to move time without waiting.
func (s *Shell) nowT() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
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

// sideChangeStats is a task's changed files and their lines: git's view for
// a terminal session, its tool calls' files otherwise.
func sideChangeStats(v *wsView, tk *taskView) (files, added, removed int) {
	if tk == nil {
		return 0, 0, 0
	}
	if tk.isTerminal() && tk.term != nil {
		return len(tk.term.changes), 0, 0
	}
	ch := changesIn(tk.session.Entries)
	return len(ch.files), ch.added, ch.removed
}

// terminalSessions is the workspace's terminal sessions, the task's first.
func terminalSessions(v *wsView, tk *taskView) []*taskView {
	var out []*taskView
	if tk != nil && tk.isTerminal() && tk.term != nil {
		out = append(out, tk)
	}
	for _, other := range ordered(v) {
		if other == tk || !other.isTerminal() || other.term == nil {
			continue
		}
		out = append(out, other)
	}
	return out
}

// shortKey is the shortcut that opens a tab of a kind, "" for none.
func shortKey(k tabKind) (key string, shift bool) {
	switch k {
	case tabChanges:
		return "D", true
	case tabTerminal:
		return "J", false
	case tabBrowser:
		return "B", true
	case tabBackground:
		return "K", true
	}
	return "", false
}

// sideShortcut brings the tab of kind k to the front, or folds the column
// when it is there already. It works anywhere on a workspace's page.
func (s *Shell) sideShortcut(c *ui.Context, mods ui.Modifiers, key ui.Key, k tabKind) bool {
	if !c.Shortcut(mods, key) {
		return false
	}
	v := s.pageView()
	if v == nil || s.page != pageWS+v.ws.ID {
		return true
	}
	tk := v.tasks[v.current]
	s.openKind(v, tk, k)
	return true
}

// openKind opens the tab of kind k the page offers, or folds the column when
// that tab is in front.
func (s *Shell) openKind(v *wsView, tk *taskView, k tabKind) {
	st := s.sideOf(v)
	if st == nil {
		return
	}
	t, ok := s.kindTab(v, tk, k)
	if !ok {
		return
	}
	was := s.browsing(v)
	if s.sideShown(v) && st.cur == t.id {
		st.hide()
	} else {
		st.tab(t)
		if t.kind == tabBrowser {
			ws, id := v.ws.ID, t.id
			go func() { _, _ = s.webTab(ws, id, true) }()
		}
	}
	s.sideChanged(v, was)
}

// kindTab is the tab of kind k the page would open now.
func (s *Shell) kindTab(v *wsView, tk *taskView, k tabKind) (sideTab, bool) {
	switch k {
	case tabChanges:
		return sideTab{kind: tabChanges, id: "changes"}, true
	case tabBackground:
		return sideTab{kind: tabBackground, id: "bg"}, true
	case tabBrowser:
		if st := s.sideOf(v); st != nil {
			if t := st.find("web"); t != nil {
				return *t, true
			}
		}
		return sideTab{kind: tabBrowser, id: "web"}, true
	case tabTerminal:
		sessions := terminalSessions(v, tk)
		if len(sessions) == 0 {
			return sideTab{}, false
		}
		t := sessions[0].meta.ID
		if st := s.sideOf(v); st != nil {
			// An open terminal tab comes back; else the page's first session.
			for _, open := range st.tabs {
				if open.kind == tabTerminal {
					t = open.task
					break
				}
			}
		}
		return sideTab{kind: tabTerminal, id: tabIDTerminal(t), task: t}, true
	case tabFile:
		dir := v.ws.Dir
		if tk != nil {
			dir = taskDir(v, tk)
		}
		return sideTab{kind: tabFile, id: "tree", path: dir}, true
	}
	return sideTab{}, false
}

// treeShortcut shows the file tree beside the tab in front, or hides it.
func (s *Shell) treeShortcut(c *ui.Context) bool {
	if !c.Shortcut(ui.Cmd|ui.Shift, ui.KeyF) {
		return false
	}
	v := s.pageView()
	if v == nil || s.page != pageWS+v.ws.ID {
		return true
	}
	st := s.sideOf(v)
	if st == nil {
		return true
	}
	was := s.browsing(v)
	st.treeOn = !st.treeOn
	if st.treeOn {
		st.folded = false
		if st.narrow {
			st.float = true
		}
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
			s.sideAsk(v)
		}
		s.sideChanged(v, was)
	}
	if !st.narrow || !s.sideShown(v) {
		return
	}
	// A window too narrow for both: the column hangs under the switch and
	// covers the page; Escape or a press outside folds it away. It covers
	// the page, so it keeps no room for a conversation beside it.
	tk := v.tasks[v.current]
	if tk != nil {
		s.refreshPR(v, tk)
	}
	_, h := c.Size()
	pw := s.sideFloatW(c, v, st)
	if pw < sidePanelW {
		pw = sidePanelW
	}
	ui.PopoverBase(c, b, &st.float, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(b, ui.AnchorBottomRight, ui.AnchorTopRight).
			Margin(4, 0, 0, 0).Width(pw).Height(max(320, h-64-4-12)).Clip())
		ui.Column(c).Key("side-panel").Grow(1).MinHeight(0).Children(func() {
			s.sideContent(c, pal, v, tk, st)
		})
	})
	if !st.float {
		st.hide()
	}
}

// sideRoom reports whether the page has room for the conversation and the
// column side by side: the conversation keeps sideConv beside the column,
// and the window is wider than narrowWin.
func (s *Shell) sideRoom(c *ui.Context) bool {
	w, _ := c.Size()
	if w <= narrowWin {
		return false
	}
	return s.sheetW(c) >= sideConv+sidePanelW+sideEdgeW
}

// sheetW is the width a page's sheet has: the window less its margins, the
// rail, and the sidebar unless it is folded away.
func (s *Shell) sheetW(c *ui.Context) float32 {
	w, _ := c.Size()
	w -= 2*gutter + railW + gutter
	if s.sidebarShown(c) {
		w -= sideW + gutter
	}
	return w
}

// sidebarShown reports whether the window draws the sidebar's list: folded
// away by hand, or a window under narrowWin, leaves the rail alone and gives
// the page the width. A window too narrow to show the list beside the page
// still shows it when the rail's switch asks for it, which is the way back
// once either the person or the width has folded it.
func (s *Shell) sidebarShown(c *ui.Context) bool {
	if s.sidebarOn {
		return true
	}
	if s.sidebarOff {
		return false
	}
	w, _ := c.Size()
	return w >= narrowWin
}

// sideColumn lays a page with its body and, beside it, the column; folded
// away, the body keeps the page. In a window too narrow for both, the column
// covers the body once it is asked for.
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
	s.fitWindow(v, st)
	st.narrow = !s.sideRoom(c)
	// The pull request is the title bar's business as much as the column's,
	// and the column is folded away while it has nothing in it.
	if tk != nil {
		s.refreshPR(v, tk)
	}
	if st.narrow || !s.sideShown(v) {
		// No room for both (the switch in the title bar carries the column
		// over the page), or folded away: the body keeps the page.
		body()
		return
	}
	st.float = false
	col := s.sideWidth(c, v, st)
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(body)
		edge := ui.Box(c).Key("side-edge").Width(5).Shrink(0).Cursor(ui.CursorResizeEW)
		if edge.Hovered() || edge.Dragging() {
			edge.Background(pal.hairline)
		}
		if dx, _, ok := edge.Dragged(); ok {
			st.width = max(sidePanelW, min(sideColMax, col-dx))
		}
		ui.Column(c).Key("side-panel").Width(col).Shrink(0).MinHeight(0).Background(pal.content).
			BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
			s.sideContent(c, pal, v, tk, st)
		})
	})
}

// fitWindow makes room for the column outside the page: when the user opens
// it the window widens by its width, and when they fold it away the window
// narrows back by what it widened. Going to another task, whose column is
// open or not, leaves the window as it is. A window that cannot widen (full
// screen, maximized, at the screen's edge) shares its width as before.
// It runs as the page is laid out, under mu: the window is resized from
// another goroutine, which waits for the UI thread.
func (s *Shell) fitWindow(v *wsView, st *sideState) {
	if s.winGrowing {
		return // a toggle meanwhile is seen once the resize is done
	}
	open := !st.folded && st.hasContent() && (!st.narrow || st.float)
	was, same := s.winSideOpen, s.winSide == st
	s.winSide, s.winSideOpen = st, open
	if s.GrowWindow == nil || !same || open == was {
		return
	}
	dx := 0
	switch {
	case open:
		w := st.width
		if w == 0 {
			w = sidePanelW
		}
		dx = int(w + 5) // and the edge that drags it
	case s.winGrown > 0:
		dx = -s.winGrown
	default:
		return
	}
	s.winGrowing = true
	grow := s.GrowWindow
	go func() {
		got := grow(dx)
		s.post(func() {
			s.winGrowing = false
			s.winGrown = max(0, s.winGrown+got)
		})
	}()
}

// winState is how far the window widened for the column.
type winState struct {
	winGrown    int        // DIPs the window widened for the column
	winGrowing  bool       // a resize is under way
	winSide     *sideState // the column laid out last, and whether it was open
	winSideOpen bool
}

// sideWidth is the column's width: its own, within sidePanelW and
// sideColMax, grown for the tree while a tab is in front beside it.
func (s *Shell) sideWidth(c *ui.Context, v *wsView, st *sideState) float32 {
	w, _ := c.Size()
	col := s.sideOwn(c, v, st)
	room := w - 2*gutter - sideW - gutter
	return max(sidePanelW, min(col, room-sideConv))
}

// sideFloatW is the column's width where it covers the page: its own, within
// the window, with no conversation beside it to keep room for.
func (s *Shell) sideFloatW(c *ui.Context, v *wsView, st *sideState) float32 {
	w, _ := c.Size()
	return max(sidePanelW, min(s.sideOwn(c, v, st), w-24))
}

// sideOwn is the column's width before the page is consulted: its own, grown
// for the tree while a tab stands beside it.
func (s *Shell) sideOwn(c *ui.Context, v *wsView, st *sideState) float32 {
	col := st.width
	if col == 0 {
		col = sidePanelW
	}
	if st.treeOn && st.front() != nil {
		tree := st.treeW
		if tree == 0 {
			tree = sideTreeW
		}
		col = max(col, tree+260)
	}
	return max(sidePanelW, min(col, sideColMax))
}

// sideContent is the column: its strip of tabs over the tab in front, or
// the empty state; the file tree stands beside either while it is on.
func (s *Shell) sideContent(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	// 后台, with nothing running, is not a block at all.
	if t := st.front(); t != nil && t.kind == tabBackground && s.railRunning(v, tk) == 0 {
		st.closeTab(t.id)
	}
	s.sideStrip(c, pal, v, tk, st)
	s.sideBody(c, pal, v, tk, st)
}

// sideStrip is the column's tab strip: the tree's switch, the tabs, the
// menu of what can be opened, and the switch that folds the column.
func (s *Shell) sideStrip(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	t := c.Theme()
	ui.Row(c).Key("side-strip").Height(38).Shrink(0).AlignItems(ui.Stretch).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		if iconButton(c, pal, icFolder, "文件", st.treeOn).Size(26, 26).Clicked() && !st.treeOn {
			st.treeOn = true
		}
		ui.ScrollHorizontal(c).Grow(1).Shrink(1).Children(func() {
			ui.Row(c).Height(38).AlignItems(ui.Stretch).Children(func() {
				for _, tab := range st.tabs {
					tab := tab
					sel := tab.id == st.cur
					ui.Row(c).Key("side-tab:"+tab.id).Height(38).Gap(4).Padding(0, 4, 0, 8).AlignItems(ui.Center).
						BorderWidth(0, 0, 0, 0).Children(func() {
						cell := ui.Row(c).Key("side-tab-cell:"+tab.id).Height(38).Gap(4).Padding(0, 4, 0, 8).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Focusable().Label(s.tabTitle(tab, v)).Tooltip(s.tabTitle(tab, v)).Shrink(0)
						if sel {
							cell.Background(pal.content)
						} else if cell.Hovered() {
							cell.Background(pal.hover)
						}
						cell.Children(func() {
							col := t.TextMuted
							if sel {
								col = t.Text
							}
							ui.Icon(c, tabIcon(tab.kind)).Size(13, 13).TextColor(col).Shrink(0)
							ui.Text(c, s.tabTitle(tab, v)).FontSize(12.5).TextColor(col).SingleLine().Ellipsis("…").MaxWidth(150).Shrink(1).MinWidth(0)
							s.tabBadge(c, pal, v, tk, tab)
							if st.preview(tab.id) != nil && st.preview(tab.id).edit != nil && st.preview(tab.id).edit.buf.Modified() {
								// design-value: 圆点: 半径是边长的一半
								ui.Box(c).Size(6, 6).Radius(3).Background(pal.waiting).Shrink(0).Tooltip("未保存")
							}
						})
						if cell.Clicked() && !sel {
							was := s.browsing(v)
							st.cur = tab.id
							s.sideChanged(v, was)
						}
						if smallIconButton(c, pal, icClose, "关闭「"+s.tabTitle(tab, v)+"」").Clicked() {
							was := s.browsing(v)
							st.closeTab(tab.id)
							s.sideChanged(v, was)
						}
					})
				}
			})
		})
		ui.Row(c).Gap(2).Padding(0, 4).AlignItems(ui.Center).Children(func() {
			if st.treeOn {
				// The tree closes from the strip's right end, in the row of
				// the tabs it stands beside: no row of its own for a ×.
				if smallIconButton(c, pal, icClose, "关闭文件树").Clicked() {
					st.treeOn = false
				}
			}
			iconButton(c, pal, icPlus, "打开", false).PopoverMenuButton(func(m *ui.Menu) {
				m.Item("打开文件…").Chosen() // the tree is the way to files
				if m.Item("改动").Chosen() {
					s.openKind(v, tk, tabChanges)
				}
				m.Separator()
				sessions := terminalSessions(v, tk)
				if len(sessions) == 0 {
					m.Item("新终端").Disabled(true)
				}
				for _, sess := range sessions {
					sess := sess
					if m.Item("终端 · " + taskTitle(sess)).Chosen() {
						s.sideOpen(v, sideTab{kind: tabTerminal, id: tabIDTerminal(sess.meta.ID), task: sess.meta.ID})
					}
				}
				if m.Item("新浏览器标签").Chosen() {
					s.newBrowserTab(v)
				}
				item := "后台任务"
				if n := s.railRunning(v, tk); n > 0 {
					item = fmt.Sprintf("后台任务 · %d 个运行中", n)
				}
				if m.Item(item).Chosen() {
					s.openKind(v, tk, tabBackground)
				}
			})
			if iconButton(c, pal, icHide, "收起右栏", false).Clicked() {
				was := s.browsing(v)
				st.hide()
				s.sideChanged(v, was)
			}
		})
	})
}

// tabBadge is a tab's count: the lines a change took, the commands running.
func (s *Shell) tabBadge(c *ui.Context, pal *palette, v *wsView, tk *taskView, tab sideTab) {
	switch tab.kind {
	case tabChanges:
		// The task's title bar says the files and the lines; the tab only
		// says which view is which, so the same numbers do not stand twice
		// in one window.
	case tabBackground:
		if n := s.railRunning(v, tk); n > 0 {
			ui.Text(c, fmt.Sprintf("%d", n)).FontSize(11).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
		}
	}
}

// newBrowserTab opens another browser page beside the workspace's own.
func (s *Shell) newBrowserTab(v *wsView) {
	st := s.sideOf(v)
	if st == nil {
		return
	}
	n := 1
	for _, t := range st.tabs {
		if t.kind == tabBrowser {
			n++
		}
	}
	page := ""
	if n > 1 {
		page = fmt.Sprintf("%d", n)
	}
	s.sideOpen(v, sideTab{kind: tabBrowser, id: tabIDBrowser(page)})
}

// sideBody is the tab in front, with the tree beside it while it is on; with
// no tab in front the tree has the column to itself. With neither, the
// column has nothing to lay out.
func (s *Shell) sideBody(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	front := st.front()
	if front == nil && !st.treeOn {
		return
	}
	dir := v.ws.Dir
	if tk != nil {
		dir = taskDir(v, tk)
	}
	tree := func() {
		ui.Column(c).Key("side-tree").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Padding(4).Children(func() { s.dirRows(c, pal, v.ws.ID, dir, 0) })
			})
		})
	}
	body := func() {
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			s.tabBody(c, pal, v, tk, st, *front)
		})
	}
	// The tree stands alone: there is no empty state to squeeze in beside it.
	if front == nil || !st.treeOn {
		if front == nil {
			tree()
			return
		}
		body()
		return
	}
	if st.treeW == 0 {
		st.treeW = sideTreeW
	}
	ui.Split(c, &st.treeW, tree, body).Grow(1).MinHeight(0)
}

// tabBody is one tab's content.
func (s *Shell) tabBody(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState, tab sideTab) {
	switch tab.kind {
	case tabFile, tabOffice:
		s.filePreviewBody(c, pal, v, tk, st.preview(tab.id))
	case tabChanges:
		s.sideChanges(c, pal, v, tk)
	case tabBrowser:
		s.browserPanelFor(c, pal, v, tab.id, tab.url)
	case tabTerminal:
		s.sideTerminal(c, pal, v, tab.task)
	case tabBackground:
		s.sideBackground(c, pal, v, tk)
	}
}

// sideChanges is the 改动 tab: what the task changed and the way into its
// whole diff.
func (s *Shell) sideChanges(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ui.Scroll(c).Key("side-changes").Grow(1).Children(func() {
		ui.Column(c).Padding(12, 16).Children(func() {
			if tk != nil && tk.isTerminal() && tk.term != nil {
				s.terminalChanges(c, pal, v, tk)
				return
			}
			if tk == nil {
				ui.Text(c, "还没有改动").FontSize(12).TextColor(pal.subtle)
				return
			}
			s.railChanges(c, pal, v, tk)
		})
	})
}

// sideBackground is the 后台任务 tab: the commands running now.
func (s *Shell) sideBackground(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ui.Scroll(c).Key("side-background").Grow(1).Children(func() {
		ui.Column(c).Padding(12, 16).Children(func() {
			if s.railRunning(v, tk) == 0 {
				return
			}
			s.railBackground(c, pal, v, tk)
		})
	})
}

// sideTerminal is a terminal tab: that session's screen.
func (s *Shell) sideTerminal(c *ui.Context, pal *palette, v *wsView, taskID string) {
	tk := v.tasks[taskID]
	ui.Column(c).Key("side-terminal").Grow(1).MinHeight(0).Children(func() {
		switch {
		case tk == nil || tk.term == nil:
			ui.Text(c, "这个终端没有连接").FontSize(12.5).TextColor(pal.subtle).Padding(12, 16)
		case tk.term != nil && termView(tk) != viewTerminal:
			s.terminalPane(c, pal, v, tk)
		case s.showsHost() && tk.meta.Terminal != nil && !tk.hostScreenOn && termsess.Rich(tk.meta.Terminal.Program):
			hs := s.hostScreenFor(v, tk)
			switch {
			case hs.err != "":
				ui.Text(c, "看不到宿主上的终端："+hs.err).FontSize(12.5).TextColor(c.Theme().Danger).Padding(12, 16)
			case hs.term != nil:
				ui.Column(c).Key("side-hostterm:"+tk.meta.ID).Grow(1).MinHeight(0).Padding(4, 8).Children(func() {
					vterm.View(c, hs.term).Fill()
				})
			}
		default:
			ui.Text(c, "终端正在页面上显示").FontSize(12.5).TextColor(pal.subtle).Padding(12, 16)
			if smallButton(c, btnSecondary, "切到终端视图").Clicked() {
				s.setTermView(v, tk, viewTerminal)
			}
		}
	})
}

// selectedFile is the file shown in the column's front tab, "" when none.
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

// fileTabID is the id of path's tab in v's column.
func fileTabID(path string) string { return tabIDFile(path) }

// hasFileTab reports whether path is open in the column.
func (s *Shell) hasFileTab(v *wsView, path string) bool {
	st := s.sideOf(v)
	return st != nil && st.find(fileTabID(path)) != nil
}

// switchToFile brings an open file tab to the front.
func (s *Shell) switchToFile(v *wsView, path string) bool {
	st := s.sideOf(v)
	if st == nil || st.find(fileTabID(path)) == nil {
		return false
	}
	was := s.browsing(v)
	st.cur = fileTabID(path)
	st.folded = false
	if st.narrow {
		st.float = true
	}
	s.sideChanged(v, was)
	return true
}

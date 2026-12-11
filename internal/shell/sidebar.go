package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// Alcove's mark in the Precinct series: a niche in the wall, an arch
// within an arch, with Index's light inside. It is drawn in two layers, as
// an icon takes one color: the ink (the lines and a 13% tone) and the
// institution's color (her light and particles).
var (
	alcoveMarkInk = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round">` +
		`<path d="M7.7 20.5v-9.3a4.3 4.3 0 0 1 8.6 0v9.3z" fill="currentColor" fill-opacity=".13" stroke="none"/>` +
		`<path d="M5.5 20.5V11a6.5 6.5 0 0 1 13 0v9.5M3 20.5h18" stroke-width="1.35"/>` +
		`<path d="M7.7 20.5v-9.3a4.3 4.3 0 0 1 8.6 0v9.3M12 4.5v2.4M7.4 6.4l1.56 1.76M16.6 6.4l-1.56 1.76" stroke-width=".8"/></svg>`))
	alcoveMarkLight = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor" stroke="none">` +
		`<circle cx="12" cy="15.6" r="2.7" fill-opacity=".22"/><circle cx="12" cy="15.6" r="1.55"/>` +
		`<circle cx="9.9" cy="12.9" r=".5"/><circle cx="14.2" cy="12.3" r=".42"/><circle cx="12.7" cy="10.5" r=".34"/></svg>`))
)

// alcoveMark is Alcove's mark, size DIPs square.
func alcoveMark(c *ui.Context, pal *palette, size float32) {
	ui.Box(c).Size(size, size).Shrink(0).Children(func() {
		ui.Icon(c, alcoveMarkInk).Size(size, size).TextColor(c.Theme().Text).Absolute().Top(0).Left(0)
		ui.Icon(c, alcoveMarkLight).Size(size, size).TextColor(pal.running).Absolute().Top(0).Left(0)
	})
}

// maxTreeTasks is how many tasks a workspace lists before 显示更多; tasks
// that run or wait on the user, and the one shown, are always listed.
const maxTreeTasks = 5

// sidebar is the left pane: the wordmark and a new task, what waits on
// you, the plugins' own entries (the market, their conversations) and the
// assistants (plugins with a picture and a conversation view), every
// workspace with its tasks as a tree, 最近会话 (the tasks outside a
// project), and the way to the settings (the installed plugins among them).
func (s *Shell) sidebar(c *ui.Context, pal *palette) {
	t := c.Theme()
	v := s.view(s.curWS)
	if bar := c.TitleBar(); bar.Height > gutter {
		// The window's buttons sit here.
		ui.Row(c).Height(bar.Height - gutter).Shrink(0).DragWindow()
	} else {
		ui.Box(c).Height(6)
	}
	ui.Column(c).Padding(0, 10, 4).Gap(1).Children(func() {
		ui.Row(c).Height(40).Padding(0, 6).Gap(10).AlignItems(ui.Center).DragWindow().Children(func() {
			alcoveMark(c, pal, 26)
			ui.Text(c, "Alcove").Font(pal.display).FontSize(20).FontWeight(600).LetterSpacing(0.2)
		})
		s.deviceSwitcher(c, pal)
		ui.Box(c).Height(4)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if v != nil && s.newTaskButton(c, pal) {
				s.newTask(v.ws.ID)
			}
			if s.searchButton(c, pal) {
				s.openPalette()
			}
		})
		ui.Box(c).Height(8)
		n := s.waitingTotal()
		if hintRow(c, pal, "waiting", "等你处理", "1", s.page == PageWaiting, func() {
			ic := ui.Icon(c, icInbox).Size(15, 15).TextColor(t.TextMuted)
			if n > 0 {
				ic.TextColor(pal.waiting)
			}
			ui.Text(c, "等你处理").FontSize(13).Grow(1)
			countTag(c, pal.waiting, n)
		}) {
			s.page = PageWaiting
		}
		if hintRow(c, pal, PageTasks, "任务", "2", s.page == PageTasks, func() {
			ui.Icon(c, icList).Size(15, 15).TextColor(t.TextMuted)
			ui.Text(c, "任务").FontSize(13).Grow(1)
		}) {
			s.page = PageTasks
		}
		if listRow(c, pal, pageSkills, "技能", s.page == pageSkills, func() {
			ui.Icon(c, icSparkle).Size(15, 15).TextColor(t.TextMuted)
			ui.Text(c, "技能").FontSize(13).Grow(1)
		}) {
			s.openSkills()
		}
		if listRow(c, pal, pageMCP, "MCP", s.page == pageMCP, func() {
			ui.Icon(c, icPuzzle).Size(15, 15).TextColor(t.TextMuted)
			ui.Text(c, "MCP").FontSize(13).Grow(1)
		}) {
			s.openMCP()
		}
		for _, n := range s.pluginNav() {
			unread := 0
			if p, ok := strings.CutPrefix(n.page, pageInbox); ok {
				unread = s.unread(p)
			}
			if listRow(c, pal, n.page, n.title, s.page == n.page, func() {
				ui.Icon(c, n.icon).Size(15, 15).TextColor(t.TextMuted)
				ui.Text(c, n.title).FontSize(13).SingleLine().Grow(1).MinWidth(0)
				unreadTag(c, pal, unread)
			}) {
				s.page = n.page
			}
		}
	})
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(0, 10, 12).Gap(1).Children(func() {
			// The contacts scroll with the workspaces: imported and
			// paired bots can be many.
			s.assistantSection(c, pal)
			s.workspaceTree(c, pal)
			s.recentList(c, pal)
		})
	})
	ui.Column(c).Padding(6, 10, 10).Gap(1).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		// The installed plugins are a tab of the settings, a plugin's own
		// page under it; a plugin market's install or update waits there on
		// the user too.
		s.relaunchButton(c)
		asking := s.planAnswer != nil
		if hintRow(c, pal, "settings", "设置", ",", s.page == PageSettings || s.underSettings(), func() {
			ui.Icon(c, icGear).Size(15, 15).TextColor(t.TextMuted)
			ui.Text(c, "设置").FontSize(13).SingleLine().Grow(1).MinWidth(0)
			if asking {
				countTag(c, pal.waiting, 1)
			}
		}) {
			s.page = PageSettings
			if asking {
				s.prefs.tab = tabPlugins
				s.setSectionOpen("other:plugins", true)
			}
		}
	})
}

// underSettings reports whether the page shown is a plugin's own page that
// the sidebar has no entry of: one opened from the settings' 插件 tab.
func (s *Shell) underSettings() bool {
	if !strings.HasPrefix(s.page, pagePlugin) {
		return false
	}
	for _, n := range s.pluginNav() {
		if n.page == s.page {
			return false
		}
	}
	return true
}

// newTaskButton is the sidebar's 新任务, a new task in the workspace new
// tasks go to: a flat fill of ink, as the other buttons, with its shortcut
// at its end.
func (s *Shell) newTaskButton(c *ui.Context, pal *palette) bool {
	t := c.Theme()
	b := ui.Row(c).Key("new").Height(36).Grow(1).Padding(0, 10).Gap(9).AlignItems(ui.Center).Radius(10).Cursor(ui.CursorPointer).Focusable().Label("新任务").Tooltip(withKey("新任务", "N")).Transition(fade)
	switch {
	case b.Pressed():
		b.Background(pal.btnPress)
	case b.Hovered():
		b.Background(pal.btnHover)
	default:
		b.Background(pal.btn)
	}
	b.Children(func() {
		ui.Icon(c, icCompose).Size(15, 15).TextColor(t.Accent)
		ui.Text(c, "新任务").FontSize(13).FontWeight(600).Grow(1)
		ui.Text(c, keyHint("N", false)).FontSize(11).Font(pal.mono).TextColor(pal.subtle).Shrink(0)
	})
	return b.Clicked()
}

// searchButton is the square beside 新任务 that opens the command palette:
// every task, workspace and page by typing.
func (s *Shell) searchButton(c *ui.Context, pal *palette) bool {
	t := c.Theme()
	b := ui.Row(c).Key("search").Size(36, 36).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Radius(10).Cursor(ui.CursorPointer).Focusable().
		Label("搜索和指令").Tooltip(withKey("搜索任务、工作区和指令", "K")).Transition(fade)
	switch {
	case b.Pressed():
		b.Background(pal.btnPress)
	case b.Hovered():
		b.Background(pal.btnHover)
	default:
		b.Background(pal.btn)
	}
	b.Children(func() { ui.Icon(c, icSearch).Size(15, 15).TextColor(t.TextMuted) })
	return b.Clicked()
}

// workspaceTree lists the projects, each with its tasks under it while it
// is open: a project opens on its own while it is the one tasks go to, or
// while one of its tasks runs or waits on the user.
func (s *Shell) workspaceTree(c *ui.Context, pal *palette) {
	if sectionHead(c, pal, "工作区", icPlus, "添加工作区…") {
		s.createWorkspace()
	}
	ps := s.projects()
	if len(ps) == 0 {
		if navRow(c, pal, "add-ws", icFolder, "添加工作区…", false) {
			s.createWorkspace()
		}
		return
	}
	for _, w := range ps {
		if v := s.view(w.ID); v != nil {
			s.workspaceRow(c, pal, v)
		}
	}
}

// activity counts a workspace's tasks at work and those waiting on the
// user.
func activity(v *wsView) (running, waiting int) {
	for _, tk := range v.tasks {
		switch {
		case v.waiting(tk):
			waiting++
		case tk.session.Running() || tk.starting:
			running++
		}
	}
	return running, waiting
}

// indexWork counts Index's own work: the tasks she runs that are at work,
// and those waiting on the user.
func (s *Shell) indexWork() (running, waiting int) {
	for _, v := range s.views {
		for _, tk := range v.tasks {
			if !onIndex(tk) {
				continue
			}
			switch {
			case v.waiting(tk):
				waiting++
			case tk.session.Running() || tk.starting:
				running++
			}
		}
	}
	return running, waiting
}

// treeOpen reports whether a workspace lists its tasks.
func (s *Shell) treeOpen(v *wsView) bool {
	if open, ok := s.wsOpen[v.ws.ID]; ok {
		return open
	}
	running, waiting := activity(v)
	return v.ws.ID == s.curProj || running+waiting > 0
}

// workspaceRow is one project and, open, its tasks. A click opens its home;
// on its home, a click folds it.
func (s *Shell) workspaceRow(c *ui.Context, pal *palette, v *wsView) {
	t := c.Theme()
	open := s.treeOpen(v)
	home := s.page == pageWS+v.ws.ID && v.current == ""
	running, waiting := activity(v)
	if listRow(c, pal, "ws:"+v.ws.ID, v.ws.Name, home, func() {
		wsTile(c, pal, initial(v.ws.Name), 20)
		ui.Text(c, v.ws.Name).FontSize(13).FontWeight(550).SingleLine().Shrink(1).MinWidth(0)
		if v.ws.OwnerName() != workspace.Personal {
			tag(c, pal, "组织")
		}
		ui.Spacer(c)
		if !v.ws.Missing() {
			s.workspacePlus(c, pal, v)
		}
		switch {
		case v.ws.Missing():
			ui.Icon(c, icAlert).Size(13, 13).TextColor(t.Danger)
		case waiting > 0:
			countTag(c, pal.waiting, waiting)
		case running > 0 && !open:
			stateMark(c, pal, markRun)
		}
		arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle)
		target := float32(0)
		if !open {
			target = -90
		}
		arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
	}) {
		if s.wsOpen == nil {
			s.wsOpen = map[string]bool{}
		}
		if home {
			s.wsOpen[v.ws.ID] = !open
		} else {
			s.wsOpen[v.ws.ID] = true
			s.newTask(v.ws.ID)
		}
	}
	if !open {
		return
	}
	ui.Column(c).Key("tasks:"+v.ws.ID).Gap(1).Padding(0, 0, 4).Children(func() {
		if v.ws.Missing() {
			ui.Text(c, "文件夹不在了："+shortDir(v.ws.Dir)).FontSize(12).TextColor(t.Danger).Padding(4, 8, 4, 38)
		}
		list := ordered(v)
		if len(list) == 0 {
			ui.Text(c, "还没有任务").FontSize(12).TextColor(pal.subtle).Padding(4, 8, 6, 38)
			return
		}
		shown, more := s.treeTasks(v, list)
		for _, tk := range shown {
			s.taskRow(c, pal, v, tk)
		}
		switch {
		case more > 0:
			if moreRow(c, pal, "more:"+v.ws.ID, fmt.Sprintf("显示更多（%d）", more)) {
				s.showAll(v.ws.ID, true)
			}
		case s.wsAll[v.ws.ID] && len(list) > maxTreeTasks:
			if moreRow(c, pal, "less:"+v.ws.ID, "收起") {
				s.showAll(v.ws.ID, false)
			}
		}
	})
}

func (s *Shell) showAll(id string, all bool) {
	if s.wsAll == nil {
		s.wsAll = map[string]bool{}
	}
	s.wsAll[id] = all
}

// treeTasks picks the tasks a workspace lists: those at work or waiting on
// the user first, then the most recent, up to maxTreeTasks unless all are
// asked for; the task shown is always among them. more is how many are
// left out.
func (s *Shell) treeTasks(v *wsView, list []*taskView) (shown []*taskView, more int) {
	var active, rest []*taskView
	for _, tk := range list {
		if tk.meta.Pinned || tk.session.Running() || tk.starting || v.waiting(tk) {
			active = append(active, tk)
		} else {
			rest = append(rest, tk)
		}
	}
	shown = active
	for _, tk := range rest {
		if s.wsAll[v.ws.ID] || len(shown) < maxTreeTasks || tk.meta.ID == v.current && s.page == pageWS+v.ws.ID {
			shown = append(shown, tk)
		} else {
			more++
		}
	}
	return shown, more
}

// moreRow is a quiet row that unfolds or folds a list.
func moreRow(c *ui.Context, pal *palette, key, label string) bool {
	r := ui.Row(c).Key(key).Height(26).Padding(0, 8, 0, 38).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	col := pal.subtle
	if r.Hovered() {
		r.Background(pal.hover)
		col = c.Theme().TextMuted
	}
	r.Children(func() { ui.Text(c, label).FontSize(12).TextColor(col) })
	return r.Clicked()
}

// recentList is 最近会话: the conversations outside a project, in the
// default folder.
func (s *Shell) recentList(c *ui.Context, pal *palette) {
	sv := s.view(s.scratchID)
	if sv == nil {
		return
	}
	recent := ordered(sv)
	ui.Box(c).Height(8)
	action := ""
	if len(recent) > 0 {
		action = "新会话"
	}
	if sectionHead(c, pal, "最近会话", icCompose, action) {
		s.newTask(s.scratchID)
	}
	// With a project chosen, 新任务 goes there: this is the way back to the
	// default folder before it has a conversation.
	if len(recent) == 0 {
		if navRow(c, pal, "new-scratch", icCompose, "新会话", s.page == pageWS+s.scratchID && sv.current == "") {
			s.newTask(s.scratchID)
		}
		return
	}
	shown, more := s.treeTasks(sv, recent)
	for _, tk := range shown {
		s.taskRow(c, pal, sv, tk)
	}
	switch {
	case more > 0:
		if moreRow(c, pal, "more:"+sv.ws.ID, fmt.Sprintf("显示更多（%d）", more)) {
			s.showAll(sv.ws.ID, true)
		}
	case s.wsAll[sv.ws.ID] && len(recent) > maxTreeTasks:
		if moreRow(c, pal, "less:"+sv.ws.ID, "收起") {
			s.showAll(sv.ws.ID, false)
		}
	}
}

// taskRow is one task in the tree: how it is going, its title, and when it
// last moved (or that it waits on the user).
func (s *Shell) taskRow(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	sel := s.page == pageWS+v.ws.ID && v.current == tk.meta.ID
	title := taskTitle(tk)
	waiting := v.waiting(tk)
	running := tk.session.Running() || tk.starting
	renaming := s.renamingWS == v.ws.ID && s.renamingID == tk.meta.ID
	r := ui.Row(c).Key(tk.meta.ID).Height(30).Padding(0, 8, 0, 18).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(title).Transition(fade)
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		s.taskGlyph(c, pal, v, tk)
		if renaming {
			in := ui.TextInput(c, &s.renameDraft).Height(24).Grow(1).MinWidth(0).Label("重命名会话")
			if s.renameFocus {
				in.AutoFocus()
				s.renameFocus = false
			}
			switch {
			case in.Submitted():
				s.renameTask(v, tk, s.renameDraft)
				s.renamingWS, s.renamingID = "", ""
			case in.Shortcut(0, ui.KeyEscape):
				s.renamingWS, s.renamingID = "", ""
			}
			return
		}
		txt := ui.Text(c, title).FontSize(13).SingleLine().Grow(1).Shrink(1).MinWidth(0)
		if tk.meta.Unread {
			txt.FontWeight(600)
		} else if !sel {
			txt.TextColor(t.Text.Alpha(0.86))
		}
		if s.readOnly(tk) {
			tag(c, pal, wordReadOnly)
		}
		if tk.meta.Pinned {
			ui.Icon(c, icPin).Size(11, 11).TextColor(pal.subtle).Shrink(0)
		}
		if tk.meta.Unread {
			ui.Box(c).Size(6, 6).Radius(3).Background(pal.running).Shrink(0)
		}
		logo := s.localAgent(tk) != ""
		switch {
		case waiting:
			ui.Text(c, v.waitingStatus(tk).word).FontSize(11).FontWeight(500).TextColor(pal.waiting).Shrink(0)
		case running && logo:
			// The logo holds the glyph's place: the state goes here.
			stateMark(c, pal, markRun)
		case running:
		case logo && (tk.err != "" || endedShort(tk.session) != nil && endedShort(tk.session).IsError):
			stateMark(c, pal, markFail)
		default:
			ui.Text(c, when(tk.meta.UpdatedAt)).FontSize(11).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
		}
	})
	if !renaming {
		r.PopoverMenu(func(m *ui.Menu) {
			s.taskContextMenu(m, v, tk, sel)
		})
		if r.Clicked() {
			s.openTask(v, tk.meta.ID)
		}
	}
}

// taskContextMenu populates the right-click menu of a session row in the left
// sidebar (both workspace tasks and 最近会话), modeled after Codex's session menu.
func (s *Shell) taskContextMenu(m *ui.Menu, v *wsView, tk *taskView, sel bool) {
	sess := tk.session
	if m.Item("重命名").Chosen() {
		s.renamingWS, s.renamingID = v.ws.ID, tk.meta.ID
		s.renameDraft = taskTitle(tk)
		s.renameFocus = true
	}
	pinLabel := "置顶"
	if tk.meta.Pinned {
		pinLabel = "取消置顶"
	}
	if m.Item(pinLabel).Chosen() {
		s.setTaskPinned(v, tk, !tk.meta.Pinned)
	}
	unreadLabel := "标记为未读"
	if tk.meta.Unread {
		unreadLabel = "标记为已读"
	}
	if m.Item(unreadLabel).Chosen() {
		s.setTaskUnread(v, tk, !tk.meta.Unread)
	}

	m.Separator()
	if !sel && m.Item("打开会话").Chosen() {
		s.openTask(v, tk.meta.ID)
	}
	if !tk.isTerminal() && sess.Running() && !tk.stopping && m.Item("停止任务").Chosen() {
		s.stop(v, tk)
	}
	if tk.meta.Worktree != nil {
		if m.Item("查看改动").Chosen() {
			s.openTaskDiff(v.ws.ID, tk.meta.ID)
		}
		if !tk.isTerminal() {
			busy := sess.Running() || tk.merging
			if m.Item("合并到工作区").Disabled(busy).Chosen() {
				s.mergeTask(v, tk)
			}
		}
	} else if !tk.isTerminal() && s.App != nil && s.App.LayerStatus(v.ws.ID, tk.meta.ID).Layer != nil {
		if m.Item("查看改动").Chosen() {
			s.openLayerDiff(v.ws.ID, tk.meta.ID, taskTitle(tk))
		}
	}
	if s.handoverBlocked(v, tk) == "" && m.Item("在终端里打开").Chosen() {
		s.openInTerminal(v, tk)
	}
	dir := taskDir(v, tk)
	if s.Reveal != nil && dir != "" && m.Item("在文件夹中显示").Chosen() {
		go s.Reveal(dir)
	}
	m.Submenu("复制", func(sub *ui.Menu) {
		if sub.Item("复制标题").Chosen() {
			s.copyText(taskTitle(tk))
		}
		if sub.Item("复制会话 ID").Chosen() {
			s.copyText(tk.meta.ID)
		}
		if dir != "" && sub.Item("复制目录路径").Chosen() {
			s.copyText(dir)
		}
	})

	m.Separator()
	removeDisabled := sess.Running()
	if tk.isTerminal() && tk.term != nil {
		removeDisabled = tk.term.term != nil
	}
	if m.Item("从列表移除").Disabled(removeDisabled).Chosen() {
		s.removeTask(v, tk)
	}
	if tk.confirmDiscard {
		if m.Item("丢弃改动并删除").Disabled(sess.Running()).Chosen() {
			tk.confirmDiscard = false
			s.forgetDiscard(v, tk, true)
		}
	}
}

// taskGlyph is a task's state before its title: waiting on the user,
// running, failed, started by a plugin or the cloud bot, or at rest.
func (s *Shell) taskGlyph(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	short := endedShort(tk.session)
	ui.Row(c).Width(14).Justify(ui.Center).Shrink(0).Children(func() {
		if id := s.localAgent(tk); id != "" {
			// The user's own agent (a terminal session's, a native
			// runtime's): its logo; the state is at the row's end.
			agentMark(c, id, 14)
			return
		}
		switch {
		case v.waiting(tk):
			stateMark(c, pal, markWait)
		case tk.session.Running() || tk.starting:
			stateMark(c, pal, markRun)
		case tk.err != "" || short != nil && short.IsError:
			stateMark(c, pal, markFail)
		case tk.isTerminal():
			ui.Icon(c, icTerminal).Size(12, 12).TextColor(pal.subtle)
		case tk.meta.Source != "" && s.face(tk.meta.Source) != nil && tk.meta.Source != v.ws.OwnerName():
			avatar(c, s.face(tk.meta.Source), 14)
		case tk.meta.Source != "":
			ui.Icon(c, icCloud).Size(12, 12).TextColor(pal.subtle)
		default:
			ui.Box(c).Size(5, 5).Radius(2.5).Background(pal.subtle.Alpha(0.6))
		}
	})
}

func initial(name string) string {
	for _, r := range strings.TrimSpace(name) {
		return strings.ToUpper(string(r))
	}
	return "A"
}

// shortDir shows a folder with the home directory as ~.
func shortDir(dir string) string {
	for _, home := range []string{"/Users/", "/home/"} {
		if strings.HasPrefix(dir, home) {
			if i := strings.IndexByte(dir[len(home):], '/'); i >= 0 {
				return "~" + dir[len(home)+i:]
			}
			return "~"
		}
	}
	return dir
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// when is a short time for the task list: the time today, else the date.
func when(t time.Time) string {
	t = t.Local()
	now := time.Now()
	switch {
	case t.After(startOfDay(now)):
		return t.Format("15:04")
	case t.Year() == now.Year():
		return fmt.Sprintf("%d月%d日", t.Month(), t.Day())
	}
	return t.Format("2006-01-02")
}

// assistantSection is the sidebar's 助手: Index and the plugins'
// assistants, then the other bots, under 新建 bot.
func (s *Shell) assistantSection(c *ui.Context, pal *palette) {
	as, others := s.assistants(), s.otherContacts()
	if len(as)+len(others) > 0 {
		// 新建 bot starts Loom's interview.
		action := ""
		if _, ok := s.maker(); ok {
			action = "新建 bot"
		}
		if sectionHead(c, pal, "助手", icPlus, action) {
			s.newBot()
		}
		for _, n := range as {
			// The assistant's own pages belong to it too.
			own := s.page == n.page || strings.HasPrefix(s.page, pageView+strings.TrimPrefix(n.page, pageInbox)+"#")
			// Index's row counts her own tasks, as the bots' count their
			// cards.
			index := s.assistantPlugin() != "" && n.page == pageInbox+s.assistantPlugin()
			if listRow(c, pal, n.page, n.title, own, func() {
				avatar(c, n.avatar, 20)
				ui.Text(c, n.title).FontSize(13).SingleLine().Grow(1).MinWidth(0)
				if index {
					running, waiting := s.indexWork()
					workTag(c, pal, running, waiting)
				}
				unreadTag(c, pal, s.unread(strings.TrimPrefix(n.page, pageInbox)))
			}) {
				s.page = n.page
			}
		}
		// The other bots, by latest message (ADR 0012).
		for _, ct := range others {
			s.contactRow(c, pal, ct)
		}
	}
}

// sidebarState is the sidebar tree's state kept on Shell.
type sidebarState struct {
	wsOpen      map[string]bool // workspaces opened or folded in the sidebar's tree, by id
	wsAll       map[string]bool // workspaces listing all their tasks, by id
	renamingWS  string          // workspace of the sidebar task being renamed inline
	renamingID  string          // task id being renamed inline; "" when none
	renameDraft string          // editable title while renaming inline
	renameFocus bool            // focus the inline rename input on its first frame
}

package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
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

// railW is the width of the rail left of the sidebar.
const railW float32 = 44

// rail is the strip left of the sidebar: the pages one goes to now and
// then, as icons — 搜索, 插件, 技能, MCP and the plugins' own pages — and
// the settings at its foot.
func (s *Shell) rail(c *ui.Context, pal *palette) {
	if bar := c.TitleBar(); bar.Height > gutter {
		ui.Row(c).Height(bar.Height - gutter).Shrink(0).DragWindow()
	} else {
		ui.Box(c).Height(6)
	}
	ui.Column(c).Grow(1).AlignItems(ui.Center).Gap(4).Padding(4, 0, 8).Children(func() {
		// The sidebar folds away to give the page its width, the rail staying
		// where it is so the way back is always here. A window too narrow for
		// the list beside the page folds it by itself, but the switch stays:
		// folded by hand or by the window's width, the way back is this same
		// button, or the rail would be a door with no handle.
		shown := s.sidebarShown(c)
		label := "收起侧栏"
		if !shown {
			label = "展开侧栏"
		}
		if iconButton(c, pal, icSidebar, label, shown).Clicked() {
			s.sidebarOff = shown
			s.sidebarOn = !shown
		}
		if iconButton(c, pal, icSearch, withKey("搜索", "K"), false).Clicked() {
			s.openPalette()
		}
		ui.Box(c).Height(1).Width(20).Background(pal.hairline).Margin(4, 0)
		if iconButton(c, pal, icPuzzle, "插件", s.underPlugins()).Clicked() {
			s.openPlugins()
		}
		for _, m := range s.morePages() {
			ic := m.ic
			if ic == nil {
				ic = icChat
			}
			sel := (m.page != "" && s.page == m.page) || (m.here != nil && m.here())
			if iconButton(c.Key("rail:"+m.key), pal, ic, m.title, sel).Clicked() {
				m.open()
			}
		}
		ui.Spacer(c)
		b := iconButton(c, pal, icGear, withKey("设置", ","), s.page == PageSettings)
		if b.Clicked() {
			s.page = PageSettings
		}
	})
}

// sidebar is the left pane: Index, 看板 (with what waits on the user),
// 自动化 and a row of the bots, then the tasks under the project each
// belongs to, the ones outside a project under 默认文件夹; the device it runs on at
// the foot. The pages one goes to now and then are on the rail.
func (s *Shell) sidebar(c *ui.Context, pal *palette) {
	t := c.Theme()
	if bar := c.TitleBar(); bar.Height > gutter {
		// The window's buttons sit here.
		ui.Row(c).Height(bar.Height - gutter).Shrink(0).DragWindow()
	} else {
		ui.Box(c).Height(6)
	}
	ui.Column(c).Padding(0, 8, 8).Gap(1).Children(func() {
		// Index first: tell her what to do, and she makes the project, the
		// task and hands it to a bot.
		s.indexRow(c, pal)
		ui.Box(c).Height(4)
		// 看板 holds what waits on the user too: its count is 待处理's.
		n := s.waitingTotal()
		waiting := false
		board := hintRow(c, pal, PageTasks, "看板", "2", s.page == PageTasks || s.page == PageWaiting, func() {
			ic := ui.Icon(c, icList).Size(15, 15).TextColor(t.TextMuted)
			if n > 0 {
				ic.TextColor(t.Danger)
			}
			ui.Text(c, "看板").FontSize(13).Grow(1)
			if n > 0 {
				b := ui.Row(c).Key("waiting-count").Height(28).MinWidth(28).AlignItems(ui.Center).Justify(ui.Center).
					Cursor(ui.CursorPointer).Focusable().Label(fmt.Sprintf("查看 %d 件待处理事项", n)).Tooltip(withKey("待处理", "1"))
				b.Children(func() { countTag(c, t.Danger, n) })
				waiting = b.Clicked()
			}
		})
		if waiting {
			s.showWaiting()
		} else if board {
			s.page = PageTasks
		}
		if navRow(c, pal, "automations", icClock, "自动化", s.page == PageAutomations) {
			s.openAutomationsPage()
		}
		if s.cloisterMember.joined() {
			if navRow(c, pal, PageCloister, icCloud, "连廊", s.page == PageCloister) {
				s.openCloisterPage()
			}
		}
		s.botSection(c, pal)
	})
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(4, 8, 12).Gap(1).Children(func() {
			s.projectSection(c, pal)
		})
	})
	ui.Column(c).Padding(8, 8, 8).Gap(4).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		s.relaunchButton(c)
		s.deviceMenu(c, pal)
		s.deviceSwitcher(c, pal)
	})
}

// sideTasksShown is how many tasks a project lists before 显示更多.
const sideTasksShown = 6

// projectSection is the tasks, under the project each belongs to; those
// outside a project under 默认文件夹. A project's head folds it and starts a
// task in it.
func (s *Shell) projectSection(c *ui.Context, pal *palette) {
	t := c.Theme()
	ui.Row(c).Height(30).Padding(8, 4, 0, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "项目").FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Grow(1)
		s.sidebarSortSwitch(c, pal)
		if smallIconButton(c, pal, icFolder, "创建项目：选一个文件夹，或新建一个").Clicked() {
			s.createWorkspace()
		}
	})
	// The user's own projects first, then the organization's in a group of
	// their own: opening a project of the organization does not take the
	// local ones off the sidebar.
	var org []string
	for _, w := range s.projects() {
		if w.OwnerName() != workspace.Personal {
			org = append(org, w.ID)
			continue
		}
		s.wsGroup(c, pal, w.ID, w.Name, icFolder)
	}
	if s.scratchID != "" {
		s.wsGroup(c, pal, s.scratchID, scratchName, icChat)
	}
	if len(org) > 0 {
		ui.Row(c).Height(30).Padding(8, 4, 0, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "组织项目").FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Grow(1)
		})
		for _, id := range org {
			if v := s.view(id); v != nil {
				s.wsGroup(c, pal, v.ws.ID, v.ws.Name, icCloud)
			}
		}
	}
}

func (s *Shell) sidebarSortSwitch(c *ui.Context, pal *palette) {
	t := c.Theme()
	ui.Row(c).Height(24).Padding(2).Radius(7).Background(pal.hover).AlignItems(ui.Center).Children(func() {
		for _, opt := range []struct {
			name, tip string
			gtd       bool
		}{
			{"时间", "置顶优先，其余按创建时间从新到旧排列", false},
			{"GTD", "置顶优先，再按等你处理、出错、可继续、进行中、已完成排列", true},
		} {
			selected := s.settings.SidebarGTD == opt.gtd
			b := ui.Row(c).Key("sidebar-sort-"+opt.name).Height(20).Padding(0, 8).Radius(radS).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(opt.name + " 排序").Tooltip(opt.tip)
			color := t.TextMuted
			if selected {
				b.Background(t.Accent.Alpha(0.14))
				color = t.Accent
			} else if b.Hovered() {
				b.Background(pal.hover)
			}
			b.Children(func() { ui.Text(c, opt.name).FontSize(11.5).FontWeight(600).TextColor(color) })
			if b.Clicked() && !selected {
				s.settings.SidebarGTD = opt.gtd
				s.saveSettings(s.settings)
			}
		}
	})
}

// sidebarTasks keeps creation order within each priority. Compute status once
// per task before sorting, including tasks hidden behind 显示更多.
func (s *Shell) sidebarTasks(v *wsView) []*taskView {
	if !s.settings.SidebarGTD || len(v.tasks) < 2 {
		return ordered(v)
	}
	rank := make(map[*taskView]int, len(v.tasks))
	for _, tk := range v.tasks {
		if tk.term != nil {
			m, word := s.termStatus(v, tk)
			rank[tk] = gtdRank(taskStatus{m, word})
		} else if st, ok := s.statusOf(v, tk); ok {
			rank[tk] = gtdRank(st)
		} else {
			rank[tk] = gtdRank(taskStatus{markRest, ""})
		}
	}
	return orderedByRank(v, rank)
}

func gtdRank(st taskStatus) int {
	switch st.mark {
	case markWait:
		return 0
	case markFail:
		return 1
	case markStop, markRest:
		if st.word == wordWaitRuntime || st.word == wordQueued {
			return 3
		}
		return 2
	case markRun:
		return 3
	default:
		return 4
	}
}

// sideTaskIndent is how far a project's tasks sit in from its head, so
// their titles line up under the project's name, past its icon.
const sideTaskIndent = 30

// wsGroup is one workspace in the sidebar: its icon and name, which fold
// it, and its tasks indented under it in the selected order.
func (s *Shell) wsGroup(c *ui.Context, pal *palette, id, name string, ic *ui.SVG) {
	t := c.Theme()
	v := s.view(id)
	if v == nil {
		return
	}
	folded := s.wsFolded[id]
	head := ui.Row(c).Key("ws:"+id).Height(30).Margin(8, 0, 0, 0).Padding(0, 4, 0, 8).Gap(8).AlignItems(ui.Center).Radius(8).
		Cursor(ui.CursorPointer).Focusable().Label(name).Transition(fade)
	if head.Hovered() {
		head.Background(pal.hover)
	}
	head.Children(func() {
		ui.Icon(c, ic).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, name).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		arrow := ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle)
		target := float32(0)
		if folded {
			target = -90
		}
		arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
		ui.Spacer(c)
		if smallIconButton(c, pal, icPlus, "在「"+name+"」里新建任务").Clicked() {
			s.newTask(id)
		}
	})
	if head.Clicked() {
		if s.wsFolded == nil {
			s.wsFolded = map[string]bool{}
		}
		s.wsFolded[id] = !folded
	}
	if folded {
		return
	}
	tasks := s.sidebarTasks(v)
	if len(tasks) == 0 {
		ui.Text(c, "还没有任务").FontSize(12).TextColor(pal.subtle).Padding(4, 8, 8, sideTaskIndent)
		return
	}
	all := s.wsShowAll[id]
	for i, tk := range tasks {
		if !all && i >= sideTasksShown && tk.meta.ID != v.current {
			continue
		}
		s.taskRow(c, pal, v, tk)
	}
	if len(tasks) > sideTasksShown {
		label := "显示更多"
		if all {
			label = "收起"
		}
		r := ui.Row(c).Key("ws-more:"+id).Height(26).Padding(0, 8, 0, sideTaskIndent).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(label)
		if r.Hovered() {
			r.Background(pal.hover)
		}
		r.Children(func() { ui.Text(c, label).FontSize(12).TextColor(pal.subtle) })
		if r.Clicked() {
			if s.wsShowAll == nil {
				s.wsShowAll = map[string]bool{}
			}
			s.wsShowAll[id] = !all
		}
	}
}

// taskRow is one task in the sidebar: its title, and at its end what it is
// doing (running, waiting on the user) or that it has news.
func (s *Shell) taskRow(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	id := tk.meta.ID
	if !s.renameOnBoard && s.renamingWS == v.ws.ID && s.renamingID == id {
		ui.Row(c).Key("task-rename:"+v.ws.ID+id).Padding(2, 4, 2, sideTaskIndent-4).Children(func() { s.taskRenameField(c, v, tk) })
		return
	}
	sel := s.page == pageWS+v.ws.ID && v.current == id
	title := taskTitle(tk)
	r := ui.Row(c).Key("task:"+v.ws.ID+id).Height(30).Padding(0, 8, 0, sideTaskIndent).Gap(8).AlignItems(ui.Center).Radius(8).
		Cursor(ui.CursorPointer).Focusable().Label(title).Transition(fade)
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		if tk.meta.Pinned {
			ui.Icon(c, icPin).Size(12, 12).TextColor(pal.subtle).Shrink(0)
		}
		txt := ui.Text(c, title).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if tk.meta.Unread {
			txt.FontWeight(600)
		}
		switch st, ok := s.statusOf(v, tk); {
		case tk.term != nil:
			if m, _ := s.termStatus(v, tk); m == markRun || m == markWait {
				stateMark(c, pal, m)
			}
		case ok && (st.mark == markRun || st.mark == markWait || st.mark == markFail || st.mark == markStop):
			stateMark(c, pal, st.mark)
		case tk.meta.Unread:
			ui.Box(c).Size(8, 8).Radius(radS).Background(pal.running).Shrink(0)
		}
	})
	r.PopoverMenu(func(m *ui.Menu) { s.taskContextMenu(m, v, tk, false) })
	if r.Clicked() {
		s.openTask(v, id)
	}
}

// underPlugins reports whether the page shown is the unified 插件 page, the
// market plugin's own page, or a plugin detail page that has no sidebar entry.
func (s *Shell) underPlugins() bool {
	if s.page == PagePlugins {
		return true
	}
	if m := s.marketNav(); m != nil && s.page == m.page {
		return true
	}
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

// indexRow is Index herself, first of the bots: her picture, what she is
// doing, and when she last answered; a click opens her conversation.
func (s *Shell) indexRow(c *ui.Context, pal *palette) {
	// How many things wait on the user is said once, on 看板's badge below:
	// her line says what she is doing, not the count again.
	running, _ := s.indexWork()
	waiting := s.waitingTotal()
	page := s.indexPage()
	r := ui.Row(c).Key("index-card").Padding(8, 8).Gap(8).AlignItems(ui.Start).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(s.agentName()).Transition(fade)
	switch {
	case page != "" && s.page == page:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		avatar(c, s.indexFace(), 24)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, s.agentName()).FontSize(13).FontWeight(550).SingleLine().Shrink(1).MinWidth(0)
				ui.Spacer(c)
				if at, ok := s.indexLastReply(); ok && at.After(startOfDay(time.Now())) {
					ui.Text(c, at.Local().Format("15:04")).FontSize(10.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
				}
			})
			ui.Text(c, indexState(running, waiting)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
	})
	if r.Clicked() {
		s.openIndex()
	}
}

// indexState is what Index is doing, in a few words under her name.
func indexState(running, waiting int) string {
	switch {
	case waiting > 0:
		return "有事情等你"
	case running > 0:
		return fmt.Sprintf("在忙 · %d 个任务", running)
	}
	return "在线 · 说一句就开始"
}

// indexPage is her conversation's page: her own view when her assistant
// plugin is here, "" when she has none.
func (s *Shell) indexPage() string {
	if p := s.assistantPlugin(); p != "" {
		return pageInbox + p
	}
	return ""
}

// indexFace is her picture, unified with her bot contact across all views.
func (s *Shell) indexFace() *ui.Bitmap {
	return s.botAvatar(s.indexContact())
}

// openIndex opens her conversation: her own view when her assistant plugin
// is here, else her card's page (her contact, which nothing is sent to).
func (s *Shell) openIndex() {
	if p := s.indexPage(); p != "" {
		s.page = p
		return
	}
	for _, ct := range s.bots.contacts {
		if ct.ID == bots.IndexID {
			s.openBot(ct)
			return
		}
	}
}

// indexLastReply is when Index last answered in her conversation.
func (s *Shell) indexLastReply() (time.Time, bool) {
	p := s.assistantPlugin()
	if p == "" {
		return time.Time{}, false
	}
	ch := s.chats[p]
	if ch == nil {
		return time.Time{}, false
	}
	var at time.Time
	for _, e := range ch.entries {
		if e.out != nil && e.out.ts.After(at) {
			at = e.out.ts
		}
		if e.item != nil {
			if ts, err := time.Parse(time.RFC3339, e.item.TS); err == nil && ts.After(at) {
				at = ts
			}
		}
	}
	return at, !at.IsZero()
}

// morePage is one page under 更多.
type morePage struct {
	key, title string
	ic         *ui.SVG
	page       string      // the page a click shows, "" when open does the work
	open       func()      // what a click does
	here       func() bool // whether the page shown is this one, when it is not its id
	aside      func()      // drawn at the row's end
}

// morePages are the pages under 更多: 技能, MCP, then the plugins' own
// pages but the market's, which is the head's 插件.
func (s *Shell) morePages() []morePage {
	market := s.marketNav()
	out := []morePage{
		{key: pageSkills, title: "技能", ic: icSparkle, page: pageSkills, open: s.openSkills},
		{key: pageMCP, title: "MCP", ic: icPlug, page: pageMCP, open: s.openMCP},
	}
	for _, n := range s.pluginNav() {
		n := n
		if market != nil && n.page == market.page {
			continue // the head's 插件
		}
		out = append(out, morePage{key: n.page, title: n.title, ic: n.icon, page: n.page, open: func() { s.page = n.page }})
	}
	return out
}

// marketNav is the market plugin's own page in the sidebar, nil when it
// puts none there: the head's 插件 opens it, else the settings' 插件 tab.
func (s *Shell) marketNav() *navItem {
	for _, n := range s.pluginNav() {
		if n.page == pagePlugin+marketPlugin || strings.HasPrefix(n.page, pageView+marketPlugin+"#") {
			n := n
			return &n
		}
	}
	return nil
}

// botSection is the bots, as a row of their pictures under 自动化: each
// with its own waiting work on its corner, its name on hover; 新 bot ends
// the row.
func (s *Shell) botSection(c *ui.Context, pal *palette) {
	list := s.otherContacts()
	_, canMake := s.maker()
	if len(list) == 0 && !canMake {
		return
	}
	// A heading says what the row of pictures is, the same word 新 bot uses.
	ui.Row(c).Key("bots:head").Height(22).Padding(8, 4, 0, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "bot").FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
	})
	// One row, whatever the number of bots: the row of pictures scrolls
	// aside, so 新 bot stays on the line instead of wrapping under it alone.
	ui.Row(c).Key("bots").Gap(4).Padding(0, 4, 4, 8).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).Shrink(1).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				for _, ct := range list {
					s.botRow(c, pal, ct)
				}
			})
		})
		if canMake {
			// 新 bot is not one of the pictures: the gap sets it apart from
			// the row that grows into a name on hover.
			ui.Box(c).Width(4).Shrink(0)
			b := ui.Row(c).Key("bots:new").Width(botTileW).Height(botTileW).Radius(8).AlignItems(ui.Center).Justify(ui.Center).
				Cursor(ui.CursorPointer).Focusable().Label("新 bot").Tooltip("新 bot").BorderWidth(1, 1, 1, 1).BorderColor(pal.hairline)
			if b.Hovered() {
				b.Background(pal.hover)
			}
			b.Children(func() {
				ui.Icon(c, icPlus).Size(13, 13).TextColor(pal.subtle)
			})
			if b.Clicked() {
				s.newBot()
			}
		}
	})
}

// botTileW is the side of a bot's square in the sidebar's row.
const botTileW float32 = 36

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

// botRow is one bot in the sidebar's row: its picture, and its name beside
// it once the pointer is on it or its page is in front; how many of its
// cards wait on the user is on its corner, and its latest news on hover.
func (s *Shell) botRow(c *ui.Context, pal *palette, ct app.Contact) {
	t := c.Theme()
	page := botPage(ct.Home, ct.ID)
	waiting, running := s.botWork(ct)
	tip := ct.Name
	if line := botLine(ct, waiting, running); line != "" {
		tip += "\n" + line
	}
	sel := s.page == page
	r := ui.Row(c).Key(page).Height(botTileW).Radius(8).AlignItems(ui.Center).Justify(ui.Center).Gap(4).
		Cursor(ui.CursorPointer).Focusable().Label(ct.Name).Tooltip(tip).Transition(fade).Shrink(0)
	switch {
	case sel:
		// The bot whose page is in front is ringed, in the tile's own
		// width: a picture that grew into a pill would push the rest of the
		// row, 新 bot with it, about as the page changes.
		r.BorderWidth(2).BorderColor(t.Accent.Alpha(0.45))
	case r.Hovered():
		r.Background(pal.hover)
	}
	// The row of pictures says who each one is: its name stands beside it
	// while the pointer is on it.
	named := !sel && r.Hovered()
	if named {
		r.Padding(0, 8)
	} else {
		r.Width(botTileW)
	}
	if ct.Status == "offline" || ct.Status == "disabled" {
		r.Opacity(0.5)
	}
	r.Children(func() {
		s.botFace(c, ct, 26)
		if named {
			ui.Text(c, ct.Name).FontSize(12).FontWeight(500).SingleLine().Shrink(0)
		}
		if n := len(waiting); n > 0 {
			ui.Row(c).Absolute().Top(-2).Right(-2).Children(func() {
				countTag(c, pal.waiting, n)
			})
		}
	})
	if r.Clicked() {
		s.openBot(ct)
	}
}

// botLine is a bot's latest news in one line: what it said last, else what
// it is doing, else that it is there.
func botLine(ct app.Contact, waiting, running []app.BoardItem) string {
	if ct.Last != nil {
		if text := oneLine(markdownPlain(ct.Last.Text)); text != "" {
			return clipRunes(text, 40)
		}
	}
	switch {
	case len(waiting) > 0:
		return fmt.Sprintf("%d 件事等你点头 · %s", len(waiting), waiting[0].Title)
	case len(running) > 0:
		return fmt.Sprintf("正在做「%s」", clipRunes(running[0].Title, 24))
	}
	_, word := contactPresence(ct)
	return word
}

// markdownPlain is a message's text without its Markdown marks, for the one
// line a sidebar row gives it.
func markdownPlain(s string) string {
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.Join(strings.Fields(s), " ")
}

func initial(name string) string {
	for _, r := range strings.TrimSpace(name) {
		return strings.ToUpper(string(r))
	}
	return "A"
}

// shortDir shows a folder with the home directory as ~.
// shortHomePaths is the home folder as ~ anywhere in a string: a command a
// step ran says ~/project, not /Users/someone/project.
func shortHomePaths(s string) string {
	for _, home := range []string{"/Users/", "/home/"} {
		for {
			i := strings.Index(s, home)
			if i < 0 {
				break
			}
			rest := s[i+len(home):]
			// The path under the home folder, up to what ends it.
			end := len(rest)
			if k := strings.IndexAny(rest, " \t\n\"'`;|&)"); k >= 0 {
				end = k
			}
			if end == 0 {
				break
			}
			path := rest[:end]
			if j := strings.IndexByte(path, '/'); j >= 0 {
				path = path[j:] // the user's own folder is ~ itself
			} else {
				path = ""
			}
			s = s[:i] + "~" + path + rest[end:]
		}
	}
	return s
}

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

// when is a short time for a list: the time today, else the date.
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

// sidebarState is the sidebar's own state kept on Shell, and the inline
// rename a task row of 任务 carries.
type sidebarState struct {
	sidebarOff    bool            // the sidebar is folded away, the rail staying
	sidebarOn     bool            // the sidebar is asked for in a window too narrow for it
	wsFolded      map[string]bool // workspaces whose tasks the sidebar folds away
	wsShowAll     map[string]bool // workspaces listing all their tasks, past sideTasksShown
	renamingWS    string          // workspace of the task being renamed inline
	renamingID    string          // task id being renamed inline; "" when none
	renameDraft   string          // editable title while renaming inline
	renameFocus   bool            // focus the inline rename input on its first frame
	renameOnBoard bool            // edit the board row rather than its sidebar twin
}

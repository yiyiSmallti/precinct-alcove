package shell

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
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

// The window has one column of navigation, the sidebar, and no strip of icons
// beside it: what is not a bot or a task is in 更多页面, a menu at its head.

// headBtn is a button of the sidebar's head and of its rail.
const headBtn float32 = 28

// sidebarHead is the row at the sidebar's top, on one line with the window's
// own buttons and the switch beside them (switchLeft): 更多页面, 通知, 搜索.
func (s *Shell) sidebarHead(c *ui.Context, pal *palette) {
	ui.Row(c).Key("side-head").Height(barHeight(c)).Padding(0, 8, 0, switchLeft(c)+headBtn).Gap(4).Shrink(0).
		AlignItems(ui.Center).Justify(ui.End).DragWindow().Children(func() {
		s.moreButton(c, pal)
		s.notificationBell(c, pal)
		s.searchButton(c, pal)
	})
}

// switchLeft is where the sidebar's switch stands, folded or not: right after
// the window's own buttons, on their line, and with none of them here, over
// the middle of the rail.
func switchLeft(c *ui.Context) float32 {
	if c.TitleBar().Left > 0 {
		return railWidth(c) + 4
	}
	return (railW - headBtn) / 2
}

// takeHeadRoom is headRoom for the title bar that asks first, the one at the
// page's top left; what is drawn after it stands elsewhere and gets none.
func (pal *palette) takeHeadRoom() float32 {
	room := pal.headRoom
	pal.headRoom = 0
	return room
}

// railW is the sidebar's width folded, where no window buttons ask for more.
const railW float32 = rosterFace + 2*14

// railWidth is the folded sidebar's width: the window's own buttons stand
// over it whole, as far from its right edge as from the window's left.
func railWidth(c *ui.Context) float32 {
	if left := c.TitleBar().Left; left > 0 {
		return max(railW, left+TrafficLightX)
	}
	return railW
}

// sidebarRail is the sidebar folded: the bots' pictures in the list's order
// under the window's own buttons, a click on one opening its conversation,
// and at the foot the ways to the other pages, 看板's count among them.
func (s *Shell) sidebarRail(c *ui.Context, pal *palette, sum waitSum) {
	ui.Box(c).Key("rail-head").Height(barHeight(c)).Shrink(0).DragWindow()
	s.botRoster(c, pal, true)
	ui.Column(c).Key("rail-foot").Padding(8, 0, (footH-headBtn)/2).Gap(4).Shrink(0).AlignItems(ui.Center).Children(func() {
		s.pageButtons(c, pal, sum)
		s.settingsButton(c, pal)
	})
}

// settingsButton is 设置 at the sidebar's foot, folded or not.
func (s *Shell) settingsButton(c *ui.Context, pal *palette) {
	name := s.extensionText("settings", tx("设置"))
	if iconButton(c.Key("side-settings"), pal, icGear, name, false).Size(headBtn, headBtn).Tooltip(s.shortcutTip(name, "settings")).Clicked() {
		s.page = PageSettings
	}
}

// pageButtons are the ways to the pages that are not a bot, where the whole
// sidebar is not there to hold them: on its rail and in settings' title bar.
func (s *Shell) pageButtons(c *ui.Context, pal *palette, sum waitSum) {
	s.boardButton(c, pal, sum)
	s.searchButton(c, pal)
	s.notificationBell(c, pal)
	s.moreButton(c, pal)
}

func (s *Shell) searchButton(c *ui.Context, pal *palette) {
	if iconButton(c, pal, icSearch, tx("搜索"), false).Size(headBtn, headBtn).Tooltip(s.shortcutTip(tx("搜索"), "palette")).Clicked() {
		s.openPalette()
	}
}

// sidebarSwitch folds the sidebar to the bots' pictures to give the page its
// width, and brings it back; folded by hand, it is still so the next time. A
// window too narrow for the list beside the page folds it by itself, but the
// switch stays: folded by hand or by the window's width, the way back is this
// same button.
func (s *Shell) sidebarSwitch(c *ui.Context, pal *palette, sum waitSum) {
	shown := s.sidebarShown(c)
	label := tx("收起侧栏")
	if !shown {
		label = tx("展开侧栏")
	}
	b := iconButton(c.Key("side-switch"), pal, icSidebar, label, false).Size(headBtn, headBtn)
	// 看板 put away takes its count with it: the switch keeps a dot of the
	// same count in the same color (waitSum), so what waits on the user is
	// never out of sight.
	if s.navHidden(navBoard) && sum.n > 0 {
		tip := fmt.Sprintf(tx("待处理 %d 件"), sum.n)
		b.Tooltip(label + " · " + tip)
		cornerDot(c, b, sum.tone(c, pal), tip)
	}
	if !b.Clicked() {
		return
	}
	s.sidebarOff = shown
	s.sidebarOn = !shown
	if w, _ := c.Size(); w >= narrowWin && s.deviceSettings().Interface.SidebarFolded != shown {
		s.setInterface(func(o *app.InterfaceOptions) { o.SidebarFolded = shown })
	}
}

// cornerDot is a mark on the corner of an icon button.
func cornerDot(c *ui.Context, b ui.Element, color ui.Color, label string) {
	b.Children(func() {
		ui.Box(c).Size(8, 8).Radius(radS).Background(color).Absolute().Right(2).Top(2).Label(label)
	})
}

// moreGroups are the groups of 更多页面's menu, without the ones the user put
// away: the work; what was said and made; what extends Alcove; the plugins'
// own pages; 反馈 and 设置.
func (s *Shell) moreGroups() [][]morePage {
	settings := s.extensionText("settings", tx("设置"))
	var out [][]morePage
	for _, g := range [][]morePage{s.workPages(), s.recordPages(), s.morePages(), s.pluginPages(), {
		{key: navFeedback, title: tx("反馈"), open: s.openFeedback},
		{key: PageSettings, title: settings, page: PageSettings, open: func() { s.page = PageSettings }},
	}} {
		g = slices.DeleteFunc(g, func(m morePage) bool { return s.navHidden(m.key) })
		if len(g) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// moreButton is 更多页面: a menu of every page that is not a bot, a task or
// 看板, lit while one of them is in front.
func (s *Shell) moreButton(c *ui.Context, pal *palette) {
	groups := s.moreGroups()
	front := func(m morePage) bool { return m.page != "" && s.page == m.page || m.here != nil && m.here() }
	on, updates := false, false
	for _, g := range groups {
		for _, m := range g {
			on = on || front(m)
			updates = updates || m.key == navPlugins && s.pluginUpdatesAvailable()
		}
	}
	b := iconButton(c.Key("more-pages"), pal, icMore, tx("更多页面"), on).Size(headBtn, headBtn)
	if updates {
		b.Tooltip(tx("更多页面") + " · " + tx("插件有更新"))
		// An update is news, not a failure: red is only for what failed.
		cornerDot(c, b, pal.running, tx("插件有更新"))
	}
	b.PopoverMenuButton(func(menu *ui.Menu) {
		for i, g := range groups {
			if i > 0 {
				menu.Separator()
			}
			for _, m := range g {
				title := m.title
				if m.key == navPlugins && updates {
					title += " · " + tx("有更新")
				}
				if menu.Item(title).Checked(front(m)).Chosen() {
					m.open()
				}
			}
		}
	})
}

// sidebar is the left pane: the bots under their heading, one row each like
// the contacts of a messenger, Index first; then the tasks, folded under one
// line until the user opens them; the device it runs on at the foot. The
// other pages are in 更多页面.
func (s *Shell) sidebar(c *ui.Context, pal *palette, sum waitSum) {
	t := c.Theme()
	s.sidebarHead(c, pal)
	ui.Column(c).Padding(0, 8, 4).Shrink(0).Children(func() { s.botHeading(c, pal) })
	s.botRoster(c, pal, false)
	s.taskSection(c, pal, sum)
	// What comes and goes stands over the foot's line, so that the line stays
	// the one the status bar draws beside it.
	ui.Column(c).Padding(0, 8).Gap(4).Shrink(0).Children(func() {
		s.setupGuideSidebarEntry(c, pal)
		s.relaunchButton(c)
		s.deviceMenu(c, pal)
	})
	ui.Column(c).Key("sidebar-foot").Height(footH).Shrink(0).Justify(ui.Center).Padding(0, 8).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			bar := ui.Row(c).Height(36).AlignItems(ui.Center).Radius(radL).Grow(1).MinWidth(0)
			if s.isRemote() {
				bar.Background(t.Accent.Alpha(0.14))
			}
			bar.Children(func() {
				s.deviceSwitcher(c, pal)
				ui.Box(c).Width(1).Height(18).Background(pal.hairline).Shrink(0)
				n := len(s.workspaces)
				folders := ui.Row(c).Height(36).Padding(0, 8).Gap(4).Shrink(0).Radius(radM).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(tx("项目管理")).
					Tooltip(txn("这台设备上有 %d 个项目文件夹，点开查看或添加", n))
				if folders.Hovered() {
					folders.Background(pal.hover)
				}
				folders.Children(func() {
					ui.Icon(c, icFolder).Size(15, 15).TextColor(t.TextMuted)
					if s.addedFolder != "" {
						ui.Text(c, tx("已添加")).FontSize(12).TextColor(pal.done).Tooltip(s.addedFolder)
					} else {
						ui.Text(c, fmt.Sprint(n)).FontSize(12).FontWeight(600).FontFeatures("tnum")
					}
				})
				if folders.Clicked() {
					s.remote.switcherOpen = false
					s.foldersOpen = true
				}
			})
			s.settingsButton(c, pal)
		})
	})
}

// onBoard reports whether one of 看板's views is in front.
func (s *Shell) onBoard() bool {
	return s.page == PageTasks || s.page == PageWaiting || s.page == PageActivity
}

// boardButton is 看板 at the end of the tasks' line, with the count of what
// waits on the user beside it, which opens 待处理 itself.
func (s *Shell) boardButton(c *ui.Context, pal *palette, sum waitSum) {
	if s.navHidden(navBoard) {
		return
	}
	b := iconButton(c.Key("board"), pal, icBoard, tx("看板"), s.onBoard()).Size(headBtn, headBtn).Tooltip(s.shortcutTip(tx("看板"), "tasks"))
	// 看板 holds what waits on the user too: its count is 待处理's, in
	// its one colour (waitSum), whatever it holds.
	waiting := false
	if sum.n > 0 {
		n := ui.Row(c).Key("waiting-count").MinWidth(hitMin).Height(hitMin).Shrink(0).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Focusable().Label(txn("查看 %d 件待处理事项", sum.n)).Tooltip(s.shortcutTip(tx("待处理"), "waiting"))
		n.Children(func() { countTag(c, sum.tone(c, pal), sum.n) })
		waiting = n.Clicked()
	}
	// 看板 opens where the work for the user is: on 待处理 while
	// anything waits (the badge's count), else on its tasks. Being on
	// 看板 already, the button keeps the view the user chose.
	board := b.Clicked()
	switch {
	case waiting || board && sum.n > 0 && !s.onBoard():
		s.showWaiting()
	case board && s.page != PageWaiting && s.page != PageActivity:
		s.page = PageTasks
	}
}

// sideFadeH is the sidebar list's fade over the device bar: taller than a
// row, so a row the bar cuts through fades out whole instead of showing
// its upper half.
const sideFadeH float32 = 48

// sideRowSeen notes a row of the sidebar's list where the frame before laid
// it out, for sideListFoot.
func (s *Shell) sideRowSeen(r ui.Element) {
	b := r.LayoutBounds()
	if b.H == 0 {
		s.sideRowNew = true // new this frame: laid out for the first time
		return
	}
	s.sideRows = append(s.sideRows, b)
}

// sideListFoot is the foot of the sidebar's list over the device bar, the
// list's box view and its content list as the frame before laid them out.
// A list that fits ends on its last row, whole, with nothing over it. A
// longer one, at rest, ends on the last row it shows whole, what is under
// that row covered down to the bar: no row shows cut in half, nor as a pale
// half-line. While it scrolls the foot fades, and the frame after it
// settles ends it on a row again.
func (s *Shell) sideListFoot(c *ui.Context, pal *palette, view, list ui.Rect) {
	foot := view.Y + view.H
	// At rest the list is laid out as it was the frame before, every row in
	// it: the rows' boxes are then where they are drawn now.
	shape := [3]float32{list.Y, list.H, float32(len(s.sideRows))}
	rest := shape == s.sideListShape && !s.sideRowNew
	s.sideListShape = shape
	if list.Y+list.H-sideFadeH <= foot {
		return
	}
	if !rest {
		c.Invalidate()
		footFadeOver(c, pal.sidebar, view, list, sideFadeH, sideFadeH)
		return
	}
	end := float32(-1)
	for _, r := range s.sideRows {
		if r.Y >= view.Y && r.Y+r.H <= foot {
			end = max(end, r.Y+r.H)
		}
	}
	if end < 0 {
		footFadeOver(c, pal.sidebar, view, list, sideFadeH, sideFadeH)
		return
	}
	if h := foot - end; h >= 1 {
		ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(h).IgnoreInput(true).Background(pal.sidebar)
	}
}

// sideTasksShown is how many tasks a project lists before 显示更多.
const sideTasksShown = 5

type sidebarScope int

const (
	scopeAll sidebarScope = iota
	scopePersonal
	scopeOrg
)

func (scope sidebarScope) includes(w workspace.Workspace) bool {
	switch scope {
	case scopePersonal:
		return w.OwnerName() == workspace.Personal
	case scopeOrg:
		return w.OwnerName() != workspace.Personal
	default:
		return true
	}
}

// Changing the list never replaces an open conversation or draft.
func (s *Shell) sidebarTarget() *workspace.Workspace {
	if w := s.find(s.curWS); w != nil && s.scope.includes(*w) {
		return w
	}
	if w := s.find(s.scratchID); w != nil && s.scope.includes(*w) {
		return w
	}
	for i, w := range s.workspaces {
		if s.scope.includes(w) {
			return &s.workspaces[i]
		}
	}
	return nil
}

// sidebarNewTask is the way to a new task, at the end of the tasks' line.
func (s *Shell) sidebarNewTask(c *ui.Context, pal *palette) {
	t := c.Theme()
	w := s.sidebarTarget()
	tip := tx("请先添加可用文件夹")
	if w != nil {
		tip = s.shortcutTip(fmt.Sprintf(tx("在「%s」里新建任务"), s.wsName(*w)), "new")
	} else if s.scope == scopeOrg {
		tip = tx("暂无可用的组织工作区")
	}
	b := ui.Row(c).Key("sidebar-new").Size(hitMin, hitMin).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Radius(radM).
		Label(tx("侧栏新任务")).Tooltip(tip).Transition(fade)
	color := t.TextMuted
	if w == nil {
		color = pal.subtle
	} else {
		b.Cursor(ui.CursorPointer).Focusable()
		if b.Hovered() {
			b.Background(pal.hover)
			color = t.Text
		}
	}
	b.Children(func() { ui.Icon(c, icCompose).Size(14, 14).TextColor(color) })
	if w != nil && b.Clicked() {
		s.newTaskHere()
	}
}

// tasksOpen reports whether the sidebar lists the tasks: the user opened
// them, or one is being renamed in its row.
func (s *Shell) tasksOpen() bool {
	return s.deviceSettings().Interface.TasksOpen || s.renamingID != "" && !s.renameOnBoard
}

// taskSection is the tasks under the bots. Folded, as it is until the user
// opens it, it is one line that says how many are at work; open, it shares
// the sidebar with the bots.
func (s *Shell) taskSection(c *ui.Context, pal *palette, sum waitSum) {
	open := s.tasksOpen()
	s.sideRows, s.sideRowNew = s.sideRows[:0], false
	s.taskPicks.begin(pickSide)
	sec := ui.Column(c).Key("sidebar-tasks").BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline)
	if open {
		sec.Grow(1).Basis(0).MinHeight(0)
	} else {
		sec.Shrink(0)
	}
	sec.Children(func() {
		// Keep the view menu reachable even at the end of a long list.
		ui.Column(c).Padding(4, 8, 4).Shrink(0).Children(func() { s.sidebarListHeader(c, pal, open, sum) })
		if !open {
			return
		}
		s.taskPickBar(c, pal, pickSide)
		// The list's foot leaves sideFadeH under its last row (显示更多), so
		// that row scrolls clear of the device bar; sideListFoot ends what
		// shows of the list on a whole row.
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			sc := ui.Scroll(c).Key(struct {
				scope sidebarScope
				gtd   bool
			}{s.scope, s.settings.SidebarGTD}).Grow(1)
			var list ui.Element
			sc.Children(func() {
				list = ui.Column(c).Padding(0, 8, sideFadeH).Gap(1)
				list.Children(func() { s.projectSection(c, pal) })
			})
			if !pal.vibrant {
				s.sideListFoot(c, pal, sc.LayoutBounds(), list.LayoutBounds())
			}
		})
	})
}

// tasksRunning counts the tasks at work in the sidebar's scope.
func (s *Shell) tasksRunning() int {
	n := 0
	for _, w := range s.workspaces {
		v := s.views[w.ID]
		if v == nil || !s.scope.includes(w) {
			continue
		}
		for _, tk := range v.tasks {
			if s.sidebarSession(v, tk).status.mark == markRun {
				n++
			}
		}
	}
	return n
}

// scopesShown reports whether there is an organization to tell apart from
// the user's own: one joined, or a workspace of one on the device shown.
func (s *Shell) scopesShown() bool {
	return !s.isRemote() && s.cloisterMember.joined() ||
		slices.ContainsFunc(s.workspaces, scopeOrg.includes)
}

// setScope narrows the sidebar to the user's own workspaces or the
// organization's, and 新任务 with it. A new task nothing is typed for moves
// to a workspace of the scope; an open conversation or a draft stays.
func (s *Shell) setScope(scope sidebarScope) {
	s.scope = scope
	w := s.find(s.curWS)
	if w == nil || scope.includes(*w) || s.page != pageWS+w.ID {
		return
	}
	if v := s.view(w.ID); v != nil && v.current == "" && v.pendingCurrent == "" && strings.TrimSpace(v.draft) == "" {
		s.newTaskHere()
	}
}

// sidebarListHeader heads the task list and folds it: its name, how many are
// at work while it is folded, the order it is in while it is open, and
// 新任务. With an organization, the switch between 全部, 个人 and 组织 is
// under it, in the open: it is how one gets from one's own work to the
// organization's.
func (s *Shell) sidebarListHeader(c *ui.Context, pal *palette, open bool, sum waitSum) {
	order := tx("按时间")
	if s.settings.SidebarGTD {
		order = tx("按状态")
	}
	ui.Row(c).Height(28).Gap(4).AlignItems(ui.Center).Children(func() {
		s.tasksHeading(c, pal, open)
		if !open {
			s.boardButton(c, pal, sum)
			s.sidebarNewTask(c, pal)
			return
		}
		b := ui.Row(c).Key("sidebar-view").Height(22).Padding(0, 8).Gap(4).Radius(radS).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Focusable().Label(tx("任务视图")).Tooltip(tx("任务按什么排列")).Transition(fade)
		if b.Hovered() {
			b.Background(pal.hover)
		}
		b.Children(func() {
			ui.Text(c, order).FontSize(11.5).TextColor(c.Theme().TextMuted).SingleLine()
			ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
		})
		b.PopoverMenuButton(func(m *ui.Menu) {
			for _, opt := range []struct {
				name string
				gtd  bool
			}{{tx("按时间"), false}, {tx("按状态"), true}} {
				if m.Item(opt.name).Radio(s.settings.SidebarGTD == opt.gtd).Chosen() && s.settings.SidebarGTD != opt.gtd {
					s.settings.SidebarGTD = opt.gtd
					s.saveSettings(s.settings)
				}
			}
		})
		s.boardButton(c, pal, sum)
		s.sidebarNewTask(c, pal)
	})
	if !s.scopesShown() {
		s.scope = scopeAll // nothing to narrow to, and no switch to widen it with
		return
	}
	if !open {
		return
	}
	ui.Column(c).Padding(0, 0, 4).Children(func() {
		segmentTrack(c, pal, "sidebar-scope", func() {
			for i, name := range []struct{ text, label string }{{tx("全部"), tx("全部任务")}, {tx("个人"), tx("个人任务")}, {tx("组织"), tx("组织任务")}} {
				sel := s.scope == sidebarScope(i)
				e := segmentCell(c, pal, i, name.label, sel).Grow(1).Basis(0).Justify(ui.Center)
				e.Children(func() { segmentText(c, name.text, sel) })
				if e.Clicked() {
					s.setScope(sidebarScope(i))
				}
			}
		})
	})
}

// tasksHeading is the tasks' name, which folds them, remembered on this computer.
func (s *Shell) tasksHeading(c *ui.Context, pal *palette, open bool) {
	label := tx("展开任务列表")
	if open {
		label = tx("收起任务列表")
	}
	ui.Row(c).Grow(1).MinWidth(0).Children(func() {
		b := ui.Row(c).Key("tasks:fold").Height(28).Padding(0, 8).Gap(4).Radius(radM).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Focusable().Label(label).Expanded(open).Transition(fade)
		if b.Hovered() {
			b.Background(pal.hover)
		}
		b.Children(func() {
			ui.Text(c, tx("任务")).FontSize(12.5).FontWeight(600).TextColor(c.Theme().TextMuted).SingleLine()
			arrow := ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
			target := float32(-90)
			if open {
				target = 0
			}
			arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
			if n := s.tasksRunning(); !open && n > 0 {
				ui.Text(c, fmt.Sprintf("%s · %d", tx(wordRunning), n)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).SingleLine()
			}
		})
		if b.Clicked() {
			s.setInterface(func(o *app.InterfaceOptions) { o.TasksOpen = !open })
		}
	})
}

// Time mode preserves each project's fold state. 按状态 groups the tasks of
// every workspace visible on the selected device in 看板's groups.
func (s *Shell) projectSection(c *ui.Context, pal *palette) {
	t := c.Theme()
	if s.scope == scopeOrg && s.sidebarTarget() == nil {
		ui.Text(c, tx("还没有组织工作区或组织备份文件夹")).FontSize(12).TextColor(t.TextMuted).Padding(8)
		if s.PickFolder != nil && (!s.isRemote() || s.showsHost()) && smallButton(c, btnSecondary, tx(addOrgFolder)).Tooltip(orgBackupOnly()).Clicked() {
			s.pickTeamFolder()
		}
		return
	}
	if s.settings.SidebarGTD {
		list := s.statusSessions()
		if len(list) == 0 {
			ui.Text(c, tx("还没有任务")).FontSize(12).TextColor(pal.subtle).Padding(4, 8)
		}
		counts := s.statusCounts(list)
		for len(list) > 0 {
			group := list[0].group()
			n := 1
			for n < len(list) && list[n].group() == group {
				n++
			}
			s.statusSection(c, pal, group, counts.group[group], list[:n])
			list = list[n:]
		}
		return
	}
	// The user's own projects first, then the organization's in a group of
	// their own: opening a project of the organization does not take the
	// local ones off the sidebar.
	var org []workspace.Workspace
	for _, w := range s.projects() {
		if !s.scope.includes(w) {
			continue
		}
		if w.OwnerName() != workspace.Personal {
			org = append(org, w)
			continue
		}
		s.wsGroup(c, pal, w.ID, w.Name, s.wsIcon(w))
	}
	if s.scratchID != "" && s.scope != scopeOrg {
		s.wsGroup(c, pal, s.scratchID, tx(scratchName), s.wsIcon(workspace.Workspace{ID: s.scratchID}))
	}
	if len(org) > 0 && s.scope == scopeAll {
		ui.Row(c).Height(pal.rowH).Padding(8, 4, 0, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx(wsKinds[wsOrg].noun)).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Grow(1)
		})
	}
	for _, w := range org {
		s.wsGroup(c, pal, w.ID, w.Name, s.wsIcon(w))
	}
}

// Session IDs are scoped to their workspace. Keep the owner with the row
// for opening, renaming, context menus and keyboard navigation.
type sidebarSession struct {
	series *dispatchGroup
	v      *wsView
	tk     *taskView
	status taskStatus
}

func (s *Shell) sidebarSession(v *wsView, tk *taskView) sidebarSession {
	row := sidebarSession{v: v, tk: tk}
	if tk.term != nil {
		row.status.mark, row.status.word = s.termStatus(v, tk)
	} else if st, ok := s.statusOf(v, tk); ok {
		row.status = st
	} else {
		row.status.mark = markRest
	}
	return row
}

// group is the board's group of a sidebar row (taskGroups): the sidebar
// 按状态 lists a task where 看板 does, by the same reading (sessionMark).
func (row sidebarSession) group() int {
	return groupOf(row.status.mark, row.status.word)
}

// Group before sorting by status or truncating the project's visible list.
func (s *Shell) projectSessions(v *wsView) []sidebarSession {
	tasks := ordered(v)
	rows := make([]sidebarSession, 0, len(tasks))
	groups := dispatchGroups{}
	for _, tk := range tasks {
		if tk.meta.Placement.Sleeping && !tk.session.Running() && v.current != tk.meta.ID {
			continue
		}
		row := s.sidebarSession(v, tk)
		rows = append(rows, row)
		groups.add(v.ws.ID, tk, row.status.mark, row.status.word)
	}
	if len(groups) == 0 {
		return rows
	}
	series := groups.resolve()
	out := rows[:0]
	for _, row := range rows {
		row.series = series[row.tk]
		if row.series.visible(row.tk) {
			out = append(out, row)
		}
	}
	return out
}

func (row sidebarSession) current() bool {
	return row.series.contains(row.tk, row.v.tasks[row.v.current])
}

// statusSessions are the tasks of every workspace in the sidebar's scope in
// 看板's groups and order, the pinned first in each group, then the newest.
func (s *Shell) statusSessions() []sidebarSession {
	var rows []sidebarSession
	for _, w := range s.workspaces {
		if !s.scope.includes(w) {
			continue
		}
		v := s.view(w.ID)
		rows = append(rows, s.projectSessions(v)...)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if x, y := a.group(), b.group(); x != y {
			return x < y
		}
		if a.tk.meta.Pinned != b.tk.meta.Pinned {
			return a.tk.meta.Pinned
		}
		if !a.tk.meta.CreatedAt.Equal(b.tk.meta.CreatedAt) {
			return a.tk.meta.CreatedAt.After(b.tk.meta.CreatedAt)
		}
		if a.tk.meta.ID != b.tk.meta.ID {
			return a.tk.meta.ID < b.tk.meta.ID
		}
		return a.v.ws.ID < b.v.ws.ID
	})
	return rows
}

// statusCounts counts the sidebar's groups as 看板 counts its own
// (countRows): 等你 in the things pending, the rest in tasks.
func (s *Shell) statusCounts(list []sidebarSession) rowCounts {
	rows := make([]taskRow, len(list))
	for i, row := range list {
		rows[i] = taskRow{tk: row.tk, series: row.series, group: row.group(), term: row.tk.term != nil}
	}
	markBoardPending(rows, s.inboxEntries())
	return countRows(rows)
}

// statusCollapsed reports whether a group of 按状态 is folded: 已完成 is
// until the user opens it, the rest are open until the user folds them.
func (s *Shell) statusCollapsed(group int) bool {
	return (group == groupDone) != s.statusToggled[group]
}

// statusSection is a group of 按状态: its head (the state's word and its
// count, as 看板's head says them) and its tasks. The rows carry the marks,
// so the head is one quiet line.
func (s *Shell) statusSection(c *ui.Context, pal *palette, group, n int, rows []sidebarSession) {
	title := tx(taskGroups[group].title)
	folded := s.statusCollapsed(group)
	head := ui.Row(c).Key("status:"+title).Height(26).Margin(4, 0, 0, 0).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).Cursor(ui.CursorPointer).Focusable().Label(tx("状态分组：") + title).Tooltip(tx("这里只数任务，看板还包含派单和待处理事项"))
	if head.Hovered() {
		head.Background(pal.hover)
	}
	head.Children(func() {
		arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle)
		if folded {
			arrow.Rotate(-90)
		}
		ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(c.Theme().TextMuted)
		ui.Text(c, strconv.Itoa(n)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle)
	})
	if head.Clicked() {
		s.statusToggled[group] = !s.statusToggled[group]
		folded = !folded
	}
	if !folded {
		for _, row := range rows {
			s.taskRow(c, pal, row)
		}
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
	// A project with no task is its head alone, the plus beside its name
	// the way to start one: no fold arrow over nothing, no line saying so.
	head := ui.Row(c).Key("ws:"+id).Height(pal.rowH).Margin(8, 0, 0, 0).Padding(0, 4, 0, 8).Gap(8).AlignItems(ui.Center).Radius(8).
		Cursor(ui.CursorPointer).Focusable().Label(name).Transition(fade)
	s.sideRowSeen(head)
	if head.Hovered() {
		head.Background(pal.hover)
	}
	head.Children(func() {
		ui.Icon(c, ic).Size(14, 14).TextColor(s.wsTint(c, id, t.TextMuted)).Shrink(0)
		ui.Text(c, name).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if len(v.tasks) > 0 {
			arrow := ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle)
			target := float32(0)
			if folded {
				target = -90
			}
			arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
		}
		ui.Spacer(c)
		if smallIconButton(c, pal, icPlus, fmt.Sprintf(tx("在「%s」里新建任务"), name)).Clicked() {
			s.newTask(id)
		}
	})
	if head.Clicked() {
		if s.wsFolded == nil {
			s.wsFolded = map[string]bool{}
		}
		s.wsFolded[id] = !folded
	}
	head.ContextMenu(func(m *ui.Menu) {
		s.projectMuteMenu(m, id, name)
		if v.ws.OwnerName() == workspace.Personal && m.Item(tx("项目设置")).Chosen() {
			s.openProjectSettings(id)
		}
	})
	if folded || len(v.tasks) == 0 {
		return
	}
	tasks := s.projectSessions(v)
	all := s.wsShowAll[id]
	for i, row := range tasks {
		if !all && i >= sideTasksShown && !row.current() {
			continue
		}
		s.taskRow(c, pal, row)
	}
	if len(tasks) > sideTasksShown {
		label := tx("显示更多")
		if all {
			label = tx("收起")
		}
		r := ui.Row(c).Key("ws-more:"+id).Height(26).Padding(0, 8, 0, sideTaskIndent).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(label)
		s.sideRowSeen(r)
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
func (s *Shell) taskRow(c *ui.Context, pal *palette, row sidebarSession) {
	v, tk := row.v, row.tk
	indent := float32(sideTaskIndent)
	if s.settings.SidebarGTD {
		indent = 24
	}
	id := tk.meta.ID
	sel := s.page == pageWS+v.ws.ID && row.current()
	// A selected historical transcript has its own context actions. In
	// particular, do not rename or delete the newest attempt in its place.
	target := tk
	if sel {
		target = v.tasks[v.current]
	}
	if !s.renameOnBoard && s.renamingWS == v.ws.ID && s.renamingID == target.meta.ID {
		ui.Row(c).Key("task-rename:"+v.ws.ID+target.meta.ID).Padding(2, 4, 2, indent-4).Children(func() { s.taskRenameField(c, v, target) })
		return
	}
	title := taskTitle(tk)
	detail := s.deviceSettings().Interface.TaskDetail
	rowH := pal.rowH
	if detail {
		rowH += 16
	}
	agents := s.sideAgentRows(c, v, tk, row.status)
	r := ui.Row(c).Key("task:"+v.ws.ID+id).Height(rowH).Padding(0, 8, 0, indent).Gap(8).AlignItems(ui.Center).Radius(8).
		Cursor(ui.CursorPointer).Focusable().Label(title).Transition(fade)
	s.sideRowSeen(r)
	s.taskPicks.seen(pickSide, spaceRef(v, tk))
	if s.settings.SidebarGTD {
		r.Tooltip(s.wsName(v.ws) + " · " + title)
	}
	if !detail {
		s.sideProgressTip(r, v, tk, title)
	}
	switch {
	case sel, s.taskPicks.has(spaceRef(v, tk)):
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		name := func() ui.Element {
			txt := ui.Text(c, title).FontSize(13).SingleLine().Ellipsis("…").MinWidth(0)
			if tk.meta.Unread {
				txt.FontWeight(600)
			}
			return txt
		}
		if detail {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				name()
				ui.Text(c, s.sideDetail(v, tk, row.status)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
			})
		} else {
			name().Grow(1)
		}
		if o, ok := s.ownerOf(v, tk); ok && o.ofBot() {
			s.ownerMark(c, pal, o, tk)
		}
		s.spaceTaskBadge(c, pal, tk)
		s.sideAgentToggle(c, pal, tk, agents)
		s.executionMenu(c, pal, v, tk, row.series)
		// Signs at the row's end in one column: the pin, then the mark of
		// how it is going when that needs a look (running, 等你, 出错,
		// 已停止), with its word on hover, else that it has news.
		if tk.meta.Pinned {
			ui.Icon(c, icPin).Size(12, 12).TextColor(pal.subtle).Shrink(0)
		}
		switch m := row.status.mark; {
		case hibernateTip(tk) != "" && m == markRest:
			stateMarkTip(c, pal, m, hibernateTip(tk))
		case m == markRun || m == markWait || (tk.term == nil && (m == markFail || m == markStop)):
			stateMarkTip(c, pal, m, tx(row.status.word))
		case tk.term == nil && tk.meta.Unread && m == markDone:
			// A turn that finished while the user was elsewhere: done, in
			// the mark every surface gives it, until the task is opened.
			stateMarkTip(c, pal, m, tx(row.status.word))
		case tk.term == nil && tk.meta.Unread:
			ui.Box(c).Size(8, 8).Radius(radS).Background(pal.running).Shrink(0).Label(tx("有新消息")).Tooltip(tx("有新消息"))
		}
	})
	r.PopoverMenu(func(m *ui.Menu) { s.taskContextMenu(m, v, target, false) })
	if r.Clicked() && !s.pickClick(pickSide, v, tk, r.ClickModifiers()) {
		s.openTask(v, id)
	}
	s.sideAgentList(c, pal, v, tk, agents, indent)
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
func (s *Shell) indexRow(c *ui.Context, pal *palette, rail bool) {
	// Her line says what of 待处理 is hers (indexWaiting: what no bot owns),
	// else what of hers is at work (indexWork), the same on every page. A
	// bot's requests are on the bot's row, so her number can be smaller than
	// 看板's badge, which counts all of 待处理.
	sum, work := s.indexWaiting(), s.indexWork()
	rt := s.indexRuntime()
	page := s.indexPage()
	at := ""
	if last, ok := s.indexLastReply(); ok {
		at = rosterTime(last)
	}
	line, tip := indexState(rt, sum, work), ""
	if rail {
		tip = s.agentName() + "\n" + line
	}
	r := rosterRow(c, pal, rosterEntry{key: "index-card", name: s.agentName(), line: line, at: at, tip: tip, rail: rail,
		face: func() { s.indexPicture(c, rosterFace) }, on: page != "" && s.page == page, busy: work.running > 0})
	if r.Clicked() {
		if s.assistantPlugin() != "" {
			s.openIndex()
		} else {
			s.page, s.prefs.tab = PageSettings, tabAgents
		}
	}
}

// indexRT is how Index's own runtime is, by the runtimes the app lists.
type indexRT uint8

const (
	indexReady   indexRT = iota
	indexComing          // listed, not ready yet
	indexMissing         // not listed: not installed, or failed to start
)

// indexRuntime is Index's runtime as the app has it now.
func (s *Shell) indexRuntime() indexRT {
	for _, r := range s.runtimeList() {
		if r.Kind == alrt.KindIndex {
			if r.Ready {
				return indexReady
			}
			return indexComing
		}
	}
	return indexMissing
}

// indexState is what Index is doing, in a few words under her name, in
// status.go's words: one shape for every state, the word and then how many.
// Her runtime comes first: one not there cannot be waiting or at work.
// Then what needs the user of hers, her share of 待处理 (indexWaiting): what
// a bot's card or dispatch owns is on that bot's row instead, so her number
// is 看板's badge and the board's 待处理 tab (all of 待处理) less the bots'
// (待处理 · 3); when all of it is runs that failed, hers says why and nothing
// of hers runs, the reason follows (待处理 · 1 · API 密钥无效): a key another
// task is running on is no longer the reason. Then what of hers is at work
// (进行中 · 2).
func indexState(rt indexRT, sum waitSum, w indexLoad) string {
	switch {
	case rt == indexMissing:
		return tx("没装好 · 在设置里重新安装")
	case rt == indexComing:
		return tx("正在准备 · 好了就能说话")
	case sum.n > 0:
		line := fmt.Sprintf("%s · %d", tx(wordPending), sum.n)
		if why := w.failNamed(sum); why != "" {
			line += " · " + why
		}
		return line
	case w.running > 0:
		return fmt.Sprintf("%s · %d", tx(wordRunning), w.running)
	}
	return tx("在线 · 说一句就开始")
}

// failNamed is the failure of hers her line names, "" for none: all that
// waits is runs that failed, hers says why, and nothing of hers runs.
func (w indexLoad) failNamed(sum waitSum) string {
	if !sum.failed || w.running > 0 {
		return ""
	}
	return failReason(w.fail)
}

// failReason names a failure plainly, as the error card does (failureOf), in
// a few words: a key that is no good, what is missing, a known failure by
// its reason; "" for one the service said in its own words, or none.
func failReason(f *failure) string {
	switch {
	case f == nil || f.Raw == "" && f.Action != actKey && f.Action != actInstall:
		return ""
	case f.Action == actKey:
		return tx("API 密钥无效")
	case f.Action == actInstall:
		return f.Reason
	}
	reason, _, _ := strings.Cut(f.Reason, "，")
	return reason
}

// taskFailure is why a task failed: the send that did not go, else the turn
// it stopped on; nil when neither says.
func taskFailure(tk *taskView) *failure {
	if tk.err != "" {
		f := failureOf(tk.err)
		return &f
	}
	return lastFailure(tk.session)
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
	if p := s.assistantPlugin(); p != "" {
		s.openInboxLocked(p)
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

// morePage is one page of 更多页面's menu.
type morePage struct {
	key, title string
	page       string      // the page a click shows, "" when open does the work
	open       func()      // what a click does
	here       func() bool // whether the page shown is this one, when it is not its id
}

// workPages are 更多页面's pages of the work under way but 看板; 连廊 is
// there once an organization is joined.
func (s *Shell) workPages() []morePage {
	out := []morePage{
		{key: navAutomations, title: tx("自动化"), page: PageAutomations, open: s.openAutomationsPage},
		{key: PageIssues, title: "Issue", page: PageIssues, open: s.openIssuesPage},
	}
	if s.cloisterMember.joined() {
		out = append(out, morePage{key: PageCloister, title: tx("连廊"), page: PageCloister, open: s.openCloisterPage})
	}
	return out
}

// recordPages are 更多页面's pages of what was said and made, 历史 and 成果.
func (s *Shell) recordPages() []morePage {
	var out []morePage
	if m, ok := s.historyPage(); ok {
		out = append(out, m)
	}
	return append(out, morePage{key: PageArtifacts, title: tx("成果"), page: PageArtifacts, open: s.openArtifacts})
}

// morePages are 更多页面's pages of what extends Alcove: 插件, 技能, MCP.
func (s *Shell) morePages() []morePage {
	return []morePage{
		{key: navPlugins, title: s.extensionText("plugins", tx("插件")), open: s.openPlugins, here: s.underPlugins},
		{key: pageSkills, title: tx("技能"), page: pageSkills, open: s.openSkills},
		{key: pageMCP, title: "MCP", page: pageMCP, open: s.openMCP},
	}
}

// pluginPages are the plugins' own pages but the market's, which is 插件.
func (s *Shell) pluginPages() []morePage {
	market := s.marketNav()
	var out []morePage
	for _, n := range s.pluginNav() {
		if market != nil && n.page == market.page {
			continue
		}
		out = append(out, morePage{key: n.page, title: n.title, page: n.page, open: func() { s.page = n.page }})
	}
	return out
}

// marketNav is the market plugin's own page in the sidebar, nil when it
// puts none there: 插件 opens it, else the settings' 插件 tab.
func (s *Shell) marketNav() *navItem {
	for _, n := range s.pluginNav() {
		if n.page == pagePlugin+marketPlugin || strings.HasPrefix(n.page, pageView+marketPlugin+"#") {
			n := n
			return &n
		}
	}
	return nil
}

// botHeading names the bots, 管理 and 新 Bot at its end.
func (s *Shell) botHeading(c *ui.Context, pal *palette) {
	_, canMake := s.maker()
	canImport := s.App != nil && s.PickBotFile != nil
	canImportExternal := s.App != nil && !s.isRemote()
	canGroup := s.App != nil && s.App.Bots != nil && !s.isRemote()
	pendingImports := len(s.bots.imports)
	ui.Row(c).Height(32).Padding(0, 0, 0, 8).Gap(4).AlignItems(ui.Center).Children(func() {
		heading(c, "Bot", 16).SingleLine().Grow(1)
		s.botManagerButton(c, pal)
		if pendingImports > 0 {
			label := fmt.Sprintf(tx("待确认 %d"), pendingImports)
			b := ui.Row(c).Key("bots:pending-import").Padding(1, 4).Radius(radS).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(tx("查看待确认的导入或组织下发 Bot")).Transition(fade)
			if s.page == pageBotImport || b.Hovered() {
				b.Background(pal.hover)
			}
			b.Children(func() {
				ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(c.Theme().Accent)
			})
			if b.Clicked() {
				s.page = pageBotImport
				s.loadContacts()
			}
		}
		// One plus for every way to get a bot: a menu where there are multiple,
		// else the one there is.
		pickFile := func() {
			if !s.bots.importing {
				s.importBotFile()
			}
		}
		ways := 0
		if canMake {
			ways++
		}
		if canImportExternal {
			ways++
		}
		if canImport {
			ways++
		}
		if canGroup {
			ways++
		}
		switch {
		case ways > 1:
			smallIconButton(c, pal, icPlus, tx("添加 Bot")).PopoverMenuButton(func(m *ui.Menu) {
				if canMake && m.Item(tx("新 Bot")).Chosen() {
					s.newBot()
				}
				if canGroup && m.Item(tx("新建群聊")).Chosen() {
					s.openNewRoom()
				}
				if canImportExternal && m.Item(tx("从外部 Agent 配置导入…")).Chosen() {
					s.openBotImport()
				}
				if canImport && m.Item(tx("从 .alcovebot 文件导入 Bot")).Chosen() {
					pickFile()
				}
			})
		case canMake:
			if smallIconButton(c, pal, icPlus, tx("新 Bot")).Clicked() {
				s.newBot()
			}
		case canImportExternal:
			if smallIconButton(c, pal, icPlus, tx("从外部 Agent 配置导入…")).Clicked() {
				s.openBotImport()
			}
		case canImport:
			if smallIconButton(c, pal, icPlus, tx("导入 Bot")).Tooltip(tx("从 .alcovebot 文件导入 Bot")).Clicked() {
				pickFile()
			}
		}
	})
}

// indexInRoster reports whether the sidebar lists Index: only while her
// assistant plugin is here, or her runtime is listed but still getting
// ready, never a row that opens a page nothing can be sent to.
func (s *Shell) indexInRoster() bool {
	return s.assistantPlugin() != "" || s.indexRuntime() == indexComing
}

// botRoster is the bots, one row each: Index on top, then the others, those
// at work or waiting on the user first, then by when they last spoke. On the
// rail each is its picture alone. With no bot to list it says so and offers
// 新 Bot rather than standing empty.
func (s *Shell) botRoster(c *ui.Context, pal *palette, rail bool) {
	entries := s.rosterEntries()
	showIndex := s.indexInRoster()
	ui.Scroll(c).Key("bots").Grow(1).Basis(0).MinHeight(0).Children(func() {
		col := ui.Column(c).Padding(0, 8, 8).Gap(2)
		if rail {
			col.Padding(0, 0, 8).AlignItems(ui.Center)
		}
		col.Children(func() {
			if showIndex {
				s.indexRow(c, pal, rail)
			}
			for _, it := range entries {
				if it.room != nil {
					s.roomRow(c, pal, *it.room, rail)
				} else {
					s.botRow(c, pal, *it.contact, rail)
				}
			}
			if !showIndex && len(entries) == 0 {
				s.emptyBotRoster(c, pal, rail)
			}
		})
	})
}

// emptyBotRoster is what the sidebar's bots say when there is none: one
// short line and the way to make one.
func (s *Shell) emptyBotRoster(c *ui.Context, pal *palette, rail bool) {
	if rail {
		if iconButton(c.Key("bots-empty-new"), pal, icPlus, tx("新 Bot"), false).Size(headBtn, headBtn).Tooltip(tx("还没有 Bot")).Clicked() {
			s.newBot()
		}
		return
	}
	ui.Column(c).Key("bots-empty").Padding(16, 8).Gap(8).Children(func() {
		ui.Text(c, tx("还没有 Bot")).FontSize(12.5).TextColor(pal.subtle)
		if smallButton(c, btnSecondary, tx("新 Bot")).Clicked() {
			s.newBot()
		}
	})
}

// The bots' rows: the picture's size and the row's height.
const (
	rosterFace float32 = 36
	rosterRowH float32 = 52
)

// rosterEntry is what a row of the bots says.
type rosterEntry struct {
	key, name, line, at, tip string
	face                     func()
	tags                     func() // at the end of the second line
	on, busy, off            bool   // the page in front, at work, away
	strong                   bool   // it has news
	rail                     bool   // the picture alone, its tags on its corner
}

// rosterRow is one bot in the sidebar: its picture with a dot while it is at
// work, its name and when it last spoke, and under them its latest news in
// one line with what waits on the user at the end.
func rosterRow(c *ui.Context, pal *palette, e rosterEntry) ui.Element {
	t := c.Theme()
	r := ui.Row(c).Key(e.key).Height(rosterRowH).Shrink(0).Padding(0, 8).Gap(12).AlignItems(ui.Center).Radius(radL).
		Cursor(ui.CursorPointer).Focusable().Label(e.name).Transition(fade)
	if e.tip != "" {
		r.Tooltip(e.tip)
	}
	ground := pal.sidebar
	switch {
	case e.on:
		r.Background(pal.selected)
		ground = pal.selected.Over(pal.sidebar)
	case r.Hovered():
		r.Background(pal.hover)
		ground = pal.hover.Over(pal.sidebar)
	}
	if e.off {
		r.Opacity(0.5)
	}
	if e.rail {
		r.Width(rosterRowH).Justify(ui.Center)
	}
	r.Children(func() {
		ui.Box(c).Size(rosterFace, rosterFace).Shrink(0).Children(func() {
			e.face()
			if e.busy {
				// design-value: 圆点: 半径是边长的一半
				ui.Box(c).Size(10, 10).Radius(5).Background(pal.running).Border(2, ground).Absolute().Left(0).Top(0).Label(tx(wordRunning))
			}
			if e.rail && e.tags != nil {
				ui.Row(c).Absolute().Right(-4).Top(-4).Children(e.tags)
			}
		})
		if e.rail {
			return
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, e.name).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if e.at != "" {
					ui.Text(c, e.at).FontSize(11).FontFeatures("tnum").TextColor(pal.subtle).SingleLine().Shrink(0)
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ink := pal.subtle
				if e.strong {
					ink = t.Text
				}
				ui.Text(c, e.line).FontSize(12).TextColor(ink).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if e.tags != nil {
					e.tags()
				}
			})
		})
	})
	return r
}

// rosterTime is when a bot last spoke: the clock today, else how long ago.
func rosterTime(at time.Time) string {
	if at.After(startOfDay(time.Now())) {
		return at.Local().Format("15:04")
	}
	return when(at)
}

// indexLoad is Index's own work as statusOf reads her tasks, which her line
// and her face show beside 待处理's count: how many are at work, and why the
// latest failed run still news failed — listed in 待处理 and newer than her
// last turn that went through.
type indexLoad struct {
	running int
	// fail is why the latest failed task failed, nil when it says nothing
	// of its own.
	fail *failure
}

// indexWork counts Index's own work on the built-in executor: a bot's
// card, another executor's task or the user's own conversation on the
// built-in executor is not Index at work. A run that failed (a key the
// service refused) stops being hers to name once a later turn of hers
// completed: the model answered since, so what failed is that task's alone.
func (s *Shell) indexWork() indexLoad {
	var w indexLoad
	var through time.Time // when her latest turn that completed ended
	type failed struct {
		tk *taskView
		at time.Time
	}
	var fails []failed
	for _, v := range s.views {
		for _, tk := range v.tasks {
			if !onIndex(tk) || !s.indexOwnTask(v, tk) {
				continue
			}
			st, has := s.statusOf(v, tk)
			if !has {
				continue
			}
			switch st.mark {
			case markRun:
				w.running++
			case markDone:
				if tk.meta.UpdatedAt.After(through) {
					through = tk.meta.UpdatedAt
				}
			case markFail:
				if _, listed := s.failEntry(v, tk); listed {
					fails = append(fails, failed{tk, tk.meta.UpdatedAt})
				}
			}
		}
	}
	var latest *failed
	for i, f := range fails {
		if !through.IsZero() && !f.at.After(through) {
			continue
		}
		if latest == nil || f.at.After(latest.at) {
			latest = &fails[i]
		}
	}
	if latest != nil {
		w.fail = taskFailure(latest.tk)
	}
	return w
}

// botRow is a bot in the sidebar: a click opens its conversation.
func (s *Shell) botRow(c *ui.Context, pal *palette, ct app.Contact, rail bool) {
	page := botPage(ct.Home, ct.ID)
	waiting, running := s.botWork(ct)
	reqs := s.requestsFor(ct)
	line := botLine(ct, waiting, running)
	if len(reqs) > 0 {
		line = tx("有审批或提问") + tx(wordWaits)
	}
	at := ""
	if ct.Last != nil && !ct.Last.TS.IsZero() {
		at = rosterTime(ct.Last.TS)
	}
	sel := s.page == page || s.localAgentInFront(ct)
	r := rosterRow(c, pal, rosterEntry{key: page, rail: rail, name: ct.Name, line: line, at: at, tip: ct.Name + "\n" + line,
		face: func() { s.botFace(c, ct, rosterFace) }, on: sel, busy: ct.Status == "busy" || len(running) > 0,
		off: ct.Status == "offline" || ct.Status == "disabled", strong: ct.Unread > 0,
		tags: func() {
			if n := s.botWaitCount(waiting, reqs); n > 0 {
				countTag(c, pal.waiting, n)
				return
			}
			unreadTag(c, pal, ct.Unread)
		}})
	s.botRemovalMenu(r, ct)
	if sel && s.bots.rosterShown != page {
		// The bot opened elsewhere (a card, a search) is brought into view
		// once; the list stays where the user scrolls it after.
		r.ScrollIntoView()
	}
	if sel {
		s.bots.rosterShown = page
	}
	if r.Clicked() {
		s.openBot(ct)
	}
}

// botLine is a bot's latest news in one line: what it said last, else what
// it is doing, else what it is for, or that it is away.
func botLine(ct app.Contact, waiting, running []app.BoardItem) string {
	if ct.Last != nil {
		if text := oneLine(markdownPlain(botMessageText(*ct.Last))); text != "" {
			return clipRunes(text, 40)
		}
	}
	switch {
	case len(waiting) > 0:
		return fmt.Sprintf(tx("%d 件%s · %s"), len(waiting), tx(wordWaits), waiting[0].Title)
	case len(running) > 0:
		return fmt.Sprintf(tx("正在做「%s」"), clipRunes(running[0].Title, 24))
	}
	m, word := contactPresence(ct)
	if sign := oneLine(ct.Signature); m == markDone && sign != "" {
		return ownSignature(sign)
	}
	return word
}

// The signatures of the bots that come with Alcove (internal/core/bots/
// firstparty), which read in the window's language until the user writes
// another.
const (
	sign0 = "写代码、改 bug、开 PR：仓库在哪台设备上就去哪台做"
	sign1 = "跟我聊聊你想要什么样的 bot，我把它做出来、试跑好再交给你"
)

func ownSignature(sign string) string {
	switch sign {
	case sign0, sign1:
		return tx(sign)
	}
	return sign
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

// when is a short time for a list, by how long ago it was: 刚刚, 5 分钟前,
// 3 小时前 today, 昨天, 4 天前 within the week, then the date. A bare clock
// time on a row reads as either a time or a length; this reads as neither.
func when(t time.Time) string {
	t = t.Local()
	now := time.Now()
	d := now.Sub(t)
	today := startOfDay(now)
	switch {
	case d < time.Minute:
		return tx("刚刚")
	case d < time.Hour:
		return fmt.Sprintf(tx("%d 分钟前"), int(d/time.Minute))
	case !t.Before(today):
		return fmt.Sprintf(tx("%d 小时前"), int(d/time.Hour))
	case !t.Before(today.AddDate(0, 0, -1)):
		return tx("昨天")
	case !t.Before(today.AddDate(0, 0, -6)):
		return txn("%d 天前", int(math.Round(today.Sub(startOfDay(t)).Hours()/24)))
	case t.Year() == now.Year():
		return fmt.Sprintf(tx("%d月%d日"), t.Month(), t.Day())
	}
	return t.Format("2006-01-02")
}

// sidebarState is the sidebar's own state kept on Shell, and the inline
// rename a task row of 任务 carries.
type sidebarState struct {
	statusToggled [groupDone + 1]bool // toggled from each 按状态 group’s default visibility
	foldersOpen   bool
	teamFolder    *teamFolderChoice
	addedFolder   string
	scope         sidebarScope
	sideRows      []ui.Rect       // the list's rows as the frame before laid them out (sideListFoot)
	sideRowNew    bool            // a row of the list is laid out for the first time
	sideListShape [3]float32      // the list's top, height and rows the frame before
	sidebarOff    bool            // the sidebar is folded
	sidebarOn     bool            // the sidebar is asked for in a window too narrow for it
	fromSettings  string          // the page settings went over, where its way back leads
	wsFolded      map[string]bool // workspaces whose tasks the sidebar folds away
	wsShowAll     map[string]bool // workspaces listing all their tasks, past sideTasksShown
	renamingWS    string          // workspace of the task being renamed inline
	renamingID    string          // task id being renamed inline; "" when none
	renameDraft   string          // editable title while renaming inline
	renameFocus   bool            // focus the inline rename input on its first frame
	renameOnBoard bool            // edit the board row rather than its sidebar twin
}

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

// railW is the width of the rail left of the sidebar: an icon with its name
// under it.
const railW float32 = 72

// railItemH is the height of a button of the rail, railLowH in a window too low
// for all of them at that, and railFadeH of the fade over the pages that scroll
// there when even those do not fit.
const (
	railItemH float32 = 44
	railLowH  float32 = 36
	railFadeH float32 = 20
)

// rail is the strip left of the sidebar, every page of the window by name in
// groups a hairline apart: the sidebar's switch and 搜索; the work (看板,
// 自动化, Issue, 连廊); what was said and made (历史, 成果); what extends
// Alcove (插件, 技能, MCP and the plugins' own pages); and at its foot 通知,
// 反馈 and 设置. The pages between scroll in a window too low for them, so
// the two ends are always in reach.
func (s *Shell) rail(c *ui.Context, pal *palette, high float32) {
	if high == 0 {
		c.Invalidate() // not laid out yet
	}
	groups := s.railGroups()
	s.railLow = high > 0 && railHeight(c, groups, !s.navHidden(navFeedback)) > high
	if bar := c.TitleBar(); bar.Height > gutter {
		ui.Row(c).Height(bar.Height - gutter).Shrink(0).DragWindow()
	} else {
		ui.Box(c).Height(6)
	}
	sum := s.waitingSummary("")
	s.setDockBadge(sum.n, false)
	ui.Column(c).Padding(4, 0, 0).Gap(2).Shrink(0).AlignItems(ui.Center).Children(func() {
		s.sidebarSwitch(c, pal, sum)
		if s.railButton(c, pal, icSearch, tx("搜索"), s.shortcutTip(tx("搜索"), "palette"), false).Clicked() {
			s.openPalette()
		}
		navLine(c, pal)
	})
	s.railPages(c, pal, sum, groups)
	ui.Column(c).Padding(0, 0, 8).Gap(2).Shrink(0).AlignItems(ui.Center).Children(func() {
		navLine(c, pal)
		s.notificationBell(c, pal)
		if !s.navHidden(navFeedback) && s.railButton(c, pal, icBulb, tx("反馈"), tx("反馈"), s.feedback.open).Clicked() {
			s.openFeedback()
		}
		name := s.extensionText("settings", tx("设置"))
		if s.railButton(c, pal, icGear, name, s.shortcutTip(name, "settings"), s.page == PageSettings).Clicked() {
			s.page = PageSettings
		}
	})
}

// sidebarSwitch folds the sidebar away to give the page its width, and brings
// it back, the rail staying where it is. A window too narrow for the list
// beside the page folds it by itself, but the switch stays: folded by hand or
// by the window's width, the way back is this same button, or the rail would
// be a door with no handle.
func (s *Shell) sidebarSwitch(c *ui.Context, pal *palette, sum waitSum) {
	shown := s.sidebarShown(c)
	label := tx("收起侧栏")
	if !shown {
		label = tx("展开侧栏")
	}
	// The switch is never lit: lit, it would read as the page the rail is on,
	// and the rail lights one page at a time.
	// The side-bar switch already has a visible label. Its tooltip was drawn
	// above the rail button and could look like a dark floating strip over the
	// title area while the pointer rested on it.
	b := s.railButton(c, pal, icSidebar, tx("侧栏"), "", false).Label(label)
	// 看板 put away, or scrolled off in a low window, takes its badge with
	// it: the switch keeps a dot of the same count in the same color
	// (waitSum), so what waits on the user is never out of sight.
	if (s.navHidden(navBoard) || s.railCut) && sum.n > 0 {
		tip := fmt.Sprintf(tx("待处理 %d 件"), sum.n)
		b.Tooltip(label + " · " + tip)
		railDot(c, b, sum.tone(c, pal), tip)
	}
	if !b.Clicked() {
		return
	}
	if s.page == PageSettings {
		// Settings is a page of its own, the list put away: the way to the
		// list is the way out of settings.
		s.leaveSettings()
		return
	}
	s.sidebarOff = shown
	s.sidebarOn = !shown
}

// railGroups are the groups of pages between the rail's two ends, without the
// ones the user put away.
func (s *Shell) railGroups() [][]morePage {
	var groups [][]morePage
	for _, g := range [][]morePage{s.workPages(), s.recordPages(), s.morePages()} {
		g = slices.DeleteFunc(g, func(m morePage) bool { return s.navHidden(m.key) })
		if len(g) > 0 {
			groups = append(groups, g)
		}
	}
	return groups
}

// railHeight is what the whole rail takes at its usual size.
func railHeight(c *ui.Context, groups [][]morePage, feedback bool) float32 {
	const gap, line, pads = 2, 1 + 2*4, 4 + 8
	buttons := 4 // 侧栏, 搜索, 通知, 设置
	if feedback {
		buttons++
	}
	for _, g := range groups {
		buttons += len(g)
	}
	return max(6, c.TitleBar().Height-gutter) + pads + float32(buttons)*(railItemH+gap) + float32(len(groups)+1)*(line+gap)
}

// railPages are the pages between the rail's two ends.
func (s *Shell) railPages(c *ui.Context, pal *palette, sum waitSum, groups [][]morePage) {
	ui.Column(c).Grow(1).Basis(0).MinHeight(0).Children(func() {
		// The bar would lie on the names; the fade says there is more.
		sc := ui.Scroll(c).Key("rail-pages").Grow(1).Scrollbars(false)
		var list ui.Element
		// A window made lower can leave the page in front under the foot.
		high := sc.LayoutBounds().H
		moved := high != s.railHigh
		s.railHigh = high
		if moved {
			c.Invalidate()
		}
		lit := ""
		sc.Children(func() {
			list = ui.Column(c).Gap(2).AlignItems(ui.Center)
			list.Children(func() {
				for i, g := range groups {
					if i > 0 {
						navLine(c, pal)
					}
					for _, m := range g {
						b, on := s.railPage(c, pal, m, sum)
						if !on {
							continue
						}
						lit = m.key
						if s.railLit != lit || moved {
							// The page opened elsewhere (a shortcut, a search)
							// is brought into view once; the rail stays where
							// the user scrolls it after. A fade's height
							// more on each side keeps it clear of the fades.
							b.Children(func() {
								ui.Box(c).Absolute().Left(0).Right(0).Top(-railFadeH).Bottom(-railFadeH).IgnoreInput(true).ScrollIntoView()
							})
						}
					}
				}
			})
		})
		s.railLit = lit
		// 看板 is the first of the pages: its badge goes with the first rows
		// the edge cuts.
		if cut := sc.LayoutBounds().Y-list.LayoutBounds().Y > railFadeH/2; cut != s.railCut {
			s.railCut = cut
			c.Invalidate()
		}
		if !pal.vibrant {
			edgeFadesOver(c, pal.canvas, sc.LayoutBounds(), list.LayoutBounds(), 0, 0, railFadeH)
		}
	})
}

// railPage is one page's button on the rail, and whether it is the page in
// front.
func (s *Shell) railPage(c *ui.Context, pal *palette, m morePage, sum waitSum) (ui.Element, bool) {
	ic := m.ic
	if ic == nil {
		ic = icChat
	}
	on := (m.page != "" && s.page == m.page) || (m.here != nil && m.here())
	b := s.railButton(c.Key("rail:"+m.key), pal, ic, m.title, m.title, on)
	switch {
	case m.key == navBoard:
		s.boardNav(c, pal, b, sum)
		return b, on
	case m.key == navPlugins && s.pluginUpdatesAvailable():
		b.Tooltip(tx("插件有更新"))
		// An update is news, not a failure: red is only for what failed.
		railDot(c, b, pal.running, tx("插件有更新"))
	}
	if b.Clicked() {
		m.open()
	}
	return b, on
}

// railButton is an entry of the rail: an icon over its name, cut with an
// ellipsis where a plugin's is long, the whole of it in the tooltip with what
// else there is to say (tip). The page in front has the accent's wash under
// the accent's ink, so the rail says where the window is.
func (s *Shell) railButton(c *ui.Context, pal *palette, ic *ui.SVG, name, tip string, on bool) ui.Element {
	t := c.Theme()
	high, gap := railItemH, float32(2)
	if s.railLow {
		high, gap = railLowH, 0
	}
	b := ui.Column(c).Size(railW, high).Shrink(0).Gap(gap).AlignItems(ui.Center).Justify(ui.Center).Radius(radL).
		Cursor(ui.CursorPointer).Focusable().Label(tip).Transition(fade)
	if tip != "" {
		b.Tooltip(tip)
	}
	col := t.TextMuted
	switch {
	case on:
		b.Background(t.Accent.Alpha(0.14).Over(pal.sidebar))
		col = pal.link
	case b.Hovered():
		b.Background(pal.hover)
		col = t.Text
	}
	b.Children(func() {
		ui.Icon(c, ic).Size(18, 18).TextColor(col).Shrink(0)
		// One weight lit or not: a bolder name would take more than the rail
		// has for it (Automations).
		ui.Text(c, name).FontSize(11).TextColor(col).SingleLine().Ellipsis("…").MaxWidth(railW - 4)
	})
	return b
}

// railDot is a mark on the corner of an entry's icon.
func railDot(c *ui.Context, b ui.Element, color ui.Color, label string) {
	b.Children(func() {
		ui.Box(c).Size(8, 8).Radius(radS).Background(color).Absolute().Right(20).Top(4).Label(label)
	})
}

// navLine parts two groups of the rail.
func navLine(c *ui.Context, pal *palette) {
	ui.Box(c).Height(1).Width(40).Shrink(0).Background(pal.hairline).Margin(4, 0)
}

// sidebar is the left pane: 新任务, Index and the bots under their heading,
// then the tasks under the project each belongs to, the ones outside a project
// under 默认文件夹; the device it runs on at the foot. The pages are on the rail.
func (s *Shell) sidebar(c *ui.Context, pal *palette) {
	t := c.Theme()
	if bar := c.TitleBar(); bar.Height > gutter {
		// The window's buttons sit here.
		ui.Row(c).Height(bar.Height - gutter).Shrink(0).DragWindow()
	} else {
		ui.Box(c).Height(6)
	}
	ui.Column(c).Padding(0, 8, 8).Gap(1).Children(func() {
		s.sidebarNewTask(c, pal)
		ui.Box(c).Height(4)
		s.botSection(c, pal)
	})
	// Keep the view menu reachable even at the end of a long list.
	ui.Column(c).Padding(4, 8, 0).Shrink(0).Children(func() { s.sidebarListHeader(c, pal) })
	s.taskPickBar(c, pal, pickSide)
	// The list's foot leaves sideFadeH under its last row (显示更多), so that
	// row scrolls clear of the device bar; sideListFoot ends what shows of
	// the list on a whole row.
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		sc := ui.Scroll(c).Key(struct {
			scope sidebarScope
			gtd   bool
		}{s.scope, s.settings.SidebarGTD}).Grow(1)
		var list ui.Element
		s.sideRows, s.sideRowNew = s.sideRows[:0], false
		s.taskPicks.begin(pickSide)
		sc.Children(func() {
			list = ui.Column(c).Padding(0, 8, sideFadeH).Gap(1)
			list.Children(func() { s.projectSection(c, pal) })
		})
		if !pal.vibrant {
			s.sideListFoot(c, pal, sc.LayoutBounds(), list.LayoutBounds())
		}
	})
	ui.Column(c).Padding(8, 8, 8).Gap(4).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		s.setupGuideSidebarEntry(c, pal)
		s.relaunchButton(c)
		s.deviceMenu(c, pal)
		bar := ui.Row(c).Height(38).AlignItems(ui.Center).Radius(radL).Background(pal.content.Alpha(0.6)).Border(1, pal.hairline)
		if s.isRemote() {
			bar.Background(t.Accent.Alpha(0.14)).Border(1, t.Accent.Alpha(0.35))
		}
		bar.Children(func() {
			s.deviceSwitcher(c, pal)
			ui.Box(c).Width(1).Height(18).Background(pal.hairline).Shrink(0)
			n := len(s.workspaces)
			folders := ui.Row(c).Height(36).Padding(0, 8).Gap(4).Shrink(0).Radius(radM).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(tx("工作区管理")).
				Tooltip(txn("这台设备上有 %d 个工作区文件夹，点开查看或添加", n))
			if folders.Hovered() {
				folders.Background(pal.hover)
			}
			folders.Children(func() {
				ui.Icon(c, icFolder).Size(15, 15).TextColor(t.TextMuted)
				if s.addedFolder != "" {
					ui.Text(c, tx("已添加")).FontSize(12).TextColor(pal.done).Tooltip(s.addedFolder)
				} else {
					// The count says what it counts: a bare number by a
					// folder reads as anything.
					ui.Text(c, tx("文件夹")).FontSize(12).TextColor(t.TextMuted)
					ui.Text(c, fmt.Sprint(n)).FontSize(12).FontWeight(600).FontFeatures("tnum")
				}
			})
			if folders.Clicked() {
				s.remote.switcherOpen = false
				s.foldersOpen = true
			}
		})
	})
}

// onBoard reports whether one of 看板's views is in front.
func (s *Shell) onBoard() bool {
	return s.page == PageTasks || s.page == PageWaiting || s.page == PageActivity
}

// boardNav is what 看板's button b adds to a page's: the count of what waits
// on the user on its corner, which opens 待处理 itself.
func (s *Shell) boardNav(c *ui.Context, pal *palette, b ui.Element, sum waitSum) {
	b.Tooltip(s.shortcutTip(tx("看板"), "tasks"))
	// 看板 holds what waits on the user too: its count is 待处理's, in
	// its one colour (waitSum), whatever it holds.
	waiting := false
	if sum.n > 0 {
		b.Children(func() {
			// A taller target than the count, short of the icon's middle: a
			// click on the icon is the page's.
			n := ui.Row(c).Key("waiting-count").Absolute().Top(0).Right(4).MinWidth(24).Height(24).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Focusable().Label(txn("查看 %d 件待处理事项", sum.n)).Tooltip(s.shortcutTip(tx("待处理"), "waiting"))
			n.Children(func() { countTag(c, sum.tone(c, pal), sum.n) })
			waiting = n.Clicked()
		})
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

func (s *Shell) sidebarNewTask(c *ui.Context, pal *palette) {
	t := c.Theme()
	w := s.sidebarTarget()
	tip := tx("请先添加可用文件夹")
	if w != nil {
		tip = s.shortcutTip(fmt.Sprintf(tx("在「%s」里新建任务"), s.wsName(*w)), "new")
	} else if s.scope == scopeOrg {
		tip = tx("暂无可用的组织工作区")
	}
	// 新任务 is a button, not a row of the list: paper with an edge and a
	// soft shadow, so the one row lit in the sidebar is the page in front.
	ui.Row(c).Height(32).AlignItems(ui.Center).Children(func() {
		b := ui.Row(c).Key("sidebar-new").Grow(1).Height(32).Padding(0, 8).Gap(8).Radius(radL).AlignItems(ui.Center).Label(tx("侧栏新任务")).Tooltip(tip).
			Background(pal.content).Border(1, pal.edge).Transition(fade)
		color := pal.link
		if w == nil {
			color = t.TextMuted
		} else {
			b.Cursor(ui.CursorPointer).Focusable().Shadow(0, 1, 2, 0, pal.shadow)
			if b.Hovered() {
				b.Background(pal.hover.Over(pal.content))
			}
		}
		b.Children(func() {
			ui.Icon(c, icCompose).Size(15, 15).TextColor(color)
			ui.Text(c, tx("新任务")).FontSize(13).FontWeight(600).TextColor(color)
		})
		if w == nil {
			return
		}
		if b.Clicked() {
			s.newTaskHere()
		}
	})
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

// sidebarListHeader heads the task list: its name and the order it is in,
// and, with an organization, the switch between 全部, 个人 and 组织, in the
// open: it is how one gets from one's own work to the organization's.
func (s *Shell) sidebarListHeader(c *ui.Context, pal *palette) {
	order := tx("按时间")
	if s.settings.SidebarGTD {
		order = tx("按状态")
	}
	ui.Row(c).Height(26).Padding(0, 0, 0, 8).AlignItems(ui.Center).Children(func() {
		sideHeading(c, tx("任务"))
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
	})
	if !s.scopesShown() {
		s.scope = scopeAll // nothing to narrow to, and no switch to widen it with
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

// sideHeading is the name over a group of the sidebar (任务), the
// row's room up to what follows it.
func sideHeading(c *ui.Context, name string) {
	heading(c, name, 14).SingleLine().Grow(1)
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
func (s *Shell) indexRow(c *ui.Context, pal *palette) {
	// Her line says what of 待处理 is hers (indexWaiting: what no bot owns),
	// else what of hers is at work (indexWork), the same on every page. A
	// bot's requests are on the bot's row, so her number can be smaller than
	// 看板's badge, which counts all of 待处理.
	sum, work := s.indexWaiting(), s.indexWork()
	rt := s.indexRuntime()
	page := s.indexPage()
	r := ui.Row(c).Key("index-card").Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(s.agentName()).Transition(fade)
	switch {
	case page != "" && s.page == page:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		s.indexPicture(c, 32)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, s.agentName()).FontSize(13).FontWeight(550).SingleLine().Shrink(1).MinWidth(0)
				ui.Spacer(c)
				if at, ok := s.indexLastReply(); ok && at.After(startOfDay(time.Now())) {
					ui.Text(c, at.Local().Format("15:04")).FontSize(10.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
				}
			})
			ui.Text(c, indexState(rt, sum, work)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
	})
	if r.Clicked() {
		s.openIndex()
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

// morePage is one page of the rail.
type morePage struct {
	key, title string
	ic         *ui.SVG
	page       string      // the page a click shows, "" when open does the work
	open       func()      // what a click does
	here       func() bool // whether the page shown is this one, when it is not its id
}

// workPages are the rail's pages of the work under way; 看板 opens as
// boardNav says, 连廊 is there once an organization is joined.
func (s *Shell) workPages() []morePage {
	out := []morePage{
		{key: navBoard, title: tx("看板"), ic: icBoard, here: s.onBoard},
		{key: navAutomations, title: tx("自动化"), ic: icClock, page: PageAutomations, open: s.openAutomationsPage},
		{key: PageIssues, title: "Issue", ic: icIssue, page: PageIssues, open: s.openIssuesPage},
	}
	if s.cloisterMember.joined() {
		out = append(out, morePage{key: PageCloister, title: tx("连廊"), ic: icOrgBoard, page: PageCloister, open: s.openCloisterPage})
	}
	return out
}

// recordPages are the rail's pages of what was said and made, 历史 and 成果.
func (s *Shell) recordPages() []morePage {
	var out []morePage
	if m, ok := s.historyPage(); ok {
		out = append(out, m)
	}
	return append(out, morePage{key: PageArtifacts, title: tx("成果"), ic: icArtifact, page: PageArtifacts, open: s.openArtifacts})
}

// morePages are the rail's pages of what extends Alcove: 插件, 技能, MCP, then
// the plugins' own pages but the market's, which is 插件.
func (s *Shell) morePages() []morePage {
	market := s.marketNav()
	out := []morePage{
		{key: navPlugins, title: s.extensionText("plugins", tx("插件")), ic: icPuzzle, open: s.openPlugins, here: s.underPlugins},
		{key: pageSkills, title: tx("技能"), ic: icSparkle, page: pageSkills, open: s.openSkills},
		{key: pageMCP, title: "MCP", ic: icPlug, page: pageMCP, open: s.openMCP},
	}
	for _, n := range s.pluginNav() {
		if market != nil && n.page == market.page {
			continue // 插件
		}
		out = append(out, morePage{key: n.page, title: n.title, ic: n.icon, page: n.page, open: func() { s.page = n.page }})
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

// botSection is the bots under a heading that folds them away, 管理 and 新 Bot
// at its end: Index on a row of her own, then a row of the others' pictures,
// each with its own waiting work on its corner, its name on hover.
func (s *Shell) botSection(c *ui.Context, pal *palette) {
	list := s.sidebarBots()
	_, canMake := s.maker()
	canImport := s.App != nil && s.PickBotFile != nil
	canImportExternal := s.App != nil && !s.isRemote()
	pendingImports := len(s.bots.imports)
	folded := s.deviceSettings().Interface.BotsFolded
	ui.Row(c).Height(28).Gap(4).AlignItems(ui.Center).Children(func() {
		s.botHeading(c, pal, list, folded)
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
		switch {
		case ways > 1:
			smallIconButton(c, pal, icPlus, tx("添加 Bot")).PopoverMenuButton(func(m *ui.Menu) {
				if canMake && m.Item(tx("新 Bot")).Chosen() {
					s.newBot()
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
	if folded {
		return
	}
	s.indexRow(c, pal)
	if len(list) == 0 {
		return
	}
	// The row shows whole tiles only, as many as fit: a picture or its
	// name is never cut at the edge.
	row := ui.Row(c).Key("bots").Gap(4).Padding(0, 4, 4, 4).AlignItems(ui.Center)
	room := row.LayoutBounds().W - 8
	fit := max(1, int(room/botTileW))
	row.Children(func() {
		strip := &s.bots.strip
		sc := ui.ScrollHorizontal(c).Shrink(1).MinWidth(0).TrackScroll(strip)
		if room > 0 {
			sc.Width(float32(min(fit, max(1, len(list)))) * botTileW)
		} else {
			sc.Grow(1)
		}
		sc.HandleInput(func(ev ui.InputEvent) bool {
			// Native horizontal gestures and Shift+wheel stay with the toolkit.
			if ev.Kind != ui.InputScroll || ev.DX != 0 || ev.Mods != 0 {
				return false
			}
			x := min(strip.MaxX, max(float32(0), strip.X+ev.DY))
			if x == strip.X {
				return false
			}
			strip.X = x
			return true
		}).Children(func() {
			ui.Row(c).AlignItems(ui.Start).Children(func() {
				for _, ct := range list {
					s.botRow(c, pal, ct)
				}
			})
		})
	})
}

// botHeading names the bots and folds them, remembered on this computer.
// Folded, it counts the bots' waiting work, which their pictures carry.
func (s *Shell) botHeading(c *ui.Context, pal *palette, list []app.Contact, folded bool) {
	label := tx("收起 Bot 列表")
	if folded {
		label = tx("展开 Bot 列表")
	}
	// The heading fills the row up to its buttons, but the name alone is what
	// lights: the row's empty middle is not a control.
	ui.Row(c).Grow(1).MinWidth(0).Children(func() {
		b := ui.Row(c).Key("bots:fold").Height(28).Padding(0, 8).Gap(4).Radius(radM).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Focusable().Label(label).Expanded(!folded).Transition(fade)
		if b.Hovered() {
			b.Background(pal.hover)
		}
		b.Children(func() {
			heading(c, "Bot", 14).SingleLine()
			arrow := ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
			target := float32(0)
			if folded {
				target = -90
			}
			arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
			if folded {
				n := 0
				for _, ct := range list {
					waiting, _ := s.botWork(ct)
					n += len(waiting) + len(s.requestsFor(ct))
				}
				countTag(c, pal.waiting, n)
			}
		})
		if b.Clicked() {
			s.setInterface(func(o *app.InterfaceOptions) { o.BotsFolded = !folded })
		}
	})
}

// botTileW is the width of a bot in the sidebar's row: its picture with
// its name under it, wide enough for a long word whole (Antigravity). Four
// side by side fill the standard sidebar, so nothing stands between them.
const botTileW float32 = 58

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

// indexWork counts Index's own work: a bot's card or another executor's
// task at work is not Index at work. A run that failed (a key the service
// refused) stops being hers to name once a later turn of hers completed:
// the model answered since, so what failed is that task's alone.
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
			if !onIndex(tk) {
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

// botRow is a bot in the sidebar's row: its picture, its name under it in
// small words, on two lines where it is long, and its latest news in the
// tooltip.
// The bot whose page is in front is lit as a row of the sidebar is, the
// tile keeping its footprint, so nothing in the row moves as the page
// changes.
func (s *Shell) botRow(c *ui.Context, pal *palette, ct app.Contact) {
	t := c.Theme()
	page := botPage(ct.Home, ct.ID)
	waiting, running := s.botWork(ct)
	tip := ct.Name
	reqs := s.requestsFor(ct)
	requests := len(reqs)
	if requests > 0 {
		tip += tx("\n有审批或提问") + tx(wordWaits)
	} else if line := botLine(ct, waiting, running); line != "" {
		tip += "\n" + line
	}
	sel := s.page == page
	r := ui.Column(c).Key(page).Width(botTileW).Padding(4, 0).Gap(2).Radius(radL).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Focusable().Label(ct.Name).Tooltip(tip).Shrink(0).Transition(fade)
	ink := t.TextMuted
	switch {
	case sel:
		r.Background(pal.selected)
		ink = t.Text
	case r.Hovered():
		r.Background(pal.hover)
		ink = t.Text
	}
	if ct.Status == "offline" || ct.Status == "disabled" {
		r.Opacity(0.5)
	}
	r.Children(func() {
		ui.Box(c).Size(26, 26).Shrink(0).Children(func() {
			s.botFace(c, ct, 26)
			if n := s.botWaitCount(waiting, reqs); n > 0 {
				ui.Row(c).Absolute().Top(-4).Right(-8).Children(func() {
					countTag(c, pal.waiting, n)
				})
			}
		})
		// The whole name, on two lines where it is long (Claude / Code):
		// a name cut to 「Claud…」 does not say which bot it is.
		name := ui.Text(c, ct.Name).FontSize(11).TextColor(ink).MaxLines(2).Ellipsis("…").TextAlign(ui.Center).
			LineHeight(1.2).Width(botTileW)
		if sel {
			name.FontWeight(600)
		}
	})
	s.botRemovalMenu(r, ct)
	if sel && s.bots.stripShown != page {
		// The bot opened elsewhere (a card, a search) is brought into the
		// strip once; the strip stays where the user scrolls it after.
		s.bots.stripShown = page
		r.ScrollIntoView()
	}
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
		return fmt.Sprintf(tx("%d 件%s · %s"), len(waiting), tx(wordWaits), waiting[0].Title)
	case len(running) > 0:
		return fmt.Sprintf(tx("正在做「%s」"), clipRunes(running[0].Title, 24))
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
	railLit       string          // the page the rail lit the frame before, brought into view when it changes
	railCut       bool            // the rail's first page is scrolled off its top
	railLow       bool            // the window is too low for the rail's usual buttons
	railHigh      float32         // how high the rail's pages showed the frame before
	sidebarOff    bool            // the sidebar is folded away, the rail staying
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

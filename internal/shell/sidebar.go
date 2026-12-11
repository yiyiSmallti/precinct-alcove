package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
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

// sidebar is the left pane (IA v2): the wordmark and the device it runs on,
// Index's card, the way to 待处理 (the red number), 任务 and 更多 (the pages
// besides them), the bots as contacts with what each is doing, and the
// settings at the foot. Sessions and workspaces are not listed here: a
// task is opened from 任务, and a bot's own work from its page.
func (s *Shell) sidebar(c *ui.Context, pal *palette) {
	t := c.Theme()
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
		ui.Box(c).Height(8)
		s.indexCard(c, pal)
		ui.Box(c).Height(6)
		n := s.inboxCount()
		if hintRow(c, pal, "waiting", "待处理", "1", s.page == PageWaiting, func() {
			ic := ui.Icon(c, icInbox).Size(15, 15).TextColor(t.TextMuted)
			if n > 0 {
				ic.TextColor(t.Danger)
			}
			ui.Text(c, "待处理").FontSize(13).Grow(1)
			countTag(c, t.Danger, n)
		}) {
			s.page = PageWaiting
		}
		if hintRow(c, pal, PageTasks, "任务", "2", s.page == PageTasks, func() {
			ui.Icon(c, icList).Size(15, 15).TextColor(t.TextMuted)
			ui.Text(c, "任务").FontSize(13).Grow(1)
		}) {
			s.page = PageTasks
		}
		s.moreGroup(c, pal)
	})
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(0, 10, 12).Gap(1).Children(func() {
			s.botSection(c, pal)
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

// indexCard is Index herself, at the head of the sidebar: her picture, what
// she is doing, and when she last answered; a click opens her conversation.
func (s *Shell) indexCard(c *ui.Context, pal *palette) {
	t := c.Theme()
	running, waiting := s.indexWork()
	page := s.indexPage()
	card := cardBox(c, pal, cardClick).Key("index-card").Padding(8, 10).Gap(10)
	if page != "" && s.page == page {
		card.Border(1, t.Accent.Alpha(0.45))
	}
	card.Children(func() {
		avatar(c, s.indexFace(), 26)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, s.agentName()).FontSize(13).FontWeight(600).SingleLine().Shrink(1).MinWidth(0)
				if waiting > 0 {
					countTag(c, pal.waiting, waiting)
				}
				ui.Spacer(c)
				if at, ok := s.indexLastReply(); ok && at.After(startOfDay(time.Now())) {
					ui.Text(c, at.Local().Format("15:04")).FontSize(10.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
				}
			})
			ui.Text(c, indexState(running, waiting)).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
		})
	})
	if card.Clicked() {
		s.openIndex()
	}
}

// indexState is what Index is doing, in a few words under her name.
func indexState(running, waiting int) string {
	switch {
	case waiting > 0:
		return fmt.Sprintf("有 %d 件事等你", waiting)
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

// indexFace is her picture: her assistant plugin's, else her stone.
func (s *Shell) indexFace() *ui.Bitmap {
	if b := s.face(s.assistantPlugin()); b != nil {
		return b
	}
	return indexAvatar()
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

// moreGroup is 更多: the pages besides 待处理 and 任务, folded away until
// asked for.
func (s *Shell) moreGroup(c *ui.Context, pal *palette) {
	t := c.Theme()
	open := s.moreOpen
	r := ui.Row(c).Key("more").Height(30).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label("更多").Transition(fade)
	switch {
	case open:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		ui.Icon(c, icMore).Size(15, 15).TextColor(t.TextMuted)
		ui.Text(c, "更多").FontSize(13).Grow(1)
		arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle)
		target := float32(-90)
		if open {
			target = 0
		}
		arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
	})
	if r.Clicked() {
		s.moreOpen = !open
	}
	if !open {
		return
	}
	for _, m := range s.morePages() {
		sel := s.page == m.page || m.here != nil && m.here()
		if listRow(c, pal, "more:"+m.key, m.title, sel, func() {
			ic := m.ic
			if ic == nil {
				ic = icChat
			}
			ui.Row(c).Width(15).Shrink(0)
			ui.Text(c, m.title).FontSize(12.5).SingleLine().Grow(1).MinWidth(0)
			if m.aside != nil {
				m.aside()
			}
		}) {
			m.open()
		}
	}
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

// morePages are the pages under 更多, in the order of the structure
// (ia-v2 §全局): 技能, MCP, 自动化, 插件市场, then the plugins' own pages.
// When the market plugin puts its own 插件市场 in the sidebar (its market
// page, with the count of updates), that one stands for the market alone.
func (s *Shell) morePages() []morePage {
	nav := s.pluginNav()
	marketNav := false
	for _, n := range nav {
		marketNav = marketNav || n.page == pagePlugin+marketPlugin || strings.HasPrefix(n.page, pageView+marketPlugin+"#")
	}
	out := []morePage{
		{key: pageSkills, title: "技能", ic: icSparkle, open: s.openSkills},
		{key: pageMCP, title: "MCP", ic: icPuzzle, open: s.openMCP},
		{key: "automations", title: "自动化", ic: icClock, page: PageAutomations, open: s.openAutomationsPage},
	}
	if !marketNav {
		out = append(out, morePage{key: "market", title: "插件市场", ic: icPuzzle, open: s.openPlugins})
	}
	for _, n := range nav {
		n := n
		out = append(out, morePage{key: n.page, title: n.title, ic: n.icon, open: func() { s.page = n.page }})
	}
	return out
}

// botSection is the bots, as contacts: each with its picture, its latest
// news and when that was; its own waiting work is the number beside its
// name. 新 bot and 搜索 sit in the section's head.
func (s *Shell) botSection(c *ui.Context, pal *palette) {
	t := c.Theme()
	clicked := false
	ui.Row(c).Height(30).Padding(10, 4, 0, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Bot").FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Grow(1)
		if smallIconButton(c, pal, icSearch, "搜索").Clicked() {
			clicked = true
		}
		if _, ok := s.maker(); ok {
			if smallIconButton(c, pal, icPlus, "新 bot").Clicked() {
				clicked = true
				s.newBot()
			}
		}
	})
	if clicked {
		s.openPalette()
	}
	for _, ct := range s.otherContacts() {
		s.botRow(c, pal, ct)
	}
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

// botRow is one bot in the sidebar: its picture, its name (and how many of
// its cards wait on the user), when it last said something, and a line of
// what that was.
func (s *Shell) botRow(c *ui.Context, pal *palette, ct app.Contact) {
	page := botPage(ct.Home, ct.ID)
	waiting, running := s.botWork(ct)
	r := ui.Row(c).Key(page).Padding(7, 8).Gap(9).AlignItems(ui.Start).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(ct.Name).Transition(fade)
	switch {
	case s.page == page:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		s.botFace(c, ct, 24)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, ct.Name).FontSize(13).FontWeight(550).SingleLine().Shrink(1).MinWidth(0)
				if ct.Status == "offline" {
					tagLabel(c, pal, "离线")
				}
				countTag(c, pal.waiting, len(waiting))
				ui.Spacer(c)
				if ct.Last != nil && !ct.Last.TS.IsZero() {
					ui.Text(c, when(ct.Last.TS)).FontSize(10.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
				}
			})
			ui.Text(c, botLine(ct, waiting, running)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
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
	moreOpen    bool   // 更多 lists its pages
	renamingWS  string // workspace of the task being renamed inline
	renamingID  string // task id being renamed inline; "" when none
	renameDraft string // editable title while renaming inline
	renameFocus bool   // focus the inline rename input on its first frame
}

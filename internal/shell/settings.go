package shell

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// The settings page: a directory on the left, grouped, and the chosen page
// on the right. The pages are main's: 外观, 模型, Agent (agents + runtimes),
// 通用 (permissions, updates, background, the agent's identity,
// advanced and diagnostics) and 设备.

const (
	sysMono    = "默认等宽字体"
	tabLook    = 0
	tabModel   = 1
	tabAgents  = 2
	tabOther   = 3
	tabDevices = 4
	tabUsage   = 5

	tabNotifications = 6
	// tabShortcuts is 7 (settings_search.go).
	tabTerminalPage = 8
	tabChatPage     = 9
	tabBrowserPage  = 10
	tabGitPage      = 11

	// Legacy tab aliases kept for menu/command/test entry points after
	// consolidating 8 tabs into 5.
	tabRuntimes = tabAgents
	tabPlugins  = tabOther
	tabSoul     = tabOther
)

// prefsState is the settings page's own state.
type prefsState struct {
	chatLinks    chatLinks
	shellNames   string // the variable names being typed on the 聊天 page
	shellSaved   string // what the field was last filled from
	chatAskErr   string // why the last title or suggestion was not got
	tab          int
	open         map[string]bool // collapsible section open overrides, by key
	monos        []string        // monospaced font families, once listed
	listing      bool
	codePick     string // the code font field's text
	codeSet      string // what the field was last filled from
	custom       ui.Color
	hue          float32 // the custom accent's hue, kept while its hex is gray
	hex          string  // the picker's hex field
	picking      bool    // the custom accent's picker is open
	picked       bool    // and a color was picked, not saved yet
	soulDraft    string
	soulPreset   string // 从预设开始's pick
	soulLoaded   string
	soulSaving   bool
	soulErr      string
	soulSaved    bool
	proxyDraft   appProxyDraft
	addedCred    string // the service just connected, lit for a moment
	addedLabel   string // its label, when a remote device adds it by name
	serviceQuery string // the search over the connected services
	git          gitPrefs
}

var zooms = []struct {
	label string
	z     float32
}{{"小", 0.9}, {"标准", 1}, {"大", 1.1}, {"特大", 1.25}}

func (s *Shell) settingsTabs() []struct{ label string } {
	return []struct{ label string }{
		{tx("外观")},
		{tx("模型服务")},
		{tx("执行者")},
		{tx("通用")},
		{tx("设备")},
		{tx("用量")},
		{tx("通知")},
		{tx("快捷键")},
		{tx("终端")},
		{tx("聊天")},
		{tx("浏览器")},
		{tx("工作区与 Git")},
	}
}

// settingsNavGroup is one heading of the settings' left directory and the
// pages under it. The pages are main's: runtimes live in Agent, and the
// agent's identity lives in 通用. Every page is under a heading: 设备 and
// 用量 (where tasks run, and what they ran there) share one, so no page
// stands loose between the groups.
type settingsNavGroup struct {
	title string
	tabs  []int
}

var settingsNavGroups = []settingsNavGroup{
	{"执行者与模型", []int{tabAgents, tabModel}},
	{"功能", []int{tabChatPage, tabTerminalPage, tabBrowserPage, tabGitPage}},
	{"设备与用量", []int{tabDevices, tabUsage}},
	{"外观与通用", []int{tabLook, tabNotifications, tabOther, tabShortcuts}},
}

func (s *Shell) isSectionOpen(key string, def bool) bool {
	if s.prefs.open != nil {
		if v, ok := s.prefs.open[key]; ok {
			return v
		}
	}
	return def
}

func (s *Shell) setSectionOpen(key string, open bool) {
	if s.prefs.open == nil {
		s.prefs.open = map[string]bool{}
	}
	s.prefs.open[key] = open
}

func (s *Shell) settingsView(c *ui.Context, pal *palette) {
	tabs := s.settingsTabs()
	tab := tabs[min(max(s.prefs.tab, 0), len(tabs)-1)]
	pageHeader(c, pal, head{title: tab.label, actions: func() {
		s.pageButtons(c, pal, s.waitingSummary(""))
	}})
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		s.beginSettingJump(c)
		defer s.endSettingJump(c)
		// The page stands in the middle of the room the directory leaves, at
		// the reading width every other page has.
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			fadingPage(c, pal, func() {
				ui.Column(c).Padding(pagePadTop, 40, pagePadFoot).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(16).Children(func() {
						switch s.prefs.tab {
						case tabShortcuts:
							s.shortcutSettings(c, pal)
						case tabLook:
							s.appearanceSettings(c, pal)
							s.interfaceSettings(c, pal)
						case tabModel:
							s.modelSettings(c, pal)
						case tabAgents:
							s.agentsAndRuntimesSettings(c, pal)
						case tabDevices:
							s.devicesSettings(c, pal)
						case tabUsage:
							s.usageSettings(c, pal)
						case tabNotifications:
							s.notificationsSettings(c, pal)
						case tabTerminalPage:
							s.terminalPageSettings(c, pal)
						case tabChatPage:
							s.chatSettings(c, pal)
						case tabBrowserPage:
							s.browserSettings(c, pal)
						case tabGitPage:
							s.gitSettings(c, pal)
						default:
							s.otherSettings(c, pal)
						}
					})
				})
			})
		})
	})
}

// leaveSettings goes back to the page settings was opened over, or to 看板
// when it was opened first.
func (s *Shell) leaveSettings() {
	s.page = s.fromSettings
	if s.page == "" || s.page == PageSettings {
		s.page = PageTasks
	}
}

// settingsDirW is the settings' directory's width.
const settingsDirW float32 = 208

// settingsInFront reports whether settings is what the window shows: a
// review of changes opened over it takes the whole page.
func (s *Shell) settingsInFront() bool {
	return s.page == PageSettings && (s.gitReview == nil || s.isRemote()) && s.diff == nil && !s.gitHistoryCurrent()
}

// settingsHead is what stands over the directory: the way back to where the
// window was, where the sidebar's switch is on the other pages, and under it
// what the pages below are.
func (s *Shell) settingsHead(c *ui.Context, pal *palette) {
	left := float32(8)
	if c.TitleBar().Left > 0 {
		left = switchLeft(c)
	}
	ui.Row(c).Key("settings-head").Height(barHeight(c)).Padding(0, 8, 0, left).Gap(4).Shrink(0).AlignItems(ui.Center).DragWindow().Children(func() {
		if iconButton(c, pal, icBack, tx("返回"), false).Size(headBtn, headBtn).Clicked() {
			s.leaveSettings()
		}
	})
	// The name stands under the window's buttons, where the other pages'
	// sidebar has its first heading.
	ui.Row(c).Key("settings-name").Height(32).Padding(0, 16).Shrink(0).AlignItems(ui.Center).Children(func() {
		heading(c, s.extensionText("settings", tx("设置")), 16).SingleLine()
	})
}

// settingsDirectory is the window's sidebar while settings shows: the pages
// grouped under their headings, the chosen one lit, scrolled on its own. Deep links set
// prefs.tab, and the directory follows it. Up and Down move the focus among
// the rows; Enter opens the focused one.
func (s *Shell) settingsDirectory(c *ui.Context, pal *palette) {
	tabs := s.settingsTabs()
	s.settingsHead(c, pal)
	ui.Column(c).Grow(1).Basis(0).MinHeight(0).Children(func() {
		if s.settingsSearch(c, pal) {
			return
		}
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(12, 8).Gap(2).FocusGroup(ui.Vertical).Children(func() {
				for gi, g := range settingsNavGroups {
					if gi > 0 {
						ui.Box(c).Height(8)
					}
					heading(c, tx(g.title), 14).Padding(8, 8, 4)
					for _, ti := range g.tabs {
						if s.settingsDirRow(c, pal, ti, tabs[ti].label) {
							s.prefs.tab = ti
						}
					}
				}
			})
		})
	})
}

// settingsDirRow is one page in the directory: its icon, name and a short
// count, lit when it is the page shown.
func (s *Shell) settingsDirRow(c *ui.Context, pal *palette, tab int, label string) bool {
	t := c.Theme()
	sel := s.prefs.tab == tab
	r := ui.Row(c).Key(fmt.Sprintf("settings-tab:%d", tab)).Height(pal.rowH).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	switch {
	case sel:
		// In the dark the chosen page takes more of the accent: at the
		// light's share it sank into the paper.
		share := float32(0.14)
		if t.Dark {
			share = 0.24
		}
		r.Background(t.Accent.Alpha(share))
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		col := t.TextMuted
		if sel {
			col = t.Accent
		}
		ui.Icon(c, settingsTabIcon(tab)).Size(14, 14).TextColor(col).Shrink(0)
		txt := ui.Text(c, label).FontSize(13).SingleLine().Grow(1).MinWidth(0)
		if sel {
			txt.FontWeight(600).TextColor(t.Text)
		}
	})
	return r.Clicked()
}

// settingsTabIcon is the mark of a page in the directory.
func settingsTabIcon(tab int) *ui.SVG {
	switch tab {
	case tabAgents:
		return icAgent
	case tabModel:
		return icModel
	case tabDevices:
		return icDevice
	case tabLook:
		return icImage
	case tabUsage:
		return icChart
	case tabShortcuts:
		return icKeyboard
	case tabNotifications:
		return icBell
	case tabTerminalPage:
		return icTerminal
	case tabChatPage:
		return icChat
	case tabBrowserPage:
		return icGlobe
	case tabGitPage:
		return icBranch
	}
	return icGear
}

// tabButton is one segment of a segmentTrack, named by its words. It
// reports a click.
func tabButton(c *ui.Context, pal *palette, label string, sel bool) bool {
	return segment(c, pal, "tab:"+label, label, label, sel)
}

// setAppearance shows a new look at once and saves it.
func (s *Shell) setAppearance(ap app.Appearance) {
	s.settings.Appearance = ap
	s.saveSettings(s.settings)
}

// listFonts asks the system for its monospaced font families, once, off
// the UI thread (it can take a while with many fonts).
func (s *Shell) listFonts() {
	if s.prefs.listing || s.prefs.monos != nil {
		return
	}
	s.prefs.listing = true
	go func() {
		monos := []string{sysMono}
		for _, f := range ui.FontFamilies() {
			if f.Name != "" && f.Name[0] != '.' && f.Monospaced {
				monos = append(monos, f.Name)
			}
		}
		sort.Strings(monos[1:])
		s.post(func() { s.prefs.monos, s.prefs.listing = monos, false })
	}()
}

func (s *Shell) appearanceSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	ap := s.settings.Appearance
	s.listFonts()
	s.listAllFonts()

	settingsGroup(c, pal, tx("主题"), func() {
		prefRow(c, pal, tx("模式"), "", func() {
			ui.Row(c).Gap(12).Children(func() {
				for _, m := range []struct{ id, label string }{{"", tx("跟随系统")}, {"light", tx("浅色")}, {"dark", tx("深色")}} {
					if s.modeCardThemes(c, pal, ap, m.id, m.label, ap.Mode == m.id) {
						ap.Mode = m.id
						s.setAppearance(ap)
					}
				}
			})
		})
		prefRow(c, pal, tx("主题色"), "", func() {
			ui.Column(c).Gap(8).AlignItems(ui.End).Grow(1).MinWidth(0).Children(func() {
				row := ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap()
				row.Children(func() {
					cur, namedTheme, themeAccent := accentSwatchSelection(ap, s.settings.CustomThemes, t.Dark)
					for i, in := range institutions {
						d := derive(in.hex)
						col := d.light
						if t.Dark {
							col = d.dark
						}
						if swatch(c, pal, "accent-"+in.hex, tx(in.name), col, strings.EqualFold(cur, in.hex)) {
							// 石青 is the default, stored as "". A named theme
							// follows its own accent until the user picks one.
							before := ap.Accent
							ap.Accent = in.hex
							if (i == 0 && !namedTheme) || (namedTheme && strings.EqualFold(in.hex, themeAccent) && !strings.EqualFold(before, in.hex)) {
								ap.Accent = ""
							}
							s.setAppearance(ap)
						}
					}
					ui.Box(c).Size(1, 18).Background(pal.hairline).Margin(0, 2)
					s.customAccent(c, pal, ap)
				})
				if s.prefs.picking {
					// As wide as the three mode cards over it (3 × 112 and
					// their gaps), so the panel lines up with the group
					// rather than floating at a width of its own.
					ui.Column(c).Key("accent-picker").Width(3*112+2*12).MaxWidthPercent(100).Padding(8).Radius(radL).Border(1, pal.hairline).Transition(fade).Children(func() {
						s.accentPicker(c, pal)
					})
				}
			})
		})
		s.appearanceThemeRows(c, pal)
	})

	settingsGroup(c, pal, tx("显示"), func() {
		s.languageRow(c, pal)
		prefRow(c, pal, tx("界面大小"), "", func() {
			cur := 1
			for i, z := range zooms {
				if ap.Zoom == z.z || ap.Zoom == 0 && z.z == 1 {
					cur = i
				}
			}
			labels := make([]string, len(zooms))
			for i, z := range zooms {
				labels[i] = tx(z.label)
			}
			if segmentPick(c, pal, "zoom", tx("界面大小"), &cur, labels...) {
				ap.Zoom = zooms[cur].z
				if ap.Zoom == 1 {
					ap.Zoom = 0
				}
				s.setAppearance(ap)
			}
		})
		s.appearanceDisplayRows(c, pal)
	})

	settingsGroup(c, pal, tx("实时预览"), func() {
		s.appearancePreview(c, pal)
	})

	lookSummary := orDefault(ap.CodeFont, tx(sysMono))
	s.collapsibleGroup(c, pal, "look:more", tx("字体与动效"), lookSummary, false, func() {
		prefRow(c, pal, tx("代码字体"), "", func() {
			if ap.CodeFont != s.prefs.codeSet || s.prefs.codePick == "" {
				s.prefs.codeSet, s.prefs.codePick = ap.CodeFont, orDefault(ap.CodeFont, tx(sysMono))
			}
			if len(s.prefs.monos) > 0 {
				s.prefs.monos[0] = tx(sysMono)
			}
			if fontField(c, &s.prefs.codePick, s.prefs.monos, tx("代码字体")) {
				ap.CodeFont = fromDefault(s.prefs.codePick, tx(sysMono))
				s.prefs.codeSet = ap.CodeFont
				s.setAppearance(ap)
			}
		})
		s.appearanceFontRows(c, pal)
		s.appearanceChatRows(c, pal)
		s.appearanceEditorRows(c, pal)
	})

	if ap != (app.Appearance{}) || len(s.settings.CustomThemes) > 0 {
		ui.Row(c).Children(func() {
			if button(c, btnSecondary, tx("恢复默认外观")).Clicked() {
				s.askResetAppearance()
			}
		})
	}
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func fromDefault(v, def string) string {
	if v == def {
		return ""
	}
	return v
}

// fontField is a drop-down of font families; it reports a choice.
func fontField(c *ui.Context, pick *string, options []string, label string) bool {
	if options == nil {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			ui.Text(c, tx("正在读取系统字体…")).FontSize(12.5).TextColor(c.Theme().TextMuted)
		})
		return false
	}
	return ui.Select(c, pick, options).Label(label).Width(260).MaxWidthPercent(100).Changed()
}

// settingsGroup is a group of setting rows under its name in the serif,
// opened by a line and divided by hairlines: no box around them.
func settingsGroup(c *ui.Context, pal *palette, title string, rows func()) {
	settingsGroupWith(c, pal, title, nil, rows)
}

// settingsGroupWith is settingsGroup with trail at the end of its name's
// line: what acts on the whole group.
func settingsGroupWith(c *ui.Context, pal *palette, title string, trail, rows func()) {
	ui.Column(c).Gap(8).Padding(4, 0, 0).Children(func() {
		if title != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				revealSetting(c, pal, heading(c, title, headingCard), title)
				if trail != nil {
					ui.Spacer(c)
					trail()
				}
			})
		}
		ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(c.Theme().Border).Children(rows)
	})
}

// foldGroup is a titled run of collapsible groups (collapsibleGroup), one
// row each: related low-frequency options share a title instead of piling up
// as groups of their own.
func (s *Shell) foldGroup(c *ui.Context, pal *palette, title string, folds func()) {
	settingsGroup(c, pal, title, func() {
		s.foldRows = true
		folds()
		s.foldRows = false
	})
}

// collapsibleGroup is a group of settings that stays collapsed into a single
// summary row until clicked, keeping low-frequency options out of the way.
func (s *Shell) collapsibleGroup(c *ui.Context, pal *palette, key, title, summary string, defOpen bool, rows func()) {
	open := s.isSectionOpen(key, defOpen)
	var box ui.Element
	if s.foldRows {
		box = ui.Column(c).Key("foldcard:"+key).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	} else {
		box = ui.Column(c).Key("foldcard:"+key).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	}
	box.Children(func() {
		traceSetting("group", key, title)
		head := ui.Row(c).Key("fold:"+key).Padding(pal.rowPadV, 0).MinHeight(prefRowH + 2*pal.rowPadV).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(title)
		revealSetting(c, pal, head, key)
		if open {
			head.BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		}
		head.Children(func() {
			// The row's words stand on the page's edges, as a setting's do,
			// so the pointer tints them rather than filling behind them.
			name, ink := ui.Text(c, title).FontSize(13).FontWeight(600).Shrink(0), pal.subtle
			if head.Hovered() {
				name.TextColor(pal.link)
				ink = pal.link
			}
			ui.Spacer(c)
			if !open && summary != "" {
				ui.Text(c, summary).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
			}
			arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(ink).Shrink(0)
			target := float32(0)
			if !open {
				target = -90
			}
			arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
		})
		if head.Clicked() {
			s.setSectionOpen(key, !open)
		}
		if open {
			ui.Column(c).Children(rows)
		}
	})
}

// prefRowMin is the narrowest row that still has room for a control beside
// the name, and prefRowH the height a one-line control takes in a row, so a
// row with a switch and one with a list stand at the same pitch.
const (
	prefRowMin float32 = 520
	prefRowH   float32 = 28
)

// prefFieldW is a text field's width in a row: one width, so fields under
// each other end and begin together. A row's control is only as wide as it
// asks to be, so a field that grows has nothing to grow into.
const prefFieldW float32 = 320

// prefRow is one setting: its name at the left and its control at the right
// end of the row. A setting has no line explaining it: the name says what it
// does. hint is for a state that changes (a permission not granted, a code's
// expiry, what failed), never for what the setting means; a name that cannot
// say it all has a tooltip on the row returned. Where the page is narrow the
// name sits over the control.
func prefRow(c *ui.Context, pal *palette, label, hint string, control func()) ui.Element {
	return prefRowKey(c, pal, label, label, hint, control)
}

// plainRow is a prefRow the settings search does not list: one of many of a
// kind (a device, a project, a server), found through their group.
func plainRow(c *ui.Context, pal *palette, label, hint string, control func()) ui.Element {
	row := ui.Column(c).Padding(pal.rowPadV, 0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	// The row's own width decides, not the window's: the directory and an
	// open side pane take their share of the window.
	w := row.LayoutBounds().W
	row.Children(func() {
		if w > 0 && w < prefRowMin {
			formField(c, label, hint, true, func() { ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(control) })
			return
		}
		ui.Row(c).Gap(24).AlignItems(ui.Center).MinHeight(prefRowH).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(formLabelW).Gap(2).Children(func() {
				nameAndHint(c, c.Theme(), label, hint)
			})
			ui.Row(c).Shrink(1).MinWidth(0).MaxWidthPercent(76).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(control)
		})
	})
	return row
}

// prefRowKey is prefRow with its own search target, for a label another row
// on the same or another page also uses.
func prefRowKey(c *ui.Context, pal *palette, key, label, hint string, control func()) ui.Element {
	traceSetting("row", key, label)
	row := plainRow(c, pal, label, hint, control)
	revealSetting(c, pal, row, key)
	return row
}

// prefBlock is a setting whose control needs the width of the page (a list,
// a long field, an editor): its name over the control.
func prefBlock(c *ui.Context, pal *palette, key, label, hint string, control func()) ui.Element {
	traceSetting("row", key, label)
	row := formField(c, label, hint, true, control).
		Padding(pal.rowPadV, 0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	revealSetting(c, pal, row, key)
	return row
}

// modeCard is a small picture of the window in a mode, to choose it.
func modeCard(c *ui.Context, pal *palette, ap app.Appearance, mode, label string, sel bool) bool {
	t := c.Theme()
	col := ui.Column(c).Key("mode-" + mode).Gap(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label)
	col.Children(func() {
		frame := ui.Row(c).Size(112, 70).Radius(radL).Clip().BorderWidth(2)
		if sel {
			frame.BorderColor(t.Accent)
		} else if col.Hovered() {
			frame.BorderColor(pal.hairline.Alpha(3))
		} else {
			frame.BorderColor(pal.hairline)
		}
		frame.Children(func() {
			switch mode {
			case "light":
				miniWindow(c, lookFor(ap, false), 108)
			case "dark":
				miniWindow(c, lookFor(ap, true), 108)
			default:
				ui.Row(c).Width(54).Clip().Children(func() { miniWindow(c, lookFor(ap, false), 108) })
				ui.Row(c).Width(54).Clip().Justify(ui.End).Children(func() { miniWindow(c, lookFor(ap, true), 108) })
			}
		})
		txt := ui.Text(c, label).FontSize(12)
		if !sel {
			txt.TextColor(t.TextMuted)
		}
	})
	return col.Clicked()
}

// miniWindow draws a window of the look in w×66: the sidebar's rows on the
// window's ground, and the page on its sheet.
func miniWindow(c *ui.Context, l *look, w float32) {
	p := &l.pal
	ui.Row(c).Size(w, 66).Shrink(0).Background(p.canvas).Padding(4).Gap(4).Children(func() {
		miniSidebar(c, l, ui.Column(c).Width(24))
		miniSheet(c, l, ui.Column(c).Grow(1).Border(0.5, p.hairline))
	})
}

// The window picture's corners are the picture's own: it is drawn at a
// twelfth of the window, so its rows, pills and text lines are pictorial,
// not the page's radii.
const (
	miniRowR  float32 = 2
	miniPillR float32 = 3
	miniLineR float32 = 1.75
)

// miniSidebar is a window picture's sidebar in col: its rows, the chosen
// one lit.
func miniSidebar(c *ui.Context, l *look, col ui.Element) {
	th := l.theme
	col.Padding(4, 2).Gap(4).Children(func() {
		ui.Box(c).Height(4).Radius(miniRowR).Background(th.TextMuted.Alpha(0.55))
		ui.Box(c).Height(6).Radius(miniRowR).Background(l.pal.selected)
		ui.Box(c).Height(4).Radius(miniRowR).Background(th.TextMuted.Alpha(0.35))
		ui.Box(c).Height(4).Radius(miniRowR).Background(th.TextMuted.Alpha(0.35))
	})
}

// miniSheet is a window picture's page in col, on paper: the user's
// message, a reply, and the composer with its accent.
func miniSheet(c *ui.Context, l *look, col ui.Element) {
	p, th := &l.pal, l.theme
	col.Radius(radS).Background(p.content).Border(0.5, th.Border).Padding(4, 4).Gap(4).Children(func() {
		ui.Row(c).Justify(ui.End).Children(func() {
			ui.Box(c).Size(26, 6).Radius(miniPillR).Background(p.userMsg)
		})
		ui.Box(c).Width(34).Height(3.5).Radius(miniLineR).Background(th.Text.Alpha(0.5))
		ui.Box(c).Width(26).Height(3.5).Radius(miniLineR).Background(th.Text.Alpha(0.3))
		ui.Spacer(c)
		ui.Row(c).Height(10).Radius(radS).Border(0.5, th.Border).Background(p.content).Justify(ui.End).AlignItems(ui.Center).Padding(0, 2).Children(func() {
			ui.Box(c).Size(6, 6).Radius(miniPillR).Background(th.Accent)
		})
	})
}

// swatch is a round color to choose, ringed when chosen.
func swatch(c *ui.Context, pal *palette, key, name string, col ui.Color, sel bool) bool {
	// design-value: 圆形色块: 半径是边长的一半
	ring := ui.Row(c).Key(key).Size(26, 26).Radius(13).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(name).Tooltip(name).BorderWidth(2)
	if sel {
		ring.BorderColor(col)
	} else if ring.Hovered() {
		ring.BorderColor(pal.hairline)
	} else {
		ring.BorderColor(ui.Transparent)
	}
	ring.Children(func() {
		// design-value: 圆点: 半径是边长的一半
		ui.Box(c).Size(18, 18).Radius(9).Background(col)
	})
	return ring.Clicked()
}

// customAccent is the swatch of the user's own accent: a click opens a
// color picker under it. The window shows the color while it is picked
// and saves it when the picker closes.
func (s *Shell) customAccent(c *ui.Context, pal *palette, ap app.Appearance) {
	t := c.Theme()
	cur, custom := parseHex(ap.Accent)
	if custom && isInstitution(ap.Accent) {
		custom = false
	}
	if !custom {
		cur = s.prefs.custom
	}
	// design-value: 胶囊: 半径是高度的一半
	ring := ui.Row(c).Key("accent-custom").Height(26).Padding(0, 8, 0, 4).Gap(4).AlignItems(ui.Center).Radius(13).Cursor(ui.CursorPointer).Focusable().Label(tx("自定义主题色")).BorderWidth(1)
	switch {
	case custom:
		ring.BorderColor(cur).Background(pal.selected)
	case ring.Hovered() || s.prefs.picking:
		ring.BorderColor(pal.hairline).Background(pal.hover)
	default:
		ring.BorderColor(pal.hairline)
	}
	ring.Children(func() {
		// design-value: 圆点: 半径是边长的一半
		dotc := ui.Row(c).Size(18, 18).Radius(9).AlignItems(ui.Center).Justify(ui.Center)
		if cur == (ui.Color{}) {
			dotc.Border(1, t.TextMuted).Children(func() { ui.Icon(c, icPlus).Size(11, 11).TextColor(t.TextMuted) })
		} else {
			dotc.Background(cur).Children(func() {})
		}
		ui.Text(c, tx("自定义")).FontSize(12.5)
	})
	if ring.Clicked() {
		s.prefs.picking = !s.prefs.picking
		if s.prefs.custom == (ui.Color{}) {
			s.prefs.custom = ui.Hex(defaultInstitution)
			if custom {
				s.prefs.custom = cur
			}
		}
		// The bar starts where the color in hand is, and the field says it.
		s.prefs.hue, s.prefs.hex = hueOf(s.prefs.custom), hexOf(s.prefs.custom)
	}
	// The picker opens in the card, under the swatches (主题色's row),
	// not over the page: as a popover it covered the card's edge or the
	// next section's title wherever it stood.
	if !s.prefs.picking && s.prefs.picked {
		s.prefs.picked = false
		s.saveSettings(s.settings)
	}
}

// isInstitution reports whether a color is one of the preset institution
// colors.
func isInstitution(hex string) bool {
	for _, in := range institutions {
		if strings.EqualFold(in.hex, hex) {
			return true
		}
	}
	return false
}

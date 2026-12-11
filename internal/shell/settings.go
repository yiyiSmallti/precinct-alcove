package shell

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// The settings page: 外观, 模型, Agent (agents + runtimes), 通用 (permissions,
// updates, background, plugins, assistant identity & advanced/diagnostics),
// and 设备.

const (
	sysMono    = "默认等宽字体"
	tabLook    = 0
	tabModel   = 1
	tabAgents  = 2
	tabOther   = 3
	tabDevices = 4
	tabUsage   = 5

	// Legacy tab aliases kept for menu/command/test entry points after
	// consolidating 8 tabs into 5.
	tabRuntimes = tabAgents
	tabPlugins  = tabOther
	tabSoul     = tabOther
)

// prefsState is the settings page's own state.
type prefsState struct {
	tab        int
	open       map[string]bool // collapsible section open overrides, by key
	monos      []string        // monospaced font families, once listed
	listing    bool
	codePick   string // the code font field's text
	codeSet    string // what the field was last filled from
	custom     ui.Color
	picking    bool // the custom accent's picker is open
	picked     bool // and a color was picked, not saved yet
	soulDraft  string
	soulPreset string // 从预设开始's pick
	soulLoaded string
	soulSaving bool
	soulErr    string
	soulSaved  bool
	proxyDraft appProxyDraft
}

var zooms = []struct {
	label string
	z     float32
}{{"小", 0.9}, {"标准", 1}, {"大", 1.1}, {"特大", 1.25}}

func (s *Shell) settingsTabs() []struct{ label, about string } {
	return []struct{ label, about string }{
		{"外观", ""},
		{"模型", ""},
		{"Agent", ""},
		{"通用", ""},
		{"设备", ""},
		{"用量", "在这台设备上，任务跑过的 token，按天、按工作区看。"},
	}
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
	topBar(c, pal, func() {
		ui.Icon(c, icGear).Size(15, 15).TextColor(c.Theme().TextMuted)
		ui.Text(c, "设置").FontSize(14).Bold().Shrink(0)
		ui.Spacer(c)
		// The tabs as one segmented control: a track, the chosen one raised
		// on it.
		wellLook(pal, ui.Row(c)).Padding(3).Gap(2).Children(func() {
			for i, tab := range tabs {
				if tabButton(c, pal, tab.label, s.prefs.tab == i) {
					s.prefs.tab = i
				}
			}
		})
		ui.Spacer(c)
		ui.Box(c).Width(60)
	})
	tab := tabs[min(max(s.prefs.tab, 0), len(tabs)-1)]
	pageColumn(c, pal, tab.label, tab.about, func() {
		switch s.prefs.tab {
		case tabLook:
			s.appearanceSettings(c, pal)
		case tabModel:
			s.modelSettings(c, pal)
		case tabAgents:
			s.agentsAndRuntimesSettings(c, pal)
		case tabDevices:
			s.devicesSettings(c, pal)
		case tabUsage:
			s.usageSettings(c, pal)
		default:
			s.otherSettings(c, pal)
		}
	})
}

// tabButton is one segment of a segmented control: raised on the track
// when chosen. It reports a click.
func tabButton(c *ui.Context, pal *palette, label string, sel bool) bool {
	t := c.Theme()
	r := ui.Row(c).Key("tab:"+label).Height(26).Padding(0, 14).AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	switch {
	case sel:
		r.Background(pal.content).Shadow(0, 1, 3, 0, pal.shadow.Alpha(2.5)).Shadow(0, 0, 0, 0.5, pal.shadow.Alpha(2))
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		txt := ui.Text(c, label).FontSize(12.5)
		if sel {
			txt.FontWeight(600)
		} else {
			txt.TextColor(t.TextMuted)
		}
	})
	return r.Clicked()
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

	settingsGroup(c, pal, "主题", func() {
		prefRow(c, pal, "模式", "", func() {
			ui.Row(c).Gap(12).Children(func() {
				for _, m := range []struct{ id, label string }{{"", "跟随系统"}, {"light", "浅色"}, {"dark", "深色"}} {
					if modeCard(c, pal, ap, m.id, m.label, ap.Mode == m.id) {
						ap.Mode = m.id
						s.setAppearance(ap)
					}
				}
			})
		})
		prefRow(c, pal, "主题色", "", func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Grow(1).MinWidth(0).Children(func() {
				cur := institutionHex(ap)
				for i, in := range institutions {
					d := derive(in.hex)
					col := d.light
					if t.Dark {
						col = d.dark
					}
					if swatch(c, pal, "accent-"+in.hex, in.name, col, cur == in.hex) {
						// 石青 is the default, stored as "".
						ap.Accent = in.hex
						if i == 0 {
							ap.Accent = ""
						}
						s.setAppearance(ap)
					}
				}
				ui.Box(c).Size(1, 18).Background(pal.hairline).Margin(0, 2)
				s.customAccent(c, pal, ap)
			})
		})
	})

	settingsGroup(c, pal, "显示", func() {
		prefRow(c, pal, "界面大小", "", func() {
			cur := 1
			for i, z := range zooms {
				if ap.Zoom == z.z || ap.Zoom == 0 && z.z == 1 {
					cur = i
				}
			}
			labels := make([]string, len(zooms))
			for i, z := range zooms {
				labels[i] = z.label
			}
			if ui.Segmented(c, &cur, labels...).Label("界面大小").Changed() {
				ap.Zoom = zooms[cur].z
				if ap.Zoom == 1 {
					ap.Zoom = 0
				}
				s.setAppearance(ap)
			}
		})
	})

	effortLabel := effortStyles[0].name
	for _, st := range effortStyles {
		if st.id == effortStyleOf(ap) {
			effortLabel = st.name
		}
	}
	lookSummary := orDefault(ap.CodeFont, sysMono) + " · 思考强度：" + effortLabel
	s.collapsibleGroup(c, pal, "look:more", "字体与动效", lookSummary, false, func() {
		prefRow(c, pal, "代码字体", "", func() {
			if ap.CodeFont != s.prefs.codeSet || s.prefs.codePick == "" {
				s.prefs.codeSet, s.prefs.codePick = ap.CodeFont, orDefault(ap.CodeFont, sysMono)
			}
			if fontField(c, &s.prefs.codePick, s.prefs.monos, "代码字体") {
				ap.CodeFont = fromDefault(s.prefs.codePick, sysMono)
				s.prefs.codeSet = ap.CodeFont
				s.setAppearance(ap)
			}
		})
		prefRow(c, pal, "预览", "", func() {
			well(c, pal).Gap(6).Padding(12, 14).Grow(1).Children(func() {
				ui.Text(c, "汇总好了：第三季度收入 41.2 万，比上季度多 8%。")
				ui.Text(c, "pandoc report/Q3.md -o ~/Desktop/Q3.docx").FontSize(12).Font(pal.mono).TextColor(t.TextMuted)
			})
		})
		ui.Column(c).Padding(14, 16).Gap(12).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, "思考强度样式").FontSize(13)
			ui.Row(c).Gap(12).Wrap().Children(func() {
				cur := effortStyleOf(ap)
				for _, st := range effortStyles {
					if effortStyleCard(c, pal, st, cur == st.id) && cur != st.id {
						ap.EffortStyle = st.id
						s.setAppearance(ap)
					}
				}
			})
		})
	})

	if ap != (app.Appearance{}) {
		ui.Row(c).Children(func() {
			if button(c, btnSecondary, "恢复默认外观").Clicked() {
				s.prefs.custom = ui.Color{}
				s.setAppearance(app.Appearance{})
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
			ui.Text(c, "正在读取系统字体…").FontSize(12.5).TextColor(c.Theme().TextMuted)
		})
		return false
	}
	return ui.Select(c, pick, options).Label(label).Width(260).Changed()
}

// settingsGroup is a titled box of setting rows, divided by hairlines.
func settingsGroup(c *ui.Context, pal *palette, title string, rows func()) {
	ui.Column(c).Gap(8).Children(func() {
		if title != "" {
			ui.Text(c, title).FontSize(13).Bold().Padding(0, 2)
		}
		// The rows' bottom hairlines would double the box's own at the
		// end: the last one is pushed under the clipped edge.
		cardBox(c, pal, cardPlain).Clip().Children(func() {
			ui.Column(c).Margin(0, 0, -1, 0).Children(rows)
		})
	})
}

// collapsibleGroup is a setting card that stays collapsed into a single
// summary row until clicked, keeping low-frequency options out of the way.
func (s *Shell) collapsibleGroup(c *ui.Context, pal *palette, key, title, summary string, defOpen bool, rows func()) {
	open := s.isSectionOpen(key, defOpen)
	cardBox(c, pal, cardPlain).Key("foldcard:" + key).Clip().Children(func() {
		head := ui.Row(c).Key("fold:"+key).Padding(12, 16).Gap(10).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(title)
		if head.Hovered() {
			head.Background(pal.hover)
		}
		if open {
			head.BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		}
		head.Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(600).Shrink(0)
			ui.Spacer(c)
			if !open && summary != "" {
				ui.Text(c, summary).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
			}
			arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle).Shrink(0)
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
			ui.Column(c).Margin(0, 0, -1, 0).Children(rows)
		}
	})
}

// prefRow is one setting: a label and a hint on the left, the control on
// the right.
func prefRow(c *ui.Context, pal *palette, label, hint string, control func()) {
	t := c.Theme()
	ui.Row(c).Padding(14, 16).Gap(24).AlignItems(ui.Start).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Width(180).Shrink(0).Gap(3).Padding(4, 0, 0).Children(func() {
			ui.Text(c, label).FontSize(13)
			if hint != "" {
				ui.Text(c, hint).FontSize(11.5).TextColor(t.TextMuted)
			}
		})
		ui.Row(c).Grow(1).MinWidth(0).Children(control)
	})
}

// modeCard is a small picture of the window in a mode, to choose it.
func modeCard(c *ui.Context, pal *palette, ap app.Appearance, mode, label string, sel bool) bool {
	t := c.Theme()
	col := ui.Column(c).Key("mode-" + mode).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label)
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

// miniSidebar is a window picture's sidebar in col: its rows, the chosen
// one lit.
func miniSidebar(c *ui.Context, l *look, col ui.Element) {
	th := l.theme
	col.Padding(6, 3).Gap(4).Children(func() {
		ui.Box(c).Height(4).Radius(2).Background(th.TextMuted.Alpha(0.55))
		ui.Box(c).Height(6).Radius(2).Background(l.pal.selected)
		ui.Box(c).Height(4).Radius(2).Background(th.TextMuted.Alpha(0.35))
		ui.Box(c).Height(4).Radius(2).Background(th.TextMuted.Alpha(0.35))
	})
}

// miniSheet is a window picture's page in col, on paper: the user's
// message, a reply, and the composer with its accent.
func miniSheet(c *ui.Context, l *look, col ui.Element) {
	p, th := &l.pal, l.theme
	col.Radius(radS).Background(p.content).Border(0.5, th.Border).Padding(6, 5).Gap(4).Children(func() {
		ui.Row(c).Justify(ui.End).Children(func() {
			ui.Box(c).Size(26, 6).Radius(3).Background(p.userMsg)
		})
		ui.Box(c).Width(34).Height(3.5).Radius(1.75).Background(th.Text.Alpha(0.5))
		ui.Box(c).Width(26).Height(3.5).Radius(1.75).Background(th.Text.Alpha(0.3))
		ui.Spacer(c)
		ui.Row(c).Height(10).Radius(radS).Border(0.5, th.Border).Background(p.content).Justify(ui.End).AlignItems(ui.Center).Padding(0, 2).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(th.Accent)
		})
	})
}

// swatch is a round color to choose, ringed when chosen.
func swatch(c *ui.Context, pal *palette, key, name string, col ui.Color, sel bool) bool {
	ring := ui.Row(c).Key(key).Size(26, 26).Radius(13).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(name).Tooltip(name).BorderWidth(2)
	if sel {
		ring.BorderColor(col)
	} else if ring.Hovered() {
		ring.BorderColor(pal.hairline)
	} else {
		ring.BorderColor(ui.Transparent)
	}
	ring.Children(func() {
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
	ring := ui.Row(c).Key("accent-custom").Height(26).Padding(0, 10, 0, 4).Gap(6).AlignItems(ui.Center).Radius(13).Cursor(ui.CursorPointer).Focusable().Label("自定义主题色").BorderWidth(1)
	switch {
	case custom:
		ring.BorderColor(cur).Background(pal.selected)
	case ring.Hovered() || s.prefs.picking:
		ring.BorderColor(pal.hairline).Background(pal.hover)
	default:
		ring.BorderColor(pal.hairline)
	}
	ring.Children(func() {
		dotc := ui.Row(c).Size(18, 18).Radius(9).AlignItems(ui.Center).Justify(ui.Center)
		if cur == (ui.Color{}) {
			dotc.Border(1, t.TextMuted).Children(func() { ui.Icon(c, icPlus).Size(11, 11).TextColor(t.TextMuted) })
		} else {
			dotc.Background(cur).Children(func() {})
		}
		ui.Text(c, "自定义").FontSize(12.5)
	})
	if ring.Clicked() {
		s.prefs.picking = !s.prefs.picking
		if s.prefs.custom == (ui.Color{}) {
			s.prefs.custom = ui.Hex(defaultInstitution)
			if custom {
				s.prefs.custom = cur
			}
		}
	}
	ui.Popover(c, ring, &s.prefs.picking, func() {
		ui.Column(c).Width(288).Padding(14).Children(func() {
			if ui.ColorPicker(c, &s.prefs.custom).Changed() {
				col := s.prefs.custom
				col.A = 255
				s.settings.Appearance.Accent = hexOf(col)
				s.prefs.picked = true
			}
		})
	})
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

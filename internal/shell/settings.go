package shell

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// The settings page: 外观 (the window's look), 模型 (credentials and the
// model), 运行时 (the running runtimes), 插件 (the installed plugins and
// the install card), 通用 (最近会话's folder, updates and diagnostics), the
// agent's soul and 设备.

const (
	sysMono     = "默认等宽字体"
	tabLook     = 0
	tabModel    = 1
	tabRuntimes = 2
	tabAgents   = 3
	tabPlugins  = 4
	tabOther    = 5
	tabSoul     = 6
	tabDevices  = 7
)

// prefsState is the settings page's own state.
type prefsState struct {
	tab        int
	monos      []string // monospaced font families, once listed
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
	name := s.agentName()
	return []struct{ label, about string }{
		{"外观", "模式、机构色、代码字体、界面大小，以及思考强度控件的样式。"},
		{"模型", "模型服务与密钥、任务用的模型，以及上下文压缩。"},
		{"运行时", "默认运行时、已安装的运行时，以及正在运行的进程。"},
		{"Agent", "这台电脑上装的编程 Agent：检测、一键安装与卸载。装好的 Agent 可以开会话，也可以在任务做到一半时接手。"},
		{"插件", "已安装的插件：打开、重新启动或卸载，也可以从文件安装。在插件市场点安装或更新后，也在这里确认。"},
		{"通用", "默认文件夹、更新与诊断。"},
		{name, name + " 的名字与说话气质（SOUL.md），在所有运行时之间共用。"},
		{"设备", "多设备端到端加密、直连与中继、身份认证绑定，以及跨设备远程控制。"},
	}
}

func (s *Shell) settingsView(c *ui.Context, pal *palette) {
	tabs := s.settingsTabs()
	topBar(c, pal, func() {
		ui.Icon(c, icGear).Size(15, 15).TextColor(c.Theme().TextMuted)
		ui.Text(c, "设置").FontSize(14).Bold().Shrink(0)
		ui.Spacer(c)
		// The tabs as one segmented control: a track, the chosen one raised
		// on it.
		ui.Row(c).Padding(3).Gap(2).Radius(10).Background(pal.code).Border(1, pal.hairline).Children(func() {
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
		case tabRuntimes:
			s.runtimeSettings(c, pal)
		case tabAgents:
			s.agentSettings(c, pal)
		case tabPlugins:
			s.pluginSettings(c, pal)
		case tabSoul:
			s.soulSettings(c, pal)
		case tabDevices:
			s.devicesSettings(c, pal)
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
		prefRow(c, pal, "模式", "窗口底和侧栏用系统材质：Mac 是液态玻璃，Windows 是云母。模式和系统不同时改用石色底。", func() {
			ui.Row(c).Gap(12).Children(func() {
				for _, m := range []struct{ id, label string }{{"", "跟随系统"}, {"light", "浅色"}, {"dark", "深色"}} {
					if modeCard(c, pal, ap, m.id, m.label, ap.Mode == m.id) {
						ap.Mode = m.id
						s.setAppearance(ap)
					}
				}
			})
		})
		prefRow(c, pal, "机构色", "主按钮、运行中的状态和链接用这个颜色。浅色和深色下各自调到在纸面上看得清的深浅。", func() {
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

	settingsGroup(c, pal, "文字", func() {
		prefRow(c, pal, "代码字体", "工具调用的命令、参数和输出。", func() {
			if ap.CodeFont != s.prefs.codeSet || s.prefs.codePick == "" {
				s.prefs.codeSet, s.prefs.codePick = ap.CodeFont, orDefault(ap.CodeFont, sysMono)
			}
			if fontField(c, &s.prefs.codePick, s.prefs.monos, "代码字体") {
				ap.CodeFont = fromDefault(s.prefs.codePick, sysMono)
				s.prefs.codeSet = ap.CodeFont
				s.setAppearance(ap)
			}
		})
		prefRow(c, pal, "界面大小", "整个窗口的文字和间距一起缩放。", func() {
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
		prefRow(c, pal, "预览", "", func() {
			ui.Column(c).Gap(6).Padding(12, 14).Radius(8).Background(pal.code).Grow(1).Children(func() {
				ui.Text(c, "汇总好了：第三季度收入 41.2 万，比上季度多 8%。")
				ui.Text(c, "pandoc report/Q3.md -o ~/Desktop/Q3.docx").FontSize(12).Font(pal.mono).TextColor(t.TextMuted)
			})
		})
	})

	settingsGroup(c, pal, "思考强度", func() {
		// The looks side by side and at work, wider than a row's control
		// leaves room for.
		ui.Column(c).Padding(14, 16).Gap(12).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Column(c).Gap(3).Children(func() {
				ui.Text(c, "样式").FontSize(13)
				ui.Text(c, "点开输入框上的模型按钮后，调思考强度用的控件。档位越高粒子越多、动得越快；系统打开「减少动态效果」时粒子静止。").FontSize(11.5).TextColor(t.TextMuted)
			})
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
			if flatButton(c, "恢复默认外观").Clicked() {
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
		ui.Column(c).Radius(12).Border(1, pal.hairline).Background(pal.content).Clip().Children(func() {
			ui.Column(c).Margin(0, 0, -1, 0).Children(rows)
		})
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
		frame := ui.Row(c).Size(112, 70).Radius(8).Clip().BorderWidth(2)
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
	col.Radius(4).Background(p.content).Shadow(0, 1, 3, 0, p.shadow.Alpha(2)).Padding(6, 5).Gap(4).Children(func() {
		ui.Row(c).Justify(ui.End).Children(func() {
			ui.Box(c).Size(26, 6).Radius(3).Background(p.userMsg)
		})
		ui.Box(c).Width(34).Height(3.5).Radius(1.75).Background(th.Text.Alpha(0.5))
		ui.Box(c).Width(26).Height(3.5).Radius(1.75).Background(th.Text.Alpha(0.3))
		ui.Spacer(c)
		ui.Row(c).Height(10).Radius(4).Border(0.5, th.Border).Background(p.content).Justify(ui.End).AlignItems(ui.Center).Padding(0, 2).Children(func() {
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
	ring := ui.Row(c).Key("accent-custom").Height(26).Padding(0, 10, 0, 4).Gap(6).AlignItems(ui.Center).Radius(13).Cursor(ui.CursorPointer).Focusable().Label("自定义机构色").BorderWidth(1)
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

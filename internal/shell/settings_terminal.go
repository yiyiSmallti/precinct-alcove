package shell

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The groups of the 终端 page, for where an error shows (terminalDraft.at).
const (
	termLook = iota
	termText
	termCursor
	termMouse
	termShell
)

// terminalForm is a frame of the 终端 page: what its rows need to show a
// preference and to change it.
type terminalForm struct {
	s   *Shell
	c   *ui.Context
	pal *palette
	d   *terminalDraft
	p   termconfig.Config // what shows: never changed in place
	at  int
}

// terminalPageSettings draws the 终端 page. Its preferences are this
// computer's (terminal.json), whichever computer the window shows; what only
// terminals started here take is left out while it shows another.
func (s *Shell) terminalPageSettings(c *ui.Context, pal *palette) {
	t := s.termPrefs()
	if t.err != "" {
		errorNote(c, t.err)
		return
	}
	if t.draft == nil {
		t.draft = newTerminalDraft()
	}
	s.listFonts()
	f := &terminalForm{s: s, c: c, pal: pal, d: t.draft, p: t.active}
	if f.d.imported {
		f.p = f.d.p
		f.importBar()
	}
	f.group(termLook, tx("配色"), f.look)
	f.group(termText, tx("文字与间距"), f.text)
	f.group(termCursor, tx("光标"), f.cursor)
	f.group(termMouse, tx("鼠标与剪贴板"), f.mouse)
	f.group(termShell, tx("终端会话"), f.shell)
	s.quickSettings(c, pal)
}

func (f *terminalForm) group(at int, title string, rows func()) {
	f.at = at
	settingsGroup(f.c, f.pal, title, rows)
	if f.d.err != "" && f.d.at == at {
		errorNote(f.c, f.d.err)
	}
}

// set changes a preference and saves it, or keeps it with an import that
// waits to be taken. It reports whether it did.
func (f *terminalForm) set(change func(*termconfig.Config)) bool {
	p := f.p.Clone()
	change(&p)
	f.d.err, f.d.at = "", f.at
	err := p.Validate()
	if err == nil && !f.d.imported {
		err = f.s.saveTerminalPrefs(p)
	}
	if err != nil {
		f.d.err = tx(describe(err))
		return false
	}
	if f.d.imported {
		f.d.p = p
	}
	f.p = p
	return true
}

// importBar offers to take what was imported, which the page shows already.
func (f *terminalForm) importBar() {
	s, c, d := f.s, f.c, f.d
	ui.Column(c).Padding(12, 16).Gap(8).Radius(radL).Background(f.pal.waitFill).Border(1, f.pal.waitEdge).Children(func() {
		ui.Text(c, fmt.Sprintf(tx("已读取 %s 的设置，检查下面的内容后再应用。"), d.source)).FontSize(13)
		ui.Row(c).Gap(8).Children(func() {
			if button(c, btnPrimary, tx("应用导入的设置")).Clicked() {
				p := d.p
				p.Commands = s.termPrefs().active.Commands
				_, _, err := terminalBases(p)
				if err == nil {
					err = checkShell(p.Shell)
				}
				if err == nil {
					err = s.saveTerminalPrefs(p)
				}
				if err != nil {
					d.err, d.at = tx(describe(err)), termLook
				} else {
					s.terminalPrefs.draft = nil
				}
			}
			if button(c, btnGhost, tx("放弃导入")).Clicked() {
				s.terminalPrefs.draft = nil
			}
		})
	})
}

// field is a text field of value. What is typed counts once the field is
// left or Enter is pressed; take refuses what is wrong.
func (f *terminalForm) field(key, label, value string, width float32, take func(string) error) ui.Element {
	d := f.d
	text, typing := d.text[key]
	if !typing {
		text = value
	}
	draw := func(c *ui.Context) ui.Element {
		if bad, ok := d.bad[key]; ok && bad == text {
			return badTextField(c, f.pal, &text, btnM)
		}
		return textField(c, f.pal, &text, btnM, true)
	}
	in := draw(f.c.Key("term-field:" + key)).Width(width).Label(label)
	if in.Changed() {
		typing = true
		d.text[key] = text
	}
	if !typing || in.Focused() && !in.Submitted() {
		return in
	}
	if text == value {
		delete(d.text, key)
		delete(d.bad, key)
	} else if bad, tried := d.bad[key]; !tried || bad != text {
		if err := take(strings.TrimSpace(text)); err != nil {
			d.bad[key] = text
			d.err, d.at = tx(describe(err)), f.at
		} else {
			delete(d.text, key)
			delete(d.bad, key)
		}
	}
	return in
}

// number is a row with a field of a number.
func (f *terminalForm) number(key, label, hint string, value float64, set func(*termconfig.Config, float64)) {
	prefRow(f.c, f.pal, label, hint, func() {
		f.field(key, label, strconv.FormatFloat(value, 'f', -1, 32), 108, func(text string) error {
			n, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return errors.New(tx("请输入数字"))
			}
			if !f.set(func(p *termconfig.Config) { set(p, n) }) {
				return errors.New(f.d.err)
			}
			return nil
		})
	})
}

func (f *terminalForm) toggle(label, hint string, value bool, set func(*termconfig.Config, bool)) {
	prefRow(f.c, f.pal, label, hint, func() {
		on := value
		if toggle(f.c, &on).Label(fmt.Sprintf(tx("切换%s"), label)).Changed() {
			f.set(func(p *termconfig.Config) { set(p, on) })
		}
	})
}

// slide is a row with a slider from lo to hi, value written beside it by show.
func (f *terminalForm) slide(label, hint string, value, lo, hi, step float32, show func(float32) string, set func(*termconfig.Config, float32)) {
	c := f.c
	prefRow(c, f.pal, label, hint, func() {
		v := float64(value)
		ui.Row(c).Gap(12).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
			if ui.Slider(c, &v, float64(lo), float64(hi)).Step(float64(step)).Width(220).Label(label).Changed() {
				n := float32(math.Round(v/float64(step)) * float64(step))
				f.set(func(p *termconfig.Config) { set(p, min(hi, max(lo, n))) })
			}
			// One width for every reading, so that the slider stays under the pointer.
			ui.Text(c, show(value)).FontSize(12).Font(f.pal.mono).TextColor(c.Theme().TextMuted).MinWidth(56).TextAlign(ui.End).Shrink(0)
		})
	})
}

func percent(v float32) string { return fmt.Sprintf("%.0f%%", v*100) }

func times(v float32) string {
	return fmt.Sprintf(tx("%s 倍"), strconv.FormatFloat(float64(v), 'f', -1, 32))
}

func (f *terminalForm) look() {
	s, c, pal, d, p := f.s, f.c, f.pal, f.d, f.p
	t := &s.terminalPrefs
	if t.names == nil {
		t.names = vterm.GhosttyThemes()
	}
	prefRow(c, pal, tx("终端主题"), tx("输入名称筛选主题"), func() {
		choices := append(append([]string{tx("跟随外观")}, t.names...), slices.Sorted(maps.Keys(p.Themes))...)
		selected := orDefault(p.Theme, choices[0])
		if ui.Combobox(c, &selected, choices).Label(tx("终端主题库")).Width(240).Changed() {
			f.set(func(p *termconfig.Config) { p.Theme = fromDefault(selected, choices[0]) })
			p = f.p
		}
	})
	if d.light == nil || d.base != p.Theme {
		var err error
		if d.light, d.dark, err = terminalBases(p); err != nil {
			d.err, d.at = tx(err.Error()), termLook
		}
		d.base = p.Theme
	}
	base := d.light
	if s.lastDark {
		base = d.dark
	}
	preview := fadeCursor(applyTermColors(base, p.Colors), p.CursorOpacity)
	prefRow(c, pal, tx("配色预览"), "", func() {
		ui.Column(c).Background(preview.Background).Padding(12).Radius(radL).Gap(8).Children(func() {
			ui.Row(c).Children(func() {
				ui.Text(c, "$ git status ").Font(orDefault(p.Font, pal.mono)).FontWeight(p.Weight).TextColor(preview.Foreground)
				cursor := preview.Cursor
				if cursor == (ui.Color{}) {
					cursor = preview.Foreground
				}
				ui.Box(c).Size(8, 16).Background(cursor)
			})
			ui.Row(c).Gap(2).Children(func() {
				for _, color := range preview.Palette {
					ui.Box(c).Size(12, 16).Background(color)
				}
			})
		})
	})
	prefRow(c, pal, tx("逐色覆盖"), tx("留空使用主题原色"), func() {
		labels := termColorLabels()
		for i, key := range termColorKeys {
			if p.Colors[key] != "" {
				labels[i] += " ·"
			}
		}
		selected := labels[d.color]
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if ui.Select(c, &selected, labels).Label(tx("终端颜色")).Width(132).Changed() {
				d.color = slices.Index(labels, selected)
			}
			key := termColorKeys[d.color]
			ph := tx("自动")
			if col := *termColors(base)[d.color]; col != (ui.Color{}) {
				ph = hexOf(col)
			}
			f.field("color:"+key, tx("覆盖颜色"), p.Colors[key], 96, func(text string) error {
				if !f.set(func(p *termconfig.Config) {
					if text == "" {
						delete(p.Colors, key)
					} else {
						p.Colors[key] = text
					}
				}) {
					return errors.New(d.err)
				}
				return nil
			}).Placeholder(ph)
			if p.Colors[key] != "" && iconButton(c, pal, icClose, tx("还原该颜色"), false).Clicked() {
				delete(d.text, "color:"+key)
				f.set(func(p *termconfig.Config) { delete(p.Colors, key) })
			}
		})
	})
	if t.pick != nil {
		prefRow(c, pal, tx("导入配置或主题"), tx("只读取选中的文件，确认后才生效"), func() {
			ui.Row(c).Gap(8).Children(func() {
				ui.Select(c, &d.source, []string{"Ghostty", "Kitty", "Warp"}).Label(tx("导入来源")).Width(120)
				if button(c, btnSecondary, tx("选择文件…")).Clicked() {
					s.pickTermConfig(d)
				}
			})
		})
	}
}

func (f *terminalForm) text() {
	s, c, pal, p := f.s, f.c, f.pal, f.p
	prefRow(c, pal, tx("终端字体"), tx("默认沿用代码字体"), func() {
		if len(s.prefs.monos) > 0 {
			s.prefs.monos[0] = tx(sysMono)
		}
		selected := orDefault(p.Font, tx(sysMono))
		if s.prefs.monos != nil && ui.Combobox(c, &selected, s.prefs.monos).Width(240).Label(tx("终端字体")).Changed() {
			f.set(func(p *termconfig.Config) { p.Font = fromDefault(selected, tx(sysMono)) })
		}
	})
	f.number("size", tx("终端字号"), tx("6 至 96"), float64(p.Size), func(p *termconfig.Config, n float64) { p.Size = float32(n) })
	prefRow(c, pal, tx("字重"), tx("粗体会在此基础上再加粗；字体没有的粗细会用最接近的"), func() {
		var labels []string
		for w := 100; w <= 900; w += 100 {
			label := strconv.Itoa(w)
			if w == 400 {
				label += tx("（默认）")
			}
			labels = append(labels, label)
		}
		selected := labels[min(max(p.Weight/100, 1), 9)-1]
		if ui.Select(c, &selected, labels).Label(tx("终端字重")).Width(132).Changed() {
			f.set(func(p *termconfig.Config) { p.Weight = 100 * (1 + slices.Index(labels, selected)) })
		}
	})
	f.toggle(tx("连字"), tx("把 => 和 != 这类组合画成一个符号，需要字体支持"), p.Ligatures, func(p *termconfig.Config, on bool) { p.Ligatures = on })
	f.number("height", tx("行高"), tx("1 至 3 倍"), float64(p.Height), func(p *termconfig.Config, n float64) { p.Height = float32(n) })
	f.number("padx", tx("左右内边距"), tx("0 至 64，新打开的终端生效"), float64(p.PadX), func(p *termconfig.Config, n float64) { p.PadX = float32(n) })
	f.number("pady", tx("上下内边距"), tx("0 至 64，新打开的终端生效"), float64(p.PadY), func(p *termconfig.Config, n float64) { p.PadY = float32(n) })
	f.slide(tx("最低对比度"), tx("文字和背景太接近时，自动调深或调浅文字"), p.Contrast, 1, 21, 0.5, func(v float32) string {
		if v <= 1 {
			return tx("不调整")
		}
		return strconv.FormatFloat(float64(v), 'f', -1, 32) + ":1"
	}, func(p *termconfig.Config, v float32) { p.Contrast = v })
	f.slide(tx("非活动分屏不透明度"), tx("分屏时，让没在用的终端变淡"), p.InactiveOpacity, 0.1, 1, 0.05, percent, func(p *termconfig.Config, v float32) { p.InactiveOpacity = v })
}

func (f *terminalForm) cursor() {
	c, pal, p := f.c, f.pal, f.p
	prefRow(c, pal, tx("光标形状"), tx("新打开的终端生效"), func() {
		styles := []string{"block", "bar", "underline"}
		i := slices.Index(styles, p.Cursor)
		if segmentPick(c, pal, "term-cursor", tx("光标形状"), &i, tx("方块"), tx("竖线"), tx("下划线")) {
			f.set(func(p *termconfig.Config) { p.Cursor = styles[i] })
		}
	})
	f.toggle(tx("光标闪烁"), tx("新打开的终端生效"), p.Blink, func(p *termconfig.Config, on bool) { p.Blink = on })
	f.slide(tx("光标不透明度"), "", p.CursorOpacity, 0, 1, 0.05, percent, func(p *termconfig.Config, v float32) { p.CursorOpacity = v })
}

func (f *terminalForm) mouse() {
	p := f.p
	f.slide(tx("滚动速度"), tx("鼠标滚轮和触控板都适用"), p.Scroll, 0.25, 5, 0.25, times, func(p *termconfig.Config, v float32) { p.Scroll = v })
	f.toggle(tx("焦点跟随鼠标"), tx("鼠标移到哪个终端，就在哪个终端里输入"), p.HoverFocus, func(p *termconfig.Config, on bool) { p.HoverFocus = on })
	f.toggle(tx("输入时隐藏鼠标"), tx("移动鼠标后恢复显示"), p.HideMouse, func(p *termconfig.Config, on bool) { p.HideMouse = on })
	f.toggle(tx("右键直接粘贴"), tx("开启后右键不再弹出菜单，新打开的终端生效"), p.RightPaste, func(p *termconfig.Config, on bool) { p.RightPaste = on })
	f.toggle(tx("选中即复制"), "", p.Copy, func(p *termconfig.Config, on bool) { p.Copy = on })
	f.toggle(tx("复制时去掉行首空白"), tx("Agent 的输出常整体缩进，复制时去掉各行共有的空格"), p.TrimCopy, func(p *termconfig.Config, on bool) { p.TrimCopy = on })
	f.toggle(tx("允许程序写入剪贴板"), tx("tmux、Neovim 和 SSH 里的程序可以复制内容到这台电脑，新打开的终端生效"), p.ClipboardWrite, func(p *termconfig.Config, on bool) { p.ClipboardWrite = on })
}

// shellHistoryScoped reports whether terminals here can keep a history per
// folder: the shells of macOS and Linux do.
func shellHistoryScoped() bool { return runtime.GOOS != "windows" }

func (f *terminalForm) shell() {
	s, c, pal, p := f.s, f.c, f.pal, f.p
	if !s.elsewhere() {
		prefRow(c, pal, tx("默认 Shell"), tx("仅用于新建的普通终端"), func() {
			if runtime.GOOS == "windows" {
				auto := tx("系统默认")
				choice := orDefault(p.Shell, auto)
				if ui.Select(c, &choice, []string{auto, "PowerShell", "cmd", "Git Bash", "WSL"}).Label(tx("默认 Shell")).Width(220).Changed() {
					f.set(func(p *termconfig.Config) { p.Shell = fromDefault(choice, auto) })
				}
				return
			}
			f.field("shell", tx("默认 Shell"), p.Shell, 240, func(text string) error {
				if err := checkShell(text); err != nil {
					return err
				}
				if !f.set(func(p *termconfig.Config) { p.Shell = text }) {
					return errors.New(f.d.err)
				}
				return nil
			}).Placeholder(tx("登录 Shell 的绝对路径"))
		})
		if shellHistoryScoped() {
			f.toggle(tx("按文件夹分开命令历史"), tx("每个项目和独立副本各记各的历史，用于新建的 zsh、bash 和 fish 终端"), p.ScopeHistory, func(p *termconfig.Config, on bool) { p.ScopeHistory = on })
		}
	}
	f.number("rows", tx("回滚行数"), tx("约 1000 至 50000 行，实际取决于列宽和内容，新打开的终端生效"), float64(p.Rows), func(p *termconfig.Config, n float64) { p.Rows = int(n) })
	if runtime.GOOS == "darwin" {
		prefRow(c, pal, tx("Option 作 Alt"), tx("另一侧的 Option 仍可输入特殊字符，新打开的终端生效"), func() {
			i := 0
			if p.Alt {
				i = 1 + max(0, slices.Index([]string{"", "left", "right"}, p.AltSide))
			}
			if segmentPick(c, pal, "term-option", tx("Option 作 Alt"), &i, tx("关闭"), tx("两侧"), tx("左侧"), tx("右侧")) {
				f.set(func(p *termconfig.Config) { p.Alt, p.AltSide = i > 0, []string{"", "", "left", "right"}[i] })
			}
		})
	}
	if !s.elsewhere() {
		f.toggle(tx("结束终端前询问"), tx("点「结束终端」时，程序还在运行就先确认"), p.ConfirmClose, func(p *termconfig.Config, on bool) { p.ConfirmClose = on })
	}
}

// quickScope names the project a command belongs to.
func (s *Shell) quickScope(project string) string {
	if project == "" {
		return tx("全局")
	}
	if w := s.find(project); w != nil {
		return s.wsName(*w)
	}
	return tx("其他项目")
}

// quickSettings lists the quick commands of every project, to make, change
// and remove them.
func (s *Shell) quickSettings(c *ui.Context, pal *palette) {
	t := s.termPrefs()
	settingsGroup(c, pal, tx("快捷命令"), func() {
		for _, q := range t.active.Commands {
			ui.Row(c).Key("quick:"+q.ID).Padding(12, 16).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, q.Label).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…")
					kind := tx("终端命令")
					if q.Agent != "" {
						kind = termsess.Title(q.Agent)
					}
					line, _, _ := strings.Cut(strings.TrimSpace(q.Text), "\n")
					ui.Text(c, s.quickScope(q.Project)+" · "+kind+" · "+line).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
				})
				if smallButton(c, btnGhost, tx("编辑")).Label(fmt.Sprintf(tx("编辑快捷命令 %s"), q.Label)).Clicked() {
					t.quick = quickEditor(q)
				}
				if smallButton(c, btnGhost, tx("删除")).Label(fmt.Sprintf(tx("删除快捷命令 %s"), q.Label)).Clicked() {
					t.quick = quickEditor(q)
					t.quick.remove = true
				}
			})
		}
		ui.Row(c).Padding(12, 16).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("在终端上方的「快捷命令」里使用")).FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0)
			if button(c, btnSecondary, tx("新建快捷命令")).Clicked() {
				t.quick = quickEditor(termconfig.Command{Enter: true})
			}
		})
	})
	if t.quick != nil {
		s.quickSettingsDialog(c, pal, t)
	}
}

func (s *Shell) quickSettingsDialog(c *ui.Context, pal *palette, t *terminalPreferences) {
	d := t.quick
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("terminal-quick").Width(480).MaxWidthPercent(92).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip().Label(tx("终端快捷命令"))
		ui.Column(c).Padding(20).Gap(12).Children(func() {
			act := tx("保存")
			if d.remove {
				heading(c, fmt.Sprintf(tx("删除「%s」？"), d.q.Label), headingCard)
				act = tx("确认删除")
			} else {
				heading(c, tx("终端快捷命令"), headingCard)
				d.fields(c, pal, func() { s.quickScopePick(c, d) })
			}
			if d.err != "" {
				errorNote(c, d.err)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if button(c, btnGhost, tx("取消")).Clicked() {
					open = false
				}
				if button(c, btnPrimary, act).Clicked() {
					if err := s.storeQuick(d, d.scope, d.q.Project); err != nil {
						d.err = tx(describe(err))
					} else {
						open = false
					}
				}
			})
		})
	})
	if !open {
		t.quick = nil
	}
}

// quickScopePick chooses every project or one of them. Two projects of one
// name are told apart by their folders.
func (s *Shell) quickScopePick(c *ui.Context, d *quickDraft) {
	ids, labels := []string{""}, []string{tx("全局")}
	for _, w := range s.workspaces {
		label := s.wsName(w)
		if slices.Contains(labels, label) {
			label += " · " + w.Dir
		}
		ids, labels = append(ids, w.ID), append(labels, label)
	}
	i := slices.Index(ids, d.scope)
	if i < 0 {
		i, ids, labels = len(ids), append(ids, d.scope), append(labels, s.quickScope(d.scope))
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx("可用范围")).FontSize(13)
		selected := labels[i]
		if ui.Select(c, &selected, labels).Label(tx("可用范围")).Width(240).Changed() {
			d.scope = ids[slices.Index(labels, selected)]
		}
	})
}

// terminalSettingRows indexes what terminalPageSettings draws.
func (s *Shell) terminalSettingRows(add settingIndex) {
	group := func(title, keywords string) { add("", title, title, keywords) }
	group(tx("配色"), "终端 主题 颜色 color theme")
	group(tx("终端主题"), "终端 主题 配色 terminal theme")
	group(tx("配色预览"), "终端 预览 配色 preview")
	group(tx("逐色覆盖"), "终端 颜色 覆盖 配色 color override")
	if s.terminalPrefs.pick != nil {
		group(tx("导入配置或主题"), "终端 导入 配置 主题 Ghostty Kitty Warp import theme")
	}
	group(tx("文字与间距"), "终端 字体 间距 typography spacing")
	group(tx("终端字体"), "终端 字体 font")
	group(tx("终端字号"), "终端 字号 字体大小 font size")
	group(tx("字重"), "终端 字重 粗细 加粗 font weight bold")
	group(tx("连字"), "终端 连字 合字 ligatures")
	group(tx("行高"), "终端 行高 line height")
	group(tx("左右内边距"), "终端 水平 内边距 边距 padding horizontal")
	group(tx("上下内边距"), "终端 垂直 内边距 边距 padding vertical")
	group(tx("最低对比度"), "终端 对比度 看不清 minimum contrast")
	group(tx("非活动分屏不透明度"), "终端 分屏 透明度 变暗 变淡 inactive pane opacity dim")
	group(tx("光标"), "终端 光标 cursor")
	group(tx("光标形状"), "终端 光标 方块 竖线 下划线 cursor style")
	group(tx("光标闪烁"), "终端 光标 闪烁 blink")
	group(tx("光标不透明度"), "终端 光标 透明度 cursor opacity")
	group(tx("鼠标与剪贴板"), "终端 鼠标 剪贴板 mouse clipboard")
	group(tx("滚动速度"), "终端 滚动 滚轮 触控板 scroll speed wheel trackpad")
	group(tx("焦点跟随鼠标"), "终端 焦点 鼠标 悬停 focus follows mouse hover")
	group(tx("输入时隐藏鼠标"), "终端 鼠标 隐藏 打字 hide mouse typing")
	group(tx("右键直接粘贴"), "终端 右键 粘贴 right click paste")
	group(tx("选中即复制"), "终端 复制 选中 copy on select")
	group(tx("复制时去掉行首空白"), "终端 复制 缩进 装饰 copy trim gutter indent")
	group(tx("允许程序写入剪贴板"), "终端 剪贴板 OSC 52 tmux ssh clipboard")
	group(tx("终端会话"), "终端 Shell 会话 session")
	if !s.elsewhere() {
		group(tx("默认 Shell"), "终端 Shell 命令 shell")
		if shellHistoryScoped() {
			group(tx("按文件夹分开命令历史"), "终端 历史 隔离 工作树 worktree shell history") // ui-word: search keyword
		}
	}
	group(tx("回滚行数"), "终端 回滚 行数 scrollback")
	if runtime.GOOS == "darwin" {
		group(tx("Option 作 Alt"), "终端 Option Alt 按键 key")
	}
	if !s.elsewhere() {
		group(tx("结束终端前询问"), "终端 关闭 结束 确认 询问 close confirm running")
	}
	group(tx("快捷命令"), "终端 快捷命令 片段 quick commands snippets")
}

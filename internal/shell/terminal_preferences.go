package shell

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
)

type terminalPreferences struct {
	root     string
	pick     func() ([]string, error)
	loaded   bool
	active   termconfig.Config
	draft    *terminalDraft
	revision int
	err      string
	names    []string
}

type terminalDraft struct {
	p                   termconfig.Config
	size, height, rows  string
	color               int
	source, notice, err string
	base                string
	light, dark         *vterm.Theme
}

// SetTerminalStore shares the resident host's preferences with its window,
// which otherwise has an independent data directory. Called before Load.
func (s *Shell) SetTerminalStore(root string, pick func() ([]string, error)) {
	s.terminalPrefs.root = root
	s.terminalPrefs.pick = pick
}

func (s *Shell) termPrefs() *terminalPreferences {
	t := &s.terminalPrefs
	if !t.loaded {
		t.loaded = true
		t.active = termconfig.Default()
		if t.root == "" && s.App != nil {
			t.root = s.App.Layout.Root
		}
		if t.root != "" {
			var err error
			t.active, err = termconfig.Read(t.root)
			if err != nil {
				t.err = "无法读取终端配置：" + describe(err)
			}
		}
	}
	return t
}

func (s *Shell) saveTerminalPrefs(p termconfig.Config) error {
	t := s.termPrefs()
	if t.err != "" {
		return errors.New(t.err)
	}
	if err := p.Save(t.root); err != nil {
		return err
	}
	t.active = p
	t.revision++
	return nil
}

func newTerminalDraft(p termconfig.Config) *terminalDraft {
	p.Colors = maps.Clone(p.Colors)
	return &terminalDraft{p: p, size: fmt.Sprint(p.Size), height: fmt.Sprint(p.Height), rows: strconv.Itoa(p.Rows), source: "Ghostty"}
}

var termColorFields = []struct{ key, label string }{
	{"foreground", "前景"}, {"background", "背景"}, {"cursor-color", "光标"}, {"cursor-text", "光标文字"},
	{"selection-background", "选区背景"}, {"selection-foreground", "选区文字"},
	{"search-background", "搜索背景"}, {"search-foreground", "搜索文字"}, {"search-selected-background", "当前匹配背景"}, {"search-selected-foreground", "当前匹配文字"},
	{"color0", "黑"}, {"color1", "红"}, {"color2", "绿"}, {"color3", "黄"}, {"color4", "蓝"}, {"color5", "品红"}, {"color6", "青"}, {"color7", "白"},
	{"color8", "亮黑"}, {"color9", "亮红"}, {"color10", "亮绿"}, {"color11", "亮黄"}, {"color12", "亮蓝"}, {"color13", "亮品红"}, {"color14", "亮青"}, {"color15", "亮白"},
}

func termColors(th *vterm.Theme) []*ui.Color {
	fields := []*ui.Color{&th.Foreground, &th.Background, &th.Cursor, &th.CursorText, &th.Selection, &th.SelectionText, &th.Search, &th.SearchText, &th.SearchSelected, &th.SearchSelectedText}
	for i := range th.Palette {
		fields = append(fields, &th.Palette[i])
	}
	return fields
}

func applyTermColors(th *vterm.Theme, colors termconfig.Colors) *vterm.Theme {
	result := *th
	for i, field := range termColors(&result) {
		if hex := termconfig.Hex(colors[termColorFields[i].key]); hex != "" {
			*field = ui.Hex(hex)
		}
	}
	return &result
}

func terminalBases(p termconfig.Config) (*vterm.Theme, *vterm.Theme, error) {
	light, dark := terminalLightTheme(), vterm.DarkTheme()
	if p.Theme == "" {
		return light, dark, nil
	}
	if colors, ok := p.Themes[p.Theme]; ok {
		// A Warp theme may only define part of its palette.
		base := dark
		if col, ok := parseHex(colors["background"]); ok && contrast(col, black) > contrast(col, white) {
			base = light
		}
		th := applyTermColors(base, colors)
		return th, th, nil
	}
	names := [2]string{p.Theme, p.Theme}
	if strings.Contains(p.Theme, ":") {
		for _, part := range strings.Split(p.Theme, ",") {
			key, value, _ := strings.Cut(strings.TrimSpace(part), ":")
			if key == "light" {
				names[0] = strings.Trim(strings.TrimSpace(value), "\"")
			}
			if key == "dark" {
				names[1] = strings.Trim(strings.TrimSpace(value), "\"")
			}
		}
	}
	for i, name := range names {
		if name == "" || strings.ContainsAny(name, "/\\") {
			return light, dark, errors.New("请选择主题库中的主题")
		}
		th, err := vterm.GhosttyTheme(name)
		if err != nil {
			return light, dark, fmt.Errorf("找不到主题「%s」，请重新选择", name)
		}
		if i == 0 {
			light = th
		} else {
			dark = th
		}
	}
	return light, dark, nil
}

// configureTerminal sets what the preferences say of a terminal to make.
// started takes the terminal once it is made.
func (s *Shell) configureTerminal(o *vterm.Options) (started func(*vterm.Terminal)) {
	p := s.termPrefs().active
	light, dark, _ := terminalBases(p)
	o.Theme, o.DarkTheme = applyTermColors(light, p.Colors), applyTermColors(dark, p.Colors)
	o.Font = vterm.Font{Family: orDefault(p.Font, s.settings.Appearance.CodeFont), Size: p.Size, LineHeight: p.Height}
	o.NoBlink = !p.Blink
	o.Cursor = map[string]vterm.CursorStyle{"bar": vterm.CursorBar, "underline": vterm.CursorUnderline}[p.Cursor]
	o.Scrollback = p.Scrollback()
	if p.Copy {
		o.CopyOnSelect = vterm.CopyOnSelectClipboard
	}
	if runtime.GOOS != "darwin" || !p.Alt {
		return func(*vterm.Terminal) {}
	}
	if p.AltSide == "" {
		o.OptionAsAlt = true
		return func(*vterm.Terminal) {}
	}
	var term *vterm.Terminal
	o.OnKey = optionSideKeys(p.AltSide, optionKeysDown, func(b []byte) { term.Send(b) })
	return func(t *vterm.Terminal) { term = t }
}

func (d *terminalDraft) numbers() {
	n, _ := strconv.ParseFloat(strings.TrimSpace(d.size), 32)
	d.p.Size = float32(n)
	h, _ := strconv.ParseFloat(strings.TrimSpace(d.height), 32)
	d.p.Height = float32(h)
	d.p.Rows, _ = strconv.Atoi(strings.TrimSpace(d.rows))
}

func (s *Shell) terminalSettings(c *ui.Context, pal *palette) {
	t := s.termPrefs()
	s.collapsibleGroup(c, pal, "look:terminal", tx("终端"), orDefault(t.active.Theme, tx("跟随外观"))+" · "+fmt.Sprint(t.active.Size), false, func() {
		if t.err != "" {
			errorNote(c, t.err)
			return
		}
		if t.draft == nil {
			t.draft = newTerminalDraft(t.active)
		}
		d := t.draft
		p := &d.p
		if t.names == nil {
			t.names = append([]string{"跟随外观"}, vterm.GhosttyThemes()...)
		}
		prefRow(c, pal, "终端主题", "输入名称筛选主题", func() {
			choices := append(slices.Clone(t.names), slices.Sorted(maps.Keys(p.Themes))...)
			selected := orDefault(p.Theme, choices[0])
			if ui.Combobox(c, &selected, choices).Label("终端主题库").Width(240).Changed() {
				p.Theme = fromDefault(selected, choices[0])
			}
		})
		var themeErr error
		if d.light == nil || d.base != p.Theme {
			d.light, d.dark, themeErr = terminalBases(*p)
			d.base = p.Theme
			if themeErr != nil {
				d.err = themeErr.Error()
			}
		}
		base := d.light
		if s.lastDark {
			base = d.dark
		}
		preview := applyTermColors(base, p.Colors)
		prefRow(c, pal, "配色预览", "", func() {
			ui.Column(c).Background(preview.Background).Padding(12).Radius(radL).Gap(8).Children(func() {
				ui.Text(c, "$ git status").Font(orDefault(p.Font, pal.mono)).TextColor(preview.Foreground)
				ui.Row(c).Gap(2).Children(func() {
					for _, color := range preview.Palette {
						ui.Box(c).Size(12, 16).Background(color)
					}
				})
			})
		})
		prefRow(c, pal, "逐色覆盖", "留空使用主题原色", func() {
			labels := make([]string, len(termColorFields))
			for i, f := range termColorFields {
				labels[i] = f.label
				if p.Colors[f.key] != "" {
					labels[i] += " ·"
				}
			}
			selected := labels[d.color]
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.Select(c, &selected, labels).Label("终端颜色").Width(132).Changed() {
					d.color = slices.Index(labels, selected)
				}
				key := termColorFields[d.color].key
				value := p.Colors[key]
				ph := "自动"
				if col := *termColors(base)[d.color]; col != (ui.Color{}) {
					ph = hexOf(col)
				}
				if textField(c.Key(key), pal, &value, btnM, true).Label("覆盖颜色").Placeholder(ph).Width(96).Changed() {
					if value == "" {
						delete(p.Colors, key)
					} else {
						p.Colors[key] = value
					}
				}
				if iconButton(c, pal, icClose, "还原该颜色", false).Clicked() {
					delete(p.Colors, key)
				}
			})
		})
		if t.pick != nil {
			prefRow(c, pal, "导入配置或主题", "仅导入选中文件的可用设置，保存后生效", func() {
				ui.Row(c).Gap(8).Children(func() {
					ui.Select(c, &d.source, []string{"Ghostty", "Kitty", "Warp"}).Label("导入来源").Width(120)
					if button(c, btnSecondary, "选择文件…").Clicked() {
						s.pickTermConfig(d)
					}
				})
			})
		}
		prefRow(c, pal, "终端字体", "默认沿用代码字体", func() {
			if len(s.prefs.monos) > 0 {
				s.prefs.monos[0] = tx(sysMono)
			}
			selected := orDefault(p.Font, tx(sysMono))
			if s.prefs.monos != nil && ui.Combobox(c, &selected, s.prefs.monos).Width(240).Label("终端字体").Changed() {
				p.Font = fromDefault(selected, tx(sysMono))
			}
		})
		for _, row := range []struct {
			title, hint string
			value       *string
		}{
			{"终端字号", "6 至 96", &d.size}, {"行高", "1 至 3 倍", &d.height}, {"回滚行数", "约 1000 至 50000 行，实际取决于列宽和内容", &d.rows},
		} {
			prefRow(c, pal, row.title, row.hint, func() { textField(c, pal, row.value, btnM, true).Width(108).Label(row.title) })
		}
		prefRow(c, pal, "光标", "新终端生效", func() {
			styles := []string{"block", "bar", "underline"}
			i := slices.Index(styles, p.Cursor)
			if segmentPick(c, pal, "term-cursor", "光标形状", &i, "方块", "竖线", "下划线") {
				p.Cursor = styles[i]
			}
		})
		for _, row := range []struct {
			title string
			value *bool
		}{{"光标闪烁", &p.Blink}, {"选中即复制", &p.Copy}} {
			prefRow(c, pal, row.title, "", func() { toggle(c, row.value).Label("切换" + row.title) })
		}
		if runtime.GOOS == "darwin" {
			prefRow(c, pal, "Option 作 Alt", "另一侧的 Option 仍可输入特殊字符", func() {
				i := 0
				if p.Alt {
					i = 1 + max(0, slices.Index([]string{"", "left", "right"}, p.AltSide))
				}
				if segmentPick(c, pal, "term-option", "Option 作 Alt", &i, "关闭", "两侧", "左侧", "右侧") {
					p.Alt, p.AltSide = i > 0, []string{"", "", "left", "right"}[i]
				}
			})
		}
		prefRow(c, pal, "默认 Shell", "仅用于新建的普通终端", func() {
			if runtime.GOOS == "windows" {
				choice := orDefault(p.Shell, "系统默认")
				if ui.Select(c, &choice, []string{"系统默认", "PowerShell", "cmd", "Git Bash", "WSL"}).Label("默认 Shell").Width(220).Changed() {
					p.Shell = fromDefault(choice, "系统默认")
				}
			} else {
				textField(c, pal, &p.Shell, btnM, true).Width(240).Placeholder("登录 Shell 的绝对路径").Label("默认 Shell")
			}
		})
		ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
			if d.err != "" {
				errorNote(c, d.err)
			} else if d.notice != "" {
				ui.Text(c, d.notice).FontSize(12).TextColor(pal.subtle)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if button(c, btnGhost, "撤销更改").Clicked() {
					t.draft = nil
				}
				if button(c, btnPrimary, "保存终端设置").Clicked() {
					d.numbers()
					p.Commands = t.active.Commands
					err := d.validate()
					if err == nil {
						err = s.saveTerminalPrefs(*p)
					}
					if err != nil {
						d.err = describe(err)
					} else {
						t.draft = newTerminalDraft(*p)
						t.draft.notice = "已保存。光标、回滚和 Option 键设置在新终端生效。"
					}
				}
			})
		})
	})
}

func (s *Shell) pickTermConfig(d *terminalDraft) {
	d.numbers()
	p, source := d.p, d.source
	p.Colors = maps.Clone(p.Colors)
	go func() {
		paths, err := s.terminalPrefs.pick()
		if err == nil && len(paths) == 0 {
			return
		}
		for _, path := range paths {
			if err != nil {
				break
			}
			p, err = termconfig.Import(p, source, path)
		}
		s.post(func() {
			if s.terminalPrefs.draft != d {
				return
			}
			if err != nil {
				d.err = describe(err)
				return
			}
			next := newTerminalDraft(p)
			next.source = source
			next.notice = "已导入 " + source + "，检查预览后保存。"
			s.terminalPrefs.draft = next
		})
	}()
}

func (d *terminalDraft) validate() error {
	p := d.p
	if err := p.Validate(); err != nil {
		return err
	}
	if _, _, err := terminalBases(p); err != nil {
		return err
	}
	if runtime.GOOS != "windows" && p.Shell != "" {
		info, err := os.Stat(p.Shell)
		if !filepath.IsAbs(p.Shell) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return errors.New("请输入可执行 Shell 的绝对路径，或留空使用系统默认值")
		}
	}
	return nil
}

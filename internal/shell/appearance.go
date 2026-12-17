package shell

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	coretheme "github.com/yiyiSmallti/precinct-alcove/internal/core/theme"
)

const (
	sysUIFont      = "系统默认字体"
	sysChatFont    = "跟随界面"
	sysEditorFont  = "跟随代码字体"
	densityRoomy   = "roomy"
	materialOff    = "off"
	chatSizeMin    = 12
	chatSizeMax    = 28
	chatSizeBase   = 13
	chatLeadMin    = 1.2
	chatLeadMax    = 2.2
	chatLeadBase   = 1.5
	followAppTheme = "跟随界面"
)

// appearanceUI is the look page's own state.
type appearanceUI struct {
	allFonts      []string
	fontsListing  bool
	fontsReady    bool
	materialSet   bool
	materialOn    bool
	chatSize      float64
	chatLead      float64
	chatSizeSync  int
	chatLeadSync  float32
	notice        string
	noticeBad     bool
	importing     bool
	exporting     bool
	confirmDelete string
	confirmReset  bool
}

// listAllFonts asks the system for its font families once, off the UI
// thread, for the interface and chat font pickers.
func (s *Shell) listAllFonts() {
	if s.appearanceUI.fontsListing || s.appearanceUI.fontsReady {
		return
	}
	s.appearanceUI.fontsListing = true
	go func() {
		seen := map[string]bool{}
		var families []string
		for _, f := range ui.FontFamilies() {
			if f.Name == "" || f.Name[0] == '.' || seen[f.Name] {
				continue
			}
			seen[f.Name] = true
			families = append(families, f.Name)
		}
		sort.Strings(families)
		s.post(func() {
			s.appearanceUI.allFonts, s.appearanceUI.fontsReady, s.appearanceUI.fontsListing = families, true, false
		})
	}()
}

func fontChoices(defaultLabel string, families []string) []string {
	if families == nil {
		return nil
	}
	out := make([]string, 0, len(families)+1)
	out = append(out, defaultLabel)
	out = append(out, families...)
	return out
}

// appearanceThemeRows are the light and dark theme slots and the file
// import/export controls, inside the 主题 group.
func (s *Shell) appearanceThemeRows(c *ui.Context, pal *palette) {
	s.appearanceThemeSelectRow(c, pal, tx("浅色主题"), false)
	s.appearanceThemeSelectRow(c, pal, tx("深色主题"), true)
	s.appearanceThemeFileRow(c, pal)
}

// modeCardThemes is the mode picture with the user's imported themes in its
// slots as well as the built-in library.
func (s *Shell) modeCardThemes(c *ui.Context, pal *palette, ap app.Appearance, mode, label string, sel bool) bool {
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
				miniWindow(c, lookForThemes(ap, s.settings.CustomThemes, false), 108)
			case "dark":
				miniWindow(c, lookForThemes(ap, s.settings.CustomThemes, true), 108)
			default:
				ui.Row(c).Width(54).Clip().Children(func() { miniWindow(c, lookForThemes(ap, s.settings.CustomThemes, false), 108) })
				ui.Row(c).Width(54).Clip().Justify(ui.End).Children(func() { miniWindow(c, lookForThemes(ap, s.settings.CustomThemes, true), 108) })
			}
		})
		txt := ui.Text(c, label).FontSize(12)
		if !sel {
			txt.TextColor(t.TextMuted)
		}
	})
	return col.Clicked()
}

type themeChoice struct {
	label string
	id    string
}

func (s *Shell) themeChoices() []themeChoice {
	var choices []themeChoice
	used := map[string]bool{}
	seenID := map[string]bool{}
	appendDef := func(def coretheme.ThemeDef) {
		id := coretheme.NormalizeID(def.ID)
		if seenID[id] {
			return
		}
		seenID[id] = true
		name := strings.TrimSpace(def.Name)
		if name == "" {
			name = def.ID
		}
		label := name
		if used[label] {
			label = fmt.Sprintf("%s（%s）", name, def.ID)
		}
		for n := 2; used[label]; n++ {
			label = fmt.Sprintf("%s %d", name, n)
		}
		used[label] = true
		choices = append(choices, themeChoice{label: label, id: id})
	}
	for _, def := range coretheme.Builtins() {
		def.Name = tx(def.Name)
		appendDef(def)
	}
	for _, def := range s.settings.CustomThemes {
		if prepared, err := coretheme.Prepare(def, def.Name); err == nil {
			appendDef(prepared)
		}
	}
	return choices
}

func themeChoiceIndex(choices []themeChoice, want string) int {
	want = strings.TrimSpace(want)
	if want == "" {
		return -1
	}
	want = coretheme.NormalizeID(want)
	for i, ch := range choices {
		if ch.id == want {
			return i
		}
	}
	return -1
}

func (s *Shell) appearanceThemeSelectRow(c *ui.Context, pal *palette, label string, dark bool) {
	prefRow(c, pal, label, "", func() {
		choices := s.themeChoices()
		ap := s.settings.Appearance
		want := ap.LightTheme
		if dark {
			want = ap.DarkTheme
		}
		labels := make([]string, len(choices))
		cur := 0
		for i, ch := range choices {
			labels[i] = ch.label
		}
		if len(labels) == 0 {
			return
		}
		if idx := themeChoiceIndex(choices, want); idx >= 0 {
			cur = idx
		}
		pick := labels[cur]
		if ui.Select(c, &pick, labels).Label(label).Width(260).Changed() {
			for _, ch := range choices {
				if ch.label != pick {
					continue
				}
				id := ch.id
				if id == coretheme.Default().ID {
					id = ""
				}
				ap = s.settings.Appearance
				if dark {
					ap.DarkTheme = id
				} else {
					ap.LightTheme = id
				}
				s.setAppearance(ap)
				return
			}
		}
	})
}

func (s *Shell) appearanceThemeFileRow(c *ui.Context, pal *palette) {
	t := c.Theme()
	prefRow(c, pal, tx("导入与导出"), "Alcove JSON、VS Code JSONC、Warp YAML/JSON", func() {
		ui.Column(c).Gap(8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				if smallUsableButton(c, btnSecondary, tx("导入主题"), !s.appearanceUI.importing).Clicked() {
					s.importTheme()
				}
				if smallUsableButton(c, btnSecondary, tx("导出浅色主题"), !s.appearanceUI.exporting).Clicked() {
					s.exportTheme(false)
				}
				if smallUsableButton(c, btnSecondary, tx("导出深色主题"), !s.appearanceUI.exporting).Clicked() {
					s.exportTheme(true)
				}
			})
			if s.appearanceUI.notice != "" {
				col := t.TextMuted
				if s.appearanceUI.noticeBad {
					col = t.Danger
				}
				ui.Text(c, s.appearanceUI.notice).FontSize(12).TextColor(col).SingleLine().Ellipsis("…")
			}
			s.appearanceCustomThemeList(c, pal)
		})
	})
}

// appearanceCustomThemeList lists the user's imported themes so they can be
// removed from the library, with a second click confirming the removal.
func (s *Shell) appearanceCustomThemeList(c *ui.Context, pal *palette) {
	if len(s.settings.CustomThemes) == 0 {
		return
	}
	ui.Column(c).Key("custom-themes").Gap(4).Children(func() {
		ui.Text(c, tx("已导入主题")).FontSize(12).TextColor(pal.subtle).SingleLine()
		for _, raw := range s.settings.CustomThemes {
			def, err := coretheme.Prepare(raw, raw.Name)
			if err != nil {
				continue
			}
			id, name := def.ID, def.Name
			ui.Row(c).Key("custom-theme-" + id).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if s.appearanceUI.confirmDelete == id {
					if smallButton(c, btnDanger, tx("确认删除")).Clicked() {
						s.deleteCustomTheme(id)
					}
					if smallButton(c, btnSecondary, tx("取消")).Clicked() {
						s.appearanceUI.confirmDelete = ""
					}
					return
				}
				if smallButton(c, btnGhost, tx("删除")).Label(fmt.Sprintf(tx("删除主题 %s"), name)).Clicked() {
					s.appearanceUI.confirmDelete = id
				}
			})
		}
	})
}

// deleteCustomTheme removes an imported theme and clears any slot that used
// it, so the look falls back to the default theme instead of dangling.
func (s *Shell) deleteCustomTheme(id string) {
	name := ""
	kept := make([]coretheme.ThemeDef, 0, len(s.settings.CustomThemes))
	for _, raw := range s.settings.CustomThemes {
		defID := coretheme.NormalizeID(orDefault(raw.ID, raw.Name))
		if defID == id {
			if name == "" {
				name = raw.Name
			}
			if name == "" {
				name = defID
			}
			continue
		}
		kept = append(kept, raw)
	}
	s.appearanceUI.confirmDelete = ""
	if len(kept) == len(s.settings.CustomThemes) {
		return
	}
	s.settings.CustomThemes = kept
	ap := s.settings.Appearance
	if ap.LightTheme == id {
		ap.LightTheme = ""
	}
	if ap.DarkTheme == id {
		ap.DarkTheme = ""
	}
	if ap.EditorLightTheme == id {
		ap.EditorLightTheme = ""
	}
	if ap.EditorDarkTheme == id {
		ap.EditorDarkTheme = ""
	}
	s.setAppearance(ap)
	s.setThemeNotice(fmt.Sprintf(tx("已删除主题：%s"), name), false)
}

// appearanceResetControls asks before 恢复默认外观 also removes the user's
// imported themes.
func (s *Shell) appearanceResetControls(c *ui.Context, pal *palette) {
	if !s.appearanceUI.confirmReset {
		return
	}
	ui.Column(c).Key("reset-appearance-confirm").Gap(8).Padding(8).Radius(radL).Border(1, pal.hairline).Children(func() {
		ui.Text(c, tx("恢复默认外观会同时清除已导入的主题，且无法撤销。")).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if smallButton(c, btnDanger, tx("确认恢复")).Clicked() {
				s.resetAppearance()
			}
			if smallButton(c, btnSecondary, tx("取消")).Clicked() {
				s.appearanceUI.confirmReset = false
			}
		})
	})
}

func (s *Shell) resetAppearance() {
	s.prefs.custom = ui.Color{}
	s.appearanceUI.notice = ""
	s.appearanceUI.confirmReset = false
	s.appearanceUI.confirmDelete = ""
	s.settings.CustomThemes = nil
	s.setWindowMaterial(true)
	s.setAppearance(app.Appearance{})
}

func (s *Shell) setThemeNotice(text string, bad bool) {
	s.appearanceUI.notice, s.appearanceUI.noticeBad = text, bad
}

// importTheme asks for an Alcove, VS Code or Warp theme file off the UI
// thread, reads and parses it there, and saves it in the theme library on
// the UI thread. The dialog pumps the window's event loop, so it must never
// run while View holds the shell's lock.
func (s *Shell) importTheme() {
	pick := s.PickThemeFile
	if pick == nil {
		s.setThemeNotice(tx("当前窗口不能选择主题文件"), true)
		return
	}
	if s.appearanceUI.importing {
		return
	}
	s.appearanceUI.importing = true
	go func() {
		path, err := pick()
		if err == nil && path == "" {
			s.post(func() { s.appearanceUI.importing = false })
			return
		}
		if err != nil {
			s.post(func() {
				s.appearanceUI.importing = false
				s.setThemeNotice(fmt.Sprintf(tx("无法选择主题文件：%s"), describe(err)), true)
			})
			return
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			s.post(func() {
				s.appearanceUI.importing = false
				s.setThemeNotice(fmt.Sprintf(tx("主题文件读取失败：%s"), describe(readErr)), true)
			})
			return
		}
		def, parseErr := coretheme.Parse(data, filepath.Base(path))
		if parseErr == nil {
			def, parseErr = coretheme.Prepare(def, def.Name)
		}
		if parseErr == nil {
			parseErr = coretheme.Validate(def)
		}
		if parseErr != nil {
			msg := parseErr.Error()
			s.post(func() {
				s.appearanceUI.importing = false
				s.setThemeNotice(fmt.Sprintf(tx("主题文件无法导入：%s"), msg), true)
			})
			return
		}
		s.post(func() {
			s.appearanceUI.importing = false
			def.ID = coretheme.UniqueID(def.ID, s.settings.CustomThemes)
			s.settings.CustomThemes = append(append([]coretheme.ThemeDef(nil), s.settings.CustomThemes...), def)
			s.saveSettings(s.settings)
			s.setThemeNotice(fmt.Sprintf(tx("已导入主题：%s"), def.Name), false)
		})
	}()
}

// exportTheme writes the active theme definition for light or dark mode as
// an Alcove JSON file that can be imported again. The save dialog and the
// write run off the UI thread for the same reason as importTheme.
func (s *Shell) exportTheme(dark bool) {
	save := s.SaveThemeFile
	if save == nil {
		s.setThemeNotice(tx("当前窗口不能保存主题文件"), true)
		return
	}
	if s.appearanceUI.exporting {
		return
	}
	ap := s.settings.Appearance
	id := ap.LightTheme
	if dark {
		id = ap.DarkTheme
	}
	def, _ := resolveAppearanceTheme(id, s.settings.CustomThemes)
	s.appearanceUI.exporting = true
	go func() {
		data, err := coretheme.ExportJSON(def)
		if err != nil {
			s.post(func() {
				s.appearanceUI.exporting = false
				s.setThemeNotice(fmt.Sprintf(tx("主题导出失败：%s"), err.Error()), true)
			})
			return
		}
		path, err := save(coretheme.NormalizeID(def.Name) + ".json")
		if err != nil {
			s.post(func() {
				s.appearanceUI.exporting = false
				s.setThemeNotice(fmt.Sprintf(tx("无法保存主题文件：%s"), describe(err)), true)
			})
			return
		}
		if path == "" {
			s.post(func() { s.appearanceUI.exporting = false })
			return
		}
		if writeErr := os.WriteFile(path, data, 0o600); writeErr != nil {
			s.post(func() {
				s.appearanceUI.exporting = false
				s.setThemeNotice(fmt.Sprintf(tx("主题导出失败：%s"), describe(writeErr)), true)
			})
			return
		}
		s.post(func() {
			s.appearanceUI.exporting = false
			s.setThemeNotice(fmt.Sprintf(tx("已导出主题：%s"), def.Name), false)
		})
	}()
}

// appearanceDisplayRows are density, window material and reduced motion,
// inside the 显示 group.
func (s *Shell) appearanceDisplayRows(c *ui.Context, pal *palette) {
	prefRow(c, pal, tx("界面密度"), "", func() {
		cur := 1
		switch s.settings.Appearance.Density {
		case "compact":
			cur = 0
		case densityRoomy:
			cur = 2
		}
		if segmentPick(c, pal, "density", tx("界面密度"), &cur, tx("紧凑"), tx("标准"), tx("宽松")) {
			ap := s.settings.Appearance
			switch cur {
			case 0:
				ap.Density = "compact"
			case 2:
				ap.Density = densityRoomy
			default:
				ap.Density = ""
			}
			s.setAppearance(ap)
		}
	})
	prefRow(c, pal, tx("窗口材质"), tx("关闭后使用不透明窗口"), func() {
		on := s.settings.Appearance.WindowMaterial != materialOff
		if toggle(c, &on).Label(tx("使用窗口材质")).Changed() {
			ap := s.settings.Appearance
			if on {
				ap.WindowMaterial = ""
			} else {
				ap.WindowMaterial = materialOff
			}
			s.setWindowMaterial(on)
			s.setAppearance(ap)
		}
	})
	prefRow(c, pal, tx("减少动效"), tx("停用界面动画和动态效果"), func() {
		on := s.settings.Appearance.ReduceMotion
		if toggle(c, &on).Label(tx("启用减少动效")).Changed() {
			ap := s.settings.Appearance
			ap.ReduceMotion = on
			s.setAppearance(ap)
		}
	})
}

// appearanceFontRows are the interface, chat and editor font pickers,
// alongside the code font row in the 字体与动效 group.
func (s *Shell) appearanceFontRows(c *ui.Context, pal *palette) {
	prefRow(c, pal, tx("界面字体"), "", func() {
		ap := s.settings.Appearance
		def := tx(sysUIFont)
		pick := orDefault(ap.UIFont, def)
		if fontField(c, &pick, fontChoices(def, s.appearanceUI.allFonts), tx("界面字体")) {
			ap = s.settings.Appearance
			ap.UIFont = fromDefault(pick, def)
			s.setAppearance(ap)
		}
	})
	prefRow(c, pal, tx("聊天字体"), "", func() {
		ap := s.settings.Appearance
		def := tx(sysChatFont)
		pick := orDefault(ap.ChatFont, def)
		if fontField(c, &pick, fontChoices(def, s.appearanceUI.allFonts), tx("聊天字体")) {
			ap = s.settings.Appearance
			ap.ChatFont = fromDefault(pick, def)
			s.setAppearance(ap)
		}
	})
	prefRow(c, pal, tx("编辑器字体"), "", func() {
		ap := s.settings.Appearance
		def := tx(sysEditorFont)
		pick := orDefault(ap.EditorFont, def)
		if fontField(c, &pick, fontChoices(def, s.appearanceUI.allFonts), tx("编辑器字体")) {
			ap = s.settings.Appearance
			ap.EditorFont = fromDefault(pick, def)
			s.setAppearance(ap)
		}
	})
}

func (s *Shell) appearanceChatRows(c *ui.Context, pal *palette) {
	t := c.Theme()
	prefRow(c, pal, tx("聊天字号"), "", func() {
		ap := s.settings.Appearance
		want := ap.ChatFontSize
		if want == 0 {
			want = chatSizeBase
		}
		if s.appearanceUI.chatSizeSync != want || s.appearanceUI.chatSize == 0 {
			s.appearanceUI.chatSize, s.appearanceUI.chatSizeSync = float64(want), want
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			sl := ui.SliderBase(c, &s.appearanceUI.chatSize, chatSizeMin, chatSizeMax).Step(1).Width(220).Height(24).Label(tx("聊天字号"))
			if sl.Changed() {
				v := int(math.Round(s.appearanceUI.chatSize))
				v = min(max(v, chatSizeMin), chatSizeMax)
				ap = s.settings.Appearance
				stored := v
				if v == chatSizeBase {
					stored = 0
				}
				if stored != ap.ChatFontSize {
					s.appearanceUI.chatSize, s.appearanceUI.chatSizeSync = float64(v), v
					ap.ChatFontSize = stored
					s.setAppearance(ap)
				}
			}
			ui.Text(c, fmt.Sprintf("%d px", int(math.Round(s.appearanceUI.chatSize)))).
				FontSize(12.5).TextColor(t.TextMuted).Width(48).TextAlign(ui.End)
		})
	})
	prefRow(c, pal, tx("聊天行高"), "", func() {
		ap := s.settings.Appearance
		want := ap.ChatLineHeight
		if want == 0 {
			want = chatLeadBase
		}
		if s.appearanceUI.chatLeadSync != want || s.appearanceUI.chatLead == 0 {
			s.appearanceUI.chatLead, s.appearanceUI.chatLeadSync = float64(want), want
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			sl := ui.SliderBase(c, &s.appearanceUI.chatLead, chatLeadMin, chatLeadMax).Step(0.05).Width(220).Height(24).Label(tx("聊天行高"))
			if sl.Changed() {
				v := float32(math.Round(s.appearanceUI.chatLead*100)) / 100
				v = min(max(v, float32(chatLeadMin)), float32(chatLeadMax))
				ap = s.settings.Appearance
				stored := v
				if math.Abs(float64(v-chatLeadBase)) < 0.011 {
					stored = 0
				}
				if stored != ap.ChatLineHeight {
					s.appearanceUI.chatLead, s.appearanceUI.chatLeadSync = float64(v), v
					ap.ChatLineHeight = stored
					s.setAppearance(ap)
				}
			}
			ui.Text(c, fmt.Sprintf("%.2f", s.appearanceUI.chatLead)).
				FontSize(12.5).TextColor(t.TextMuted).Width(48).TextAlign(ui.End)
		})
	})
}

func (s *Shell) appearanceEditorRows(c *ui.Context, pal *palette) {
	s.appearanceEditorSelectRow(c, pal, tx("编辑器主题（浅色）"), false)
	s.appearanceEditorSelectRow(c, pal, tx("编辑器主题（深色）"), true)
}

func (s *Shell) appearanceEditorSelectRow(c *ui.Context, pal *palette, label string, dark bool) {
	prefRow(c, pal, label, "", func() {
		choices := s.themeChoices()
		labels := make([]string, 0, len(choices)+1)
		labels = append(labels, tx(followAppTheme))
		for _, ch := range choices {
			labels = append(labels, ch.label)
		}
		ap := s.settings.Appearance
		want := ap.EditorLightTheme
		if dark {
			want = ap.EditorDarkTheme
		}
		cur := 0
		if idx := themeChoiceIndex(choices, want); idx >= 0 {
			cur = idx + 1
		}
		pick := labels[cur]
		if ui.Select(c, &pick, labels).Label(label).Width(260).Changed() {
			ap = s.settings.Appearance
			id := ""
			for i, l := range labels {
				if l == pick && i > 0 {
					id = choices[i-1].id
					break
				}
			}
			if dark {
				ap.EditorDarkTheme = id
			} else {
				ap.EditorLightTheme = id
			}
			s.setAppearance(ap)
		}
	})
}

// appearancePreview draws the live preview of the current look: the user
// bubble and reply text, code syntax, a diff pair and a list row.
func (s *Shell) appearancePreview(c *ui.Context, pal *palette) {
	t := c.Theme()
	ap := s.settings.Appearance
	active, _ := appearanceTheme(ap, s.settings.CustomThemes, t.Dark)
	activeEditor := appearanceEditorTheme(ap, s.settings.CustomThemes, t.Dark, active)
	ui.Column(c).Key("appearance-preview").Padding(12, 16).Gap(8).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx(active.Name)).FontSize(12.5).FontWeight(600)
			mode := tx("浅色")
			if t.Dark {
				mode = tx("深色")
			}
			ui.Text(c, fmt.Sprintf(tx("%s · 实时预览"), mode)).FontSize(11.5).TextColor(pal.subtle)
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf(tx("编辑器 · %s"), tx(activeEditor.Name))).FontSize(11.5).TextColor(pal.subtle).SingleLine()
		})
		ui.Row(c).Key("preview-row").Height(pal.rowH).Padding(0, 8).Gap(8).AlignItems(ui.Center).
			Radius(radS).Background(pal.card).Border(1, pal.hairline).Children(func() {
			ui.Box(c).Size(7, 7).Radius(radS).Background(pal.running)
			ui.Text(c, tx("任务行 · 界面字体与密度")).FontSize(12).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Children(func() {
			ui.Spacer(c)
			chatText(c, pal, tx("帮我看看这段改动，顺便汇总第三季度的数字。"), true).
				Padding(8, 16).Radius(14, 14, 6, 14).Background(pal.userMsg).MaxWidth(540)
		})
		ui.Column(c).Gap(4).Children(func() {
			chatText(c, pal, tx("汇总好了：第三季度收入 41.2 万，比上季度多 8%。"), false).TextColor(t.Text)
			ui.Text(c, tx("查看报告")).FontSize(12).TextColor(pal.link)
		})
		code := pal.editor.theme
		editorFont := editorFamily(pal)
		token := func(kind editor.TokenKind) ui.Color { return code.Tokens[kind].Color }
		well(c, pal).Gap(4).Padding(8).Children(func() {
			ui.RichText(c,
				ui.Span{Text: "func ", Font: editorFont, Size: 12, Color: token(editor.TokenKeyword)},
				ui.Span{Text: "sum", Font: editorFont, Size: 12, Color: token(editor.TokenFunction)},
				ui.Span{Text: "(a, b int) int", Font: editorFont, Size: 12, Color: pal.editor.text},
				ui.Span{Text: " { return a + b }", Font: editorFont, Size: 12, Color: pal.editor.text},
			).LineHeight(1.5)
			diffSample(c, pal, "+", "return a + b", pal.editor.added)
			diffSample(c, pal, "−", "return a - b", pal.editor.deleted)
		})
	})
}

func diffSample(c *ui.Context, pal *palette, sign, text string, tone ui.Color) {
	t := c.Theme()
	bg := tone.Alpha(0.12).Over(pal.code)
	ui.Row(c).Height(22).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(radS).Background(bg).Children(func() {
		ui.Text(c, sign).FontSize(11.5).Font(pal.mono).TextColor(inkOn(t, tone, bg)).Width(12)
		ui.Text(c, text).FontSize(11.5).Font(pal.mono).TextColor(inkOn(t, pal.editor.text, bg)).SingleLine()
	})
}

// chatText is one message, plain reply or user bubble, in the chat font,
// size and line height chosen in 外观.
func chatText(c *ui.Context, pal *palette, text string, user bool) ui.Element {
	return chatStyle(ui.Text(c, text).Selectable(), pal, user)
}

func chatStyle(e ui.Element, pal *palette, user bool) ui.Element {
	size, lead := pal.chatSize, pal.chatLead
	if user {
		size, lead = pal.userSize, pal.userLead
	}
	e.FontSize(size).LineHeight(lead)
	if f := chatFamily(pal); f != "" {
		e.Font(f)
	}
	return e
}

func chatFamily(pal *palette) string {
	if pal.chatFont != "" {
		return pal.chatFont
	}
	return pal.uiFont
}

func editorFamily(pal *palette) string {
	if pal.editorFont != "" {
		return pal.editorFont
	}
	return pal.mono
}

// accentSwatchSelection returns the preset swatch to light for an appearance.
// A named theme without an explicit accent follows the theme's own accent;
// the default theme's empty accent means 石青.
func accentSwatchSelection(ap app.Appearance, custom []coretheme.ThemeDef, dark bool) (cur string, named bool, themeAccent string) {
	cur = institutionHex(ap)
	def, named := appearanceTheme(ap, custom, dark)
	if !named {
		return cur, false, ""
	}
	colors := def.Light
	if dark {
		colors = def.Dark
	}
	themeAccent = strings.ToUpper(colors.Accent)
	if _, ok := parseHex(ap.Accent); !ok {
		cur = themeAccent
	}
	return cur, true, themeAccent
}

func (s *Shell) syncWindowMaterial(ap app.Appearance) {
	on := ap.WindowMaterial != materialOff
	if !s.appearanceUI.materialSet || s.appearanceUI.materialOn != on {
		s.setWindowMaterial(on)
	}
}

func (s *Shell) setWindowMaterial(on bool) {
	s.appearanceUI.materialSet, s.appearanceUI.materialOn = true, on
	if s.SetWindowMaterial != nil {
		s.SetWindowMaterial(on)
	}
}

// applyEditorLook keeps an open editor on the selected editor theme and
// editor font as the appearance changes.
func (s *Shell) applyEditorLook(e *fileEdit, pal *palette) {
	if e == nil || e.st == nil {
		return
	}
	e.st.Theme = pal.editor.theme
	e.st.Font = ui.Font{Family: pal.editorFont}
}

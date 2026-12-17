package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	coretheme "github.com/yiyiSmallti/precinct-alcove/internal/core/theme"
)

func TestAppearanceThemeLibraryInLooks(t *testing.T) {
	defs := coretheme.Builtins()
	if len(defs) < 10 {
		t.Fatalf("built-in themes = %d, want at least 10", len(defs))
	}
	for _, def := range defs {
		for _, dark := range []bool{false, true} {
			ap := app.Appearance{LightTheme: def.ID, DarkTheme: def.ID}
			l := lookForThemes(ap, nil, dark)
			want := def.Light
			if dark {
				want = def.Dark
			}
			if got := hexOf(l.pal.content); got != strings.ToLower(want.Paper) {
				t.Errorf("%s %s: paper = %s, want %s", def.ID, themeName(dark), got, want.Paper)
			}
			if got := hexOf(l.pal.editor.theme.Background); got != strings.ToLower(want.Paper) {
				t.Errorf("%s %s: editor background = %s, want %s", def.ID, themeName(dark), got, want.Paper)
			}
		}
	}
}

func TestAppearanceDiffContrastInBuiltins(t *testing.T) {
	for _, def := range coretheme.Builtins() {
		for _, dark := range []bool{false, true} {
			ap := app.Appearance{LightTheme: def.ID, DarkTheme: def.ID}
			l := lookForThemes(ap, nil, dark)
			col := diffColorsOf(l.theme, &l.pal)
			cases := []struct {
				name string
				fg   ui.Color
				bg   ui.Color
			}{
				{"added word", col.addInk, col.addWord.Over(l.pal.code)},
				{"deleted word", col.delInk, col.delWord.Over(l.pal.code)},
				{"unchanged", col.same, l.pal.code},
				{"added sign", col.addTone, l.pal.code},
				{"deleted sign", col.delTone, l.pal.code},
			}
			for _, c := range cases {
				if got := contrast(c.fg, c.bg); got < 4.5 {
					t.Errorf("%s %s diff %s contrast %.2f:1, want 4.5:1", def.ID, themeName(dark), c.name, got)
				}
			}
		}
	}
}

func customTheme(t *testing.T) coretheme.ThemeDef {
	t.Helper()
	def := coretheme.Default()
	def.ID = "harbor-custom"
	def.Name = "Harbor Custom"
	def.Light.Paper = "#F7F1E7"
	def.Light.Ground = "#EDE5D8"
	def.Light.Ink = "#221B14"
	def.Light.Accent = "#164E63"
	def.Dark.Paper = "#10161B"
	def.Dark.Ground = "#0A0F13"
	def.Dark.Ink = "#E4ECF2"
	def.Dark.Accent = "#6FB7E9"
	def.EditorLight.Background = "#F7F1E7"
	def.EditorLight.Text = "#221B14"
	def.EditorLight.Tokens.Keyword = "#164E63"
	def.EditorDark.Background = "#10161B"
	def.EditorDark.Text = "#E4ECF2"
	def.EditorDark.Tokens.Keyword = "#6FB7E9"
	prepared, err := coretheme.Prepare(def, def.Name)
	if err != nil {
		t.Fatal(err)
	}
	return prepared
}

func TestAppearanceCustomThemeSelectionAndEditorTheme(t *testing.T) {
	custom := customTheme(t)
	ap := app.Appearance{
		LightTheme: custom.ID, DarkTheme: custom.ID,
		EditorLightTheme: "shiqing", EditorDarkTheme: "shiqing",
	}
	light := lookForThemes(ap, []coretheme.ThemeDef{custom}, false)
	if got := hexOf(light.pal.content); got != "#f7f1e7" {
		t.Fatalf("custom light paper = %s", got)
	}
	if got := hexOf(light.pal.editor.theme.Background); got != strings.ToLower(coretheme.Default().EditorLight.Background) {
		t.Fatalf("editor light theme did not override app theme: %s", got)
	}
	dark := lookForThemes(ap, []coretheme.ThemeDef{custom}, true)
	if got := hexOf(dark.pal.content); got != "#10161b" {
		t.Fatalf("custom dark paper = %s", got)
	}
	if got := hexOf(dark.pal.editor.theme.Background); got != strings.ToLower(coretheme.Default().EditorDark.Background) {
		t.Fatalf("editor dark theme did not override app theme: %s", got)
	}

	follow := lookForThemes(app.Appearance{LightTheme: custom.ID, DarkTheme: custom.ID}, []coretheme.ThemeDef{custom}, false)
	if got := hexOf(follow.pal.editor.theme.Background); got != "#f7f1e7" {
		t.Fatalf("editor theme did not follow app theme: %s", got)
	}
	unknown := lookForThemes(app.Appearance{LightTheme: custom.ID, DarkTheme: custom.ID, EditorLightTheme: "nope"}, []coretheme.ThemeDef{custom}, false)
	if got := hexOf(unknown.pal.editor.theme.Background); got != "#f7f1e7" {
		t.Fatalf("unknown editor theme should follow app theme, got %s", got)
	}
	// The institution accent still overrides a theme's own accent.
	accented := lookForThemes(app.Appearance{LightTheme: custom.ID, DarkTheme: custom.ID, Accent: "#5A3F8E"}, []coretheme.ThemeDef{custom}, false)
	wantAccent := strings.ToLower(coretheme.FitContrast(hexOf(derive("#5A3F8E").light), custom.Light.Paper, 4.5))
	if got := hexOf(accented.pal.link); got != wantAccent {
		t.Fatalf("user accent did not override theme accent: %s", got)
	}
}

func TestAppearanceThemeChoices(t *testing.T) {
	s, _ := newShell(t)
	invalid := coretheme.ThemeDef{ID: "broken", Name: "Broken"}
	s.mu.Lock()
	s.settings.CustomThemes = []coretheme.ThemeDef{customTheme(t), invalid}
	s.mu.Unlock()
	choices := s.themeChoices()
	if len(choices) != len(coretheme.Builtins())+1 {
		t.Fatalf("choices = %d, want builtins plus one valid custom", len(choices))
	}
	seen := map[string]bool{}
	for _, ch := range choices {
		if seen[ch.label] {
			t.Fatalf("duplicate choice label %q", ch.label)
		}
		seen[ch.label] = true
	}
	found := false
	for _, ch := range choices {
		if ch.id == "harbor-custom" && ch.label == "Harbor Custom" {
			found = true
		}
	}
	if !found {
		t.Fatalf("custom theme missing from choices: %+v", choices)
	}
	imported := customTheme(t)
	imported.ID, imported.Name = "imported-theme", "Imported Theme"
	choices = []themeChoice{{label: "石青", id: "shiqing"}, {label: imported.Name, id: imported.ID}}
	if got := themeChoiceIndex(choices, ""); got != -1 {
		t.Fatalf("empty theme id selected %d, want no choice", got)
	}
	if got := themeChoiceIndex(choices, "imported-theme"); got != 1 {
		t.Fatalf("imported-theme choice = %d, want 1", got)
	}
	if got := themeChoiceIndex(choices, "missing"); got != -1 {
		t.Fatalf("missing theme id selected %d, want no choice", got)
	}
}

func TestAppearanceAccentSelection(t *testing.T) {
	custom := customTheme(t)
	cur, named, themeAccent := accentSwatchSelection(app.Appearance{LightTheme: custom.ID}, []coretheme.ThemeDef{custom}, false)
	if !named || themeAccent != "#164E63" || cur != themeAccent {
		t.Fatalf("theme accent selection = %q, %v, %q", cur, named, themeAccent)
	}
	cur, named, _ = accentSwatchSelection(app.Appearance{LightTheme: custom.ID, Accent: "#5A3F8E"}, []coretheme.ThemeDef{custom}, false)
	if !named || cur != "#5A3F8E" {
		t.Fatalf("explicit accent selection = %q, %v", cur, named)
	}
	cur, named, _ = accentSwatchSelection(app.Appearance{}, nil, false)
	if named || cur != "#1D5C99" {
		t.Fatalf("default accent selection = %q, %v", cur, named)
	}
}

func TestAppearanceImportExport(t *testing.T) {
	s, tt := newShell(t)
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"name":"Broken","colors":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.PickThemeFile = func() (string, error) { return bad, nil }
	s.importTheme()
	until(t, tt, s, func() bool { return !s.appearanceUI.importing && s.appearanceUI.notice != "" })
	if !s.appearanceUI.noticeBad || !strings.Contains(s.appearanceUI.notice, "无法导入") {
		t.Fatalf("invalid import notice = %q (bad=%v)", s.appearanceUI.notice, s.appearanceUI.noticeBad)
	}
	if len(s.settings.CustomThemes) != 0 {
		t.Fatalf("invalid import changed custom themes: %+v", s.settings.CustomThemes)
	}

	vscode := filepath.Join(dir, "harbor.jsonc")
	input := `{
  // comments and a trailing comma are valid JSONC
  "name": "Harbor Custom",
  "type": "dark",
  "colors": {
    "editor.background": "#10161B",
    "editor.foreground": "#E4ECF2",
    "sideBar.background": "#0A0F13",
    "button.background": "#6FB7E9",
    "terminal.ansiGreen": "#7BC99B",
    "terminal.ansiRed": "#EF7E78",
  },
  "tokenColors": [
    {"scope": "keyword", "settings": {"foreground": "#6FB7E9"}},
  ],
}`
	if err := os.WriteFile(vscode, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.appearanceUI.notice = ""
	s.mu.Unlock()
	s.PickThemeFile = func() (string, error) { return vscode, nil }
	s.importTheme()
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && len(st.CustomThemes) == 1 && len(s.settings.CustomThemes) == 1 && !s.appearanceUI.importing
	})
	s.mu.Lock()
	saved := s.settings.CustomThemes[0]
	s.mu.Unlock()
	if saved.Name != "Harbor Custom" || saved.Dark.Paper != "#10161b" || saved.EditorDark.Tokens.Keyword != "#6fb7e9" {
		t.Fatalf("imported theme = %+v", saved)
	}

	// Importing the same file again gets a fresh id instead of replacing it.
	s.PickThemeFile = func() (string, error) { return vscode, nil }
	s.importTheme()
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && len(st.CustomThemes) == 2 && len(s.settings.CustomThemes) == 2 && !s.appearanceUI.importing
	})
	s.mu.Lock()
	second := s.settings.CustomThemes[1]
	ap := s.settings.Appearance
	s.mu.Unlock()
	if second.ID == saved.ID || !strings.HasPrefix(second.ID, saved.ID+"-2") {
		t.Fatalf("duplicate import id = %q, first = %q", second.ID, saved.ID)
	}
	ap.LightTheme, ap.DarkTheme = saved.ID, second.ID
	s.setAppearance(ap)
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Appearance.LightTheme == saved.ID && st.Appearance.DarkTheme == second.ID &&
			len(st.CustomThemes) == 2 && len(s.settings.CustomThemes) == 2
	})

	lightOut := filepath.Join(dir, "light.json")
	s.SaveThemeFile = func(name string) (string, error) {
		if name != saved.ID+".json" {
			t.Errorf("save name = %q, want %q", name, saved.ID+".json")
		}
		return lightOut, nil
	}
	s.mu.Lock()
	s.appearanceUI.notice = ""
	s.mu.Unlock()
	s.exportTheme(false)
	until(t, tt, s, func() bool {
		return !s.appearanceUI.exporting && strings.Contains(s.appearanceUI.notice, "已导出主题")
	})
	data, err := os.ReadFile(lightOut)
	if err != nil {
		t.Fatal(err)
	}
	var exported coretheme.ThemeDef
	if err := json.Unmarshal(data, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.Light.Paper != saved.Light.Paper || exported.Light.Accent != saved.Light.Accent {
		t.Fatalf("exported light mismatch: %+v vs %+v", exported.Light, saved.Light)
	}
	if _, err := coretheme.ParseJSON(data, ""); err != nil {
		t.Fatalf("exported theme cannot be imported again: %v", err)
	}

	darkOut := filepath.Join(dir, "dark.json")
	s.SaveThemeFile = func(string) (string, error) { return darkOut, nil }
	s.mu.Lock()
	s.appearanceUI.notice = ""
	s.mu.Unlock()
	s.exportTheme(true)
	until(t, tt, s, func() bool {
		return !s.appearanceUI.exporting && strings.Contains(s.appearanceUI.notice, "已导出主题")
	})
	data, err = os.ReadFile(darkOut)
	if err != nil {
		t.Fatal(err)
	}
	var darkExport coretheme.ThemeDef
	if err := json.Unmarshal(data, &darkExport); err != nil {
		t.Fatal(err)
	}
	if darkExport.Dark != second.Dark {
		t.Fatalf("exported dark mismatch: %+v vs %+v", darkExport.Dark, second.Dark)
	}
	if !strings.Contains(s.appearanceUI.notice, "已导出主题") {
		t.Fatalf("export notice = %q", s.appearanceUI.notice)
	}

	// Cancelling leaves everything as it was.
	s.SaveThemeFile = func(string) (string, error) { return "", nil }
	s.mu.Lock()
	s.appearanceUI.notice = ""
	s.mu.Unlock()
	s.exportTheme(false)
	until(t, tt, s, func() bool { return !s.appearanceUI.exporting })
	tt.Frame()
	if s.appearanceUI.notice != "" {
		t.Fatalf("cancel changed notice: %q", s.appearanceUI.notice)
	}
	s.PickThemeFile = func() (string, error) { return "", errors.New("no dialog") }
	s.importTheme()
	until(t, tt, s, func() bool { return !s.appearanceUI.importing && s.appearanceUI.noticeBad })
	tt.Frame()
	if !s.appearanceUI.noticeBad {
		t.Fatal("dialog error was not shown")
	}
}

func TestAppearanceTypographyAndFonts(t *testing.T) {
	if r, u := chatSizes(0); r != 13 || u != 14 {
		t.Fatalf("default chat sizes = %v/%v", r, u)
	}
	if r, u := chatSizes(20); r != 20 || u != 21 {
		t.Fatalf("chat sizes for 20 = %v/%v", r, u)
	}
	if r, _ := chatSizes(100); r != 28 {
		t.Fatalf("chat size upper clamp = %v", r)
	}
	if r, _ := chatSizes(1); r != 12 {
		t.Fatalf("chat size lower clamp = %v", r)
	}
	if reply, user := chatLineHeights(0); reply != 1.5 || user != 1.5 {
		t.Fatalf("default line height = %v/%v", reply, user)
	}
	if reply, _ := chatLineHeights(0.5); reply != 1.2 {
		t.Fatalf("line height lower clamp = %v", reply)
	}
	if reply, _ := chatLineHeights(9); reply != 2.2 {
		t.Fatalf("line height upper clamp = %v", reply)
	}
	if r, c, b, p := densityRows("compact"); r != 26 || c != 24 || b != 30 || p != 8 {
		t.Fatalf("compact rows = %v/%v/%v/%v", r, c, b, p)
	}
	if r, c, b, p := densityRows("roomy"); r != 34 || c != 32 || b != 40 || p != 16 {
		t.Fatalf("roomy rows = %v/%v/%v/%v", r, c, b, p)
	}
	if r, c, b, p := densityRows(""); r != 30 || c != 28 || b != 34 || p != 12 {
		t.Fatalf("default rows = %v/%v/%v/%v", r, c, b, p)
	}
	if densitySpacing("compact") != 3 || densitySpacing("roomy") != 5 || densitySpacing("") != 4 {
		t.Fatal("density spacing")
	}

	ap := app.Appearance{
		CodeFont: "SF Mono", EditorFont: "Fira Code", UIFont: "PingFang SC", ChatFont: "Songti SC",
		ChatFontSize: 20, ChatLineHeight: 1.8, Density: "compact", ReduceMotion: true,
	}
	l := lookForThemes(ap, nil, false)
	if l.pal.mono != "SF Mono" || l.pal.editorFont != "Fira Code" || l.pal.uiFont != "PingFang SC" || l.pal.chatFont != "Songti SC" {
		t.Fatalf("font resolution = %q %q %q %q", l.pal.mono, l.pal.editorFont, l.pal.uiFont, l.pal.chatFont)
	}
	if l.pal.chatSize != 20 || l.pal.userSize != 21 || l.pal.chatLead != 1.8 || l.pal.rowH != 26 || l.pal.rowPadV != 8 || !l.pal.reduceMotion {
		t.Fatalf("palette typography/density = %+v", l.pal)
	}
	if l.theme.Font != "PingFang SC" {
		t.Fatalf("interface theme font = %q", l.theme.Font)
	}
	if l.pal.md.Theme.Font != "Songti SC" || l.pal.md.Theme.FontSize != 20 || l.pal.md.Theme.LineHeight != 1.8 || l.pal.md.Theme.CodeFont != "SF Mono" {
		t.Fatalf("markdown theme = %+v", l.pal.md.Theme)
	}
	if chatFamily(&l.pal) != "Songti SC" {
		t.Fatalf("chat family = %q", chatFamily(&l.pal))
	}

	fallback := lookForThemes(app.Appearance{CodeFont: "Menlo", UIFont: "Helvetica"}, nil, false)
	if fallback.pal.editorFont != "Menlo" || chatFamily(&fallback.pal) != "Helvetica" {
		t.Fatalf("fallback fonts = %q %q", fallback.pal.editorFont, chatFamily(&fallback.pal))
	}
	empty := lookForThemes(app.Appearance{}, nil, false)
	if empty.pal.mono != "monospace" || empty.pal.editorFont != "" || empty.pal.md.Theme.Font != "" || empty.pal.md.Theme.CodeFont != "monospace" {
		t.Fatalf("empty appearance fonts = %+v", empty.pal)
	}

	e := &fileEdit{st: &editor.State{}}
	var sh Shell
	sh.applyEditorLook(e, &l.pal)
	if e.st.Font.Family != "Fira Code" || e.st.Theme != l.pal.editor.theme {
		t.Fatalf("editor look not applied: font=%+v theme=%v", e.st.Font, e.st.Theme)
	}
}

func TestAppearanceWindowMaterial(t *testing.T) {
	var s Shell
	var calls []bool
	s.SetWindowMaterial = func(on bool) { calls = append(calls, on) }

	s.syncWindowMaterial(app.Appearance{})
	s.syncWindowMaterial(app.Appearance{})
	if len(calls) != 1 || !calls[0] {
		t.Fatalf("default material calls = %v", calls)
	}
	s.syncWindowMaterial(app.Appearance{WindowMaterial: materialOff})
	s.syncWindowMaterial(app.Appearance{WindowMaterial: materialOff})
	if len(calls) != 2 || calls[1] {
		t.Fatalf("off material calls = %v", calls)
	}
	s.setWindowMaterial(true)
	s.syncWindowMaterial(app.Appearance{WindowMaterial: materialOff})
	if len(calls) != 4 || !calls[2] || calls[3] {
		t.Fatalf("reset and back off calls = %v", calls)
	}
}

func TestAppearancePageControls(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	tt.Click("外观")
	tt.Frame()
	if !tt.HasText("实时预览") {
		t.Fatalf("appearance page has no live preview: %v", tt.Texts())
	}
	reveal(t, tt, "界面密度")
	if err := tt.Click("界面密度 紧凑"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Appearance.Density == "compact" && s.settings.Appearance.Density == "compact"
	})

	reveal(t, tt, "窗口材质")
	if err := tt.Click("使用窗口材质"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Appearance.WindowMaterial == materialOff && s.settings.Appearance.WindowMaterial == materialOff
	})

	reveal(t, tt, "减少动效")
	if err := tt.Click("启用减少动效"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Appearance.ReduceMotion && s.settings.Appearance.ReduceMotion
	})
}

func TestAppearanceImportExportOffUIThread(t *testing.T) {
	s, _ := newShell(t)
	dir := t.TempDir()
	themePath := filepath.Join(dir, "exported.json")
	data, err := coretheme.ExportJSON(coretheme.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(themePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.json")

	// The window's UI thread runs posted work; a dialog blocks in native
	// code while that work drains. Calling the file picker under s.mu would
	// deadlock the whole app, so both entry points must leave the lock free.
	s.Post = func(fn func()) { go fn() }
	s.mu.Lock()
	s.PickThemeFile = func() (string, error) {
		done := make(chan struct{})
		s.post(func() { close(done) })
		select {
		case <-done:
			return themePath, nil
		case <-time.After(2 * time.Second):
			return "", errors.New("event loop blocked")
		}
	}
	s.SaveThemeFile = func(name string) (string, error) {
		done := make(chan struct{})
		s.post(func() { close(done) })
		select {
		case <-done:
			return out, nil
		case <-time.After(2 * time.Second):
			return "", errors.New("event loop blocked")
		}
	}
	s.importTheme()
	s.exportTheme(false)
	s.mu.Unlock()

	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		done := !s.appearanceUI.importing && !s.appearanceUI.exporting &&
			len(s.settings.CustomThemes) == 1 && s.appearanceUI.notice != ""
		bad := s.appearanceUI.noticeBad
		notice := s.appearanceUI.notice
		s.mu.Unlock()
		if done && !bad {
			if _, err := os.Stat(out); err == nil {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("import/export did not finish off the UI thread: notice=%q bad=%v", notice, bad)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAppearanceDeleteImportedTheme(t *testing.T) {
	s, tt := newShell(t)
	custom := customTheme(t)
	s.mu.Lock()
	s.settings.CustomThemes = []coretheme.ThemeDef{custom}
	ap := s.settings.Appearance
	ap.LightTheme, ap.DarkTheme, ap.EditorLightTheme = custom.ID, custom.ID, custom.ID
	s.settings.Appearance = ap
	st := s.settings
	s.mu.Unlock()
	if err := s.App.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.page == PageSettings })
	if err := tt.Click("外观"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	reveal(t, tt, "导入与导出")
	tt.Frame()
	label := "删除主题 " + custom.Name
	reveal(t, tt, label)
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	if len(s.settings.CustomThemes) != 1 {
		s.mu.Unlock()
		t.Fatal("theme was deleted without confirmation")
	}
	s.mu.Unlock()
	reveal(t, tt, "确认删除")
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && len(st.CustomThemes) == 0 && len(s.settings.CustomThemes) == 0 &&
			st.Appearance.LightTheme == "" && st.Appearance.DarkTheme == "" && st.Appearance.EditorLightTheme == ""
	})
}

func TestAppearanceResetClearsCustomThemes(t *testing.T) {
	s, tt := newShell(t)
	custom := customTheme(t)
	s.mu.Lock()
	s.settings.CustomThemes = []coretheme.ThemeDef{custom}
	ap := s.settings.Appearance
	ap.LightTheme, ap.DarkTheme = custom.ID, custom.ID
	s.settings.Appearance = ap
	st := s.settings
	s.mu.Unlock()
	if err := s.App.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.page == PageSettings })
	if err := tt.Click("外观"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	reveal(t, tt, "恢复默认外观")
	if err := tt.Click("恢复默认外观"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	if len(s.settings.CustomThemes) != 1 || !s.appearanceUI.confirmReset {
		s.mu.Unlock()
		t.Fatal("reset cleared themes without confirmation")
	}
	s.mu.Unlock()
	reveal(t, tt, "确认恢复")
	if err := tt.Click("确认恢复"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && len(st.CustomThemes) == 0 && len(s.settings.CustomThemes) == 0 &&
			st.Appearance == (app.Appearance{})
	})
}

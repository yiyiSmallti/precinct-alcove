package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termimage"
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
	quick    *quickDraft // the command the settings page edits

	// The terminals tell these from their input, outside the frame: keys
	// that typed text, and a copied text to replace on the clipboard.
	typed  atomic.Uint64
	copied atomic.Pointer[string]
}

// terminalDraft is what the settings page has not saved: the text being
// typed in its fields, and an imported config until the user takes it.
type terminalDraft struct {
	p           termconfig.Config
	imported    bool
	source, err string
	at          int // the group err is about
	color       int
	text, bad   map[string]string
	base        string
	light, dark *vterm.Theme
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
				t.err = tx("无法读取终端配置：") + describe(err)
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

func newTerminalDraft() *terminalDraft {
	return &terminalDraft{source: "Ghostty", text: map[string]string{}, bad: map[string]string{}}
}

// termColorKeys names the colors in the order of termColors.
var termColorKeys = strings.Fields("foreground background cursor-color cursor-text selection-background selection-foreground " +
	"search-background search-foreground search-selected-background search-selected-foreground " +
	"color0 color1 color2 color3 color4 color5 color6 color7 color8 color9 color10 color11 color12 color13 color14 color15")

func termColorLabels() []string {
	return []string{
		tx("前景"), tx("背景"), tx("光标"), tx("光标文字"), tx("选区背景"), tx("选区文字"),
		tx("搜索背景"), tx("搜索文字"), tx("当前匹配背景"), tx("当前匹配文字"),
		tx("黑"), tx("红"), tx("绿"), tx("黄"), tx("蓝"), tx("品红"), tx("青"), tx("白"),
		tx("亮黑"), tx("亮红"), tx("亮绿"), tx("亮黄"), tx("亮蓝"), tx("亮品红"), tx("亮青"), tx("亮白"),
	}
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
		if hex := termconfig.Hex(colors[termColorKeys[i]]); hex != "" {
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
			return light, dark, errors.New(tx("请选择主题库中的主题"))
		}
		th, err := vterm.GhosttyTheme(name)
		if err != nil {
			return light, dark, fmt.Errorf(tx("找不到主题「%s」，请重新选择"), name)
		}
		if i == 0 {
			light = th
		} else {
			dark = th
		}
	}
	return light, dark, nil
}

// fadeCursor makes th's cursor let its background through. MyGo's cursor is
// opaque, so it takes the color the two would mix to; where little of the
// cursor is left, the character under it keeps the color of text.
func fadeCursor(th *vterm.Theme, opacity float32) *vterm.Theme {
	if opacity >= 1 {
		return th
	}
	if th.Cursor == (ui.Color{}) {
		th.Cursor = th.Foreground
	}
	th.Cursor = th.Background.Mix(th.Cursor, opacity)
	if opacity < 0.5 {
		th.CursorText = th.Foreground
	}
	return th
}

// configureTerminal sets what the preferences say of a terminal to make.
// started takes the terminal once it is made.
func (s *Shell) configureTerminal(o *vterm.Options) (started func(*vterm.Terminal)) {
	p := s.termPrefs().active
	light, dark, _ := terminalBases(p)
	o.Theme, o.DarkTheme = fadeCursor(applyTermColors(light, p.Colors), p.CursorOpacity), fadeCursor(applyTermColors(dark, p.Colors), p.CursorOpacity)
	o.Font = vterm.Font{Family: orDefault(p.Font, s.settings.Appearance.CodeFont), Size: p.Size, LineHeight: p.Height, Weight: p.Weight}
	if !p.Ligatures {
		o.Font.Features = []string{"-calt", "-liga", "-clig"}
	}
	o.NoBlink = !p.Blink
	o.Cursor = map[string]vterm.CursorStyle{"bar": vterm.CursorBar, "underline": vterm.CursorUnderline}[p.Cursor]
	o.Scrollback = p.Scrollback()
	o.ImageLimit = termimage.StorageLimit
	o.ScrollMultiplier = vterm.ScrollMultiplier{Precision: p.Scroll, Discrete: 3 * p.Scroll}
	o.MinimumContrast = p.Contrast
	// MyGo takes a padding of zero both ways for its own, and a negative
	// one for none.
	o.Padding = vterm.Padding{X: p.PadX, Y: p.PadY}
	if o.Padding == (vterm.Padding{}) {
		o.Padding = vterm.Padding{X: -1, Y: -1}
	}
	if p.Copy {
		o.CopyOnSelect = vterm.CopyOnSelectClipboard
	}
	if p.RightPaste {
		o.RightClick = vterm.RightClickPaste
	}
	o.NoClipboardWrite = !p.ClipboardWrite
	o.OnCopy = s.terminalCopied
	var side func(ui.Modifiers, ui.Key) bool
	var term *vterm.Terminal
	if runtime.GOOS == "darwin" && p.Alt {
		if p.AltSide == "" {
			o.OptionAsAlt = true
		} else {
			side = optionSideKeys(p.AltSide, optionKeysDown, func(b []byte) { term.Send(b) })
		}
	}
	o.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
		if mods&(ui.Ctrl|ui.Super) == 0 && keyText(mods, key) != "" {
			s.terminalPrefs.typed.Add(1)
		}
		return side != nil && side(mods, key)
	}
	return func(t *vterm.Terminal) { term = t }
}

// terminalCopied has the next frame put a copy without its margin on the
// clipboard, where the terminal just wrote it whole.
func (s *Shell) terminalCopied(text string, by vterm.CopySource) {
	if by == vterm.CopyProgram || !s.termPrefs().active.TrimCopy {
		return
	}
	if trimmed := termconfig.TrimIndent(text); trimmed != text {
		s.terminalPrefs.copied.Store(&trimmed)
		if s.Post != nil {
			s.Post(func() {})
		}
	}
}

func (s *Shell) pickTermConfig(d *terminalDraft) {
	p, source := s.termPrefs().active, d.source
	if d.imported {
		p = d.p
	}
	p = p.Clone()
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
				d.err, d.at = tx(describe(err)), termLook
				return
			}
			next := newTerminalDraft()
			next.source, next.p, next.imported = source, p, true
			s.terminalPrefs.draft = next
		})
	}()
}

// checkShell reports why path cannot be the default shell.
func checkShell(path string) error {
	if runtime.GOOS == "windows" || path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New(tx("请输入可执行 Shell 的绝对路径，或留空使用系统默认值"))
	}
	return nil
}

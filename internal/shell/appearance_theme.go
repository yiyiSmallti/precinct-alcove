package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	coretheme "github.com/yiyiSmallti/precinct-alcove/internal/core/theme"
)

// codeLook is the editor and diff highlight part of a look.
type codeLook struct {
	theme                    *editor.Theme
	added, deleted, modified ui.Color
	text                     ui.Color
}

// lookForThemes builds (once) the theme and palette of an appearance with
// the user's imported themes available. lookFor keeps its old signature for
// callers that only need the built-ins.
func lookForThemes(ap app.Appearance, custom []coretheme.ThemeDef, dark bool) *look {
	appDef, named := appearanceTheme(ap, custom, dark)
	editorDef := appearanceEditorTheme(ap, custom, dark, appDef)
	key := appearanceLookKey(ap, dark, appDef, editorDef)
	if l, ok := looks.Load(key); ok {
		return l.(*look)
	}
	t, p := buildAppearanceLook(ap, dark, appDef, editorDef, !named)
	l, _ := looks.LoadOrStore(key, &look{theme: t, pal: p})
	return l.(*look)
}

func useThemeThemes(c *ui.Context, ap app.Appearance, custom []coretheme.ThemeDef) *palette {
	system := c.Theme().Dark
	dark := isDark(ap, system)
	stonesDark = dark
	if ap.ReduceMotion || c.Preferences().ReduceMotion {
		c.DisableAnimations()
	}
	l := lookForThemes(ap, custom, dark)
	c.SetTheme(l.theme)
	z := ap.Zoom
	if z == 0 {
		z = 1
	}
	if c.Zoom() != z {
		c.SetZoom(z)
	}
	pal := l.pal
	pal.vibrant = ap.WindowMaterial != "off" && c.Vibrancy() && dark == system
	if pal.vibrant {
		// The window's material shows through the ground's own warmth.
		c.Root().Background(l.pal.canvas.Alpha(0.72))
		// Keep both side columns legible while allowing Liquid Glass or Mica
		// to show through the sidebar surface.
		pal.sidebar = pal.canvas.Alpha(0.56)
	} else {
		// The page remains the reading surface. Side columns use a lighter
		// translucent layer over the same ground in non-material mode.
		pal.sidebar = pal.canvas.Alpha(0.86)
	}
	return &pal
}

func appearanceLookKey(ap app.Appearance, dark bool, appDef, editorDef coretheme.ThemeDef) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%d|%.3f|%s|%v|%v|%+v|%+v",
		institutionHex(ap), ap.CodeFont, ap.UIFont, ap.ChatFont, ap.EditorFont, ap.ChatFontSize,
		ap.ChatLineHeight, ap.Density, ap.ReduceMotion, dark, appDef, editorDef)
}

func appearanceTheme(ap app.Appearance, custom []coretheme.ThemeDef, dark bool) (coretheme.ThemeDef, bool) {
	id := ap.LightTheme
	if dark {
		id = ap.DarkTheme
	}
	return resolveAppearanceTheme(id, custom)
}

func appearanceEditorTheme(ap app.Appearance, custom []coretheme.ThemeDef, dark bool, appDef coretheme.ThemeDef) coretheme.ThemeDef {
	id := ap.EditorLightTheme
	if dark {
		id = ap.EditorDarkTheme
	}
	if strings.TrimSpace(id) == "" {
		return appDef
	}
	def, ok := resolveAppearanceTheme(id, custom)
	if !ok {
		return appDef
	}
	return def
}

// resolveAppearanceTheme returns a usable theme and whether the id named one;
// "" and an unknown id both fall back to 石青.
func resolveAppearanceTheme(id string, custom []coretheme.ThemeDef) (coretheme.ThemeDef, bool) {
	if strings.TrimSpace(id) == "" {
		return coretheme.Default(), false
	}
	def, ok := coretheme.Find(id, custom)
	if !ok {
		return coretheme.Default(), false
	}
	if prepared, err := coretheme.Prepare(def, def.Name); err == nil {
		def = prepared
	} else {
		return coretheme.Default(), false
	}
	return def, true
}

func buildAppearanceLook(ap app.Appearance, dark bool, appDef, editorDef coretheme.ThemeDef, isDefault bool) (*ui.Theme, palette) {
	hx := ui.Hex
	n := neutralsOfColors(appDef.Light)
	if dark {
		n = neutralsOfColors(appDef.Dark)
	}
	if isDefault || appDef.ID == coretheme.Default().ID {
		n = lightNeutrals
		if dark {
			n = darkNeutrals
		}
		isDefault = true
	}
	d := themeDerived(appDef, ap, isDefault)
	acc, on := d.light, d.onLight
	t := ui.LightTheme()
	if dark {
		acc, on = d.dark, d.onDark
		t = ui.DarkTheme()
	}
	ink := hx(n.ink)
	text := hx(n.ink)
	card, edge := hx(n.card), hx(n.line)
	if dark {
		edge = hx(n.lineStrong)
	}
	p := palette{
		content: hx(n.paper), card: card, edge: edge, canvas: hx(n.ground), sidebar: hx(n.ground),
		selected: text.Alpha(0.075), hover: text.Alpha(0.045),
		userMsg: hx(n.well), code: hx(n.well), hairline: hx(n.line),
		subtle: hx(n.ink3), avatar: hx(n.well),
		running: acc, waiting: hx(n.wait), done: hx(n.done), stopped: hx(n.stop),
		shadow: text.Alpha(0.06), lift: black.Alpha(0.18), term: hx(n.term), termText: hx(n.termInk),
		termEdge: edge,
		link:     acc, inkAccent: d.ink,
		btn: ink.Alpha(0.06), btnHover: ink.Alpha(0.095), btnPress: ink.Alpha(0.14),
		bevelHi: white.Alpha(0.95), bevelLo: text.Alpha(0.2),
		mono: ap.CodeFont, editorFont: orDefault(ap.EditorFont, ap.CodeFont), uiFont: ap.UIFont, chatFont: ap.ChatFont,
		reduceMotion: ap.ReduceMotion,
	}
	// The framework's own fields and drop-downs take the white face textField has.
	t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = p.content, p.card, p.btnHover, p.btnPress
	t.Border, t.Text, t.TextMuted = hx(n.lineStrong), text, hx(n.ink2)
	t.Accent, t.AccentText = acc, on
	t.AccentHover, t.AccentPressed = acc.Mix(black, 0.14), acc.Mix(black, 0.26)
	t.Warning, t.Success, t.Danger = p.waiting, p.done, hx(n.danger)
	p.waitEdge, p.waitFill = p.waiting.Alpha(0.45), p.waiting.Alpha(0.08)
	if dark {
		t.AccentHover, t.AccentPressed = acc.Mix(white, 0.14), acc.Mix(black, 0.1)
		p.selected, p.hover = text.Alpha(0.14), text.Alpha(0.06)
		p.btn, p.btnHover, p.btnPress = ink.Alpha(0.08), ink.Alpha(0.115), ink.Alpha(0.16)
		t.Surface, t.SurfaceHover, t.SurfacePressed = p.btn, p.btnHover, p.btnPress
		p.shadow, p.lift = black.Alpha(0.42), black.Alpha(0.55)
		p.waitEdge, p.waitFill = p.waiting.Alpha(0.55), p.waiting.Alpha(0.1)
		t.Scrollbar, t.ScrollbarWidth = white.Alpha(0.2), 5
		p.bevelHi, p.bevelLo = white.Alpha(0.32), white.Alpha(0.04)
	}
	ring := acc
	if d.ink {
		stone := derive(defaultInstitution)
		p.running = stone.light
		if dark {
			p.running = stone.dark
		}
		p.link, ring = p.running, p.running
	}
	t.Selection, t.Focus = ring.Alpha(0.22), ring.Alpha(0.5)
	t.Radius, t.FontSize, t.Font = 8, 13, ap.UIFont
	t.Spacing = densitySpacing(ap.Density)
	p.rowH, p.rowSmallH, p.boardRowH, p.rowPadV = densityRows(ap.Density)

	p.chatSize, p.userSize = chatSizes(ap.ChatFontSize)
	p.chatLead, p.userLead = chatLineHeights(ap.ChatLineHeight)
	cc := editorDef.EditorLight
	if dark {
		cc = editorDef.EditorDark
	}
	p.editor = codeLookFor(cc, t)
	if p.mono == "" {
		p.mono = "monospace"
	}
	mt := &markdown.Theme{
		FontSize: p.chatSize, Font: chatFamily(&p), LineHeight: p.chatLead,
		Link: p.link, CodeBlockBorder: p.edge, CodeFont: p.mono, CodeColors: p.editor.theme,
	}
	p.chartColors = chartPalette(p.running, dark)
	p.md = &markdown.Options{Theme: mt}
	return t, p
}

func neutralsOfColors(c coretheme.Colors) neutrals {
	return neutrals{
		ground: c.Ground, paper: c.Paper, card: c.Card, well: c.Well,
		line: c.Line, lineStrong: c.LineStrong, ink: c.Ink, ink2: c.InkMuted, ink3: c.InkSubtle,
		done: c.Done, wait: c.Waiting, danger: c.Danger, term: c.Term, termInk: c.TermInk, stop: c.Stopped,
	}
}

func themeDerived(def coretheme.ThemeDef, ap app.Appearance, isDefault bool) derived {
	if isDefault {
		return derive(institutionHex(ap))
	}
	lightHex, darkHex := def.Light.Accent, def.Dark.Accent
	if _, ok := parseHex(lightHex); !ok {
		lightHex = defaultInstitution
	}
	if _, ok := parseHex(darkHex); !ok {
		darkHex = "#7AAEE4"
	}
	if _, ok := parseHex(ap.Accent); ok {
		d := derive(ap.Accent)
		lightHex, darkHex = hexOf(d.light), hexOf(d.dark)
		lightHex = coretheme.FitContrast(lightHex, def.Light.Paper, 4.5)
		darkHex = coretheme.FitContrast(darkHex, def.Dark.Paper, 4.5)
		light, dark := ui.Hex(lightHex), ui.Hex(darkHex)
		return derived{light: light, dark: dark, onLight: onAccent(light), onDark: onAccent(dark), ink: d.ink}
	}
	lightHex = coretheme.FitContrast(lightHex, def.Light.Paper, 4.5)
	darkHex = coretheme.FitContrast(darkHex, def.Dark.Paper, 4.5)
	light, dark := ui.Hex(lightHex), ui.Hex(darkHex)
	_, sat, lum := toHSL(light)
	return derived{light: light, dark: dark, onLight: onAccent(light), onDark: onAccent(dark), ink: sat < 0.3 && lum < 0.22}
}

func densitySpacing(density string) float32 {
	switch density {
	case "compact":
		return 3
	case "roomy":
		return 5
	}
	return 4
}

func densityRows(density string) (rowH, rowSmallH, boardRowH, rowPadV float32) {
	switch density {
	case "compact":
		return 26, 24, 30, 8
	case "roomy":
		return 34, 32, 40, 16
	}
	return 30, 28, 34, 12
}

func chatSizes(size int) (reply, user float32) {
	reply = 13
	if size > 0 {
		reply = float32(min(max(size, 12), 28))
	}
	return reply, reply + 1
}

func chatLineHeights(lineHeight float32) (reply, user float32) {
	if lineHeight > 0 {
		reply = min(max(lineHeight, 1.2), 2.2)
		return reply, reply
	}
	return 1.5, 1.5
}

func codeLookFor(cc coretheme.CodeColors, t *ui.Theme) codeLook {
	et := editor.DefaultTheme(t)
	setColor := func(dst *ui.Color, value string) {
		if c, ok := parseHex(value); ok {
			*dst = c
		}
	}
	setColor(&et.Background, cc.Background)
	setColor(&et.Text, cc.Text)
	setColor(&et.LineNumber, cc.LineNumber)
	setColor(&et.ActiveLineNumber, cc.ActiveLineNumber)
	setColor(&et.ActiveLine, cc.ActiveLine)
	setColor(&et.Selection, cc.Selection)
	setColor(&et.InactiveSelection, cc.Selection)
	setColor(&et.Cursor, cc.Cursor)
	setColor(&et.Added, cc.Added)
	setColor(&et.Deleted, cc.Deleted)
	setColor(&et.Modified, cc.Modified)
	setToken := func(kind editor.TokenKind, value string) {
		setColor(&et.Tokens[kind].Color, value)
	}
	setToken(editor.TokenKeyword, cc.Tokens.Keyword)
	setToken(editor.TokenType, cc.Tokens.Type)
	setToken(editor.TokenFunction, cc.Tokens.Function)
	setToken(editor.TokenVariable, cc.Tokens.Variable)
	setToken(editor.TokenProperty, cc.Tokens.Property)
	setToken(editor.TokenConstant, cc.Tokens.Constant)
	setToken(editor.TokenNumber, cc.Tokens.Number)
	setToken(editor.TokenString, cc.Tokens.String)
	setToken(editor.TokenEscape, cc.Tokens.Escape)
	setToken(editor.TokenRegexp, cc.Tokens.Regexp)
	setToken(editor.TokenComment, cc.Tokens.Comment)
	setToken(editor.TokenOperator, cc.Tokens.Operator)
	setToken(editor.TokenPunctuation, cc.Tokens.Punctuation)
	setToken(editor.TokenTag, cc.Tokens.Tag)
	setToken(editor.TokenAttribute, cc.Tokens.Attribute)
	setToken(editor.TokenMeta, cc.Tokens.Meta)
	setToken(editor.TokenHeading, cc.Tokens.Heading)
	setToken(editor.TokenEmphasis, cc.Tokens.Emphasis)
	setToken(editor.TokenStrong, cc.Tokens.Strong)
	setToken(editor.TokenLink, cc.Tokens.Link)
	setToken(editor.TokenCode, cc.Tokens.Code)
	setToken(editor.TokenInserted, cc.Tokens.Inserted)
	setToken(editor.TokenDeleted, cc.Tokens.Deleted)
	setToken(editor.TokenInvalid, cc.Tokens.Invalid)
	return codeLook{theme: et, added: et.Added, deleted: et.Deleted, modified: et.Modified, text: et.Text}
}

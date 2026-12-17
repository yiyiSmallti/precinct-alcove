package shell

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// palette is the window's look beyond what ui.Theme names, after the
// Precinct design system. The window's ground is the system's material
// (Liquid Glass on macOS, Mica on Windows) or 石 where there is none; the
// sidebar lies on it, and the page is a sheet of paper, opaque so that
// reading is easy. Buttons come in the five levels of buttons.go, so that a
// page says what it is for before it is read. Color is kept for state
// (running, waiting on you, done, failed) and the institution's color for
// primary actions; the slips that wait on the
// user are the only things edged in metal. Settings → 外观 changes the
// mode, the institution's color, the code font, the effort control's look
// and the window's zoom.
type palette struct {
	pluginIcons map[string]string

	content  ui.Color // 纸: the sheet's paper
	card     ui.Color // a card on the sheet: paper in the light, a step over it in the dark
	edge     ui.Color // the line around a card or a block: a hairline, stronger in the dark
	canvas   ui.Color // 石: the window's ground where there is no material
	sidebar  ui.Color // the sidebar's ground where there is no material
	selected ui.Color // the chosen row in a list
	hover    ui.Color // a row under the pointer
	userMsg  ui.Color // the user's message bubble
	code     ui.Color // tool details
	hairline ui.Color // dividers between columns and rows
	subtle   ui.Color // the faintest text: times, counts
	running  ui.Color // a running task
	waiting  ui.Color // a task waiting on the user
	done     ui.Color // a finished task
	waitEdge ui.Color // the 藤黄 edge of what waits on the user: lit enough to read as amber in the dark
	waitFill ui.Color // the 藤黄 ground under it
	stopped  ui.Color // a task stopped before it was done: a neutral grey, no hue
	shadow   ui.Color // under a card that rests on the sheet
	lift     ui.Color // under a menu, a popover or a toast over the page
	avatar   ui.Color // a workspace's tile
	term     ui.Color // a command's output, as a terminal shows it
	termText ui.Color
	termEdge ui.Color // the line around a command's block, in the light and the dark alike
	link     ui.Color // links in replies: the accent, or 石青 when the accent is the ink

	// The flat fill of a button at rest, under the pointer and pressed.
	btn, btnHover, btnPress ui.Color
	// The metal edge of a slip: lit at its top left, in shade at its
	// bottom right.
	bevelHi, bevelLo ui.Color

	// inkAccent is an institution color that is ink (松烟): black on paper,
	// near white in the dark. What the accent would light (a link, the
	// agent at work in the browser, a glow under a button) takes 石青 then.
	inkAccent bool
	md        *markdown.Options // ordinary Markdown
	voice     *Shell            // the window composers take dictation for; nil outside one
	reply     *markdown.Options // conversation figures without a workspace file loader

	mono    string // the code font
	vibrant bool   // the side columns show the window's material
}

// displayFont is the serif of page titles, the new-task question, empty
// states and the wordmark: 思源宋体, with the system's Song as fallback.
const displayFont = "Noto Serif SC, Source Han Serif SC, Noto Serif CJK SC, Songti SC, STSong, SimSun, serif"

// white and black end the palette: the ground a transparent logo sits on, the
// knob of a switch, and the shade under what floats over the page. Colors are
// named here and called on through these, never written at the use.
var (
	white = ui.RGB(255, 255, 255)
	black = ui.RGB(0, 0, 0)
)

// fileTypeColors give the common kinds a tone of their own, so a list of
// changed files reads by kind at a glance; the rest stay quiet.
var fileTypeColors = map[string]ui.Color{
	"GO": ui.Hex("#00ADD8"), "TS": ui.Hex("#3178C6"), "TSX": ui.Hex("#3178C6"), "JS": ui.Hex("#C9A400"),
	"JSX": ui.Hex("#C9A400"), "MJS": ui.Hex("#C9A400"), "PY": ui.Hex("#3776AB"), "RS": ui.Hex("#CE422B"),
	"SWIFT": ui.Hex("#F05138"), "MD": ui.Hex("#6E7781"), "JSON": ui.Hex("#8A6D3B"), "YAML": ui.Hex("#CB171E"),
	"YML": ui.Hex("#CB171E"), "HTML": ui.Hex("#E34F26"), "CSS": ui.Hex("#663399"), "SQL": ui.Hex("#336791"),
	"SH": ui.Hex("#4EAA25"), "PNG": ui.Hex("#9B59B6"), "JPG": ui.Hex("#9B59B6"), "JPEG": ui.Hex("#9B59B6"),
	"SVG": ui.Hex("#9B59B6"), "GIF": ui.Hex("#9B59B6"), "WEBP": ui.Hex("#9B59B6"), "PDF": ui.Hex("#D93025"),
	"JAVA": ui.Hex("#B07219"), "KT": ui.Hex("#A97BFF"), "C": ui.Hex("#555555"), "H": ui.Hex("#555555"),
	"CPP": ui.Hex("#F34B7D"), "VUE": ui.Hex("#41B883"), "TOML": ui.Hex("#9C4221"),
	"CSV": ui.Hex("#217346"), "TSV": ui.Hex("#217346"), "XLSX": ui.Hex("#217346"), "XLS": ui.Hex("#217346"),
	"DOCX": ui.Hex("#2B579A"), "DOC": ui.Hex("#2B579A"), "TXT": ui.Hex("#6E7781"), "ZIP": ui.Hex("#8E6A3A"),
	"TGZ": ui.Hex("#8E6A3A"), "GZ": ui.Hex("#8E6A3A"), "MP4": ui.Hex("#D35400"), "MOV": ui.Hex("#D35400"),
	"MP3": ui.Hex("#D35400"), "WAV": ui.Hex("#D35400"), "SCSS": ui.Hex("#C6538C"), "RB": ui.Hex("#CC342D"),
	"PHP": ui.Hex("#777BB4"), "DOCKER": ui.Hex("#2496ED"), "GO MOD": ui.Hex("#00ADD8"), "GO SUM": ui.Hex("#00ADD8"),
	"ZSH": ui.Hex("#4EAA25"), "BASH": ui.Hex("#4EAA25"), "XML": ui.Hex("#8A6D3B"), "JSONL": ui.Hex("#8A6D3B"),
}

// neutrals are the design system's 石、纸、笺、线、墨 and the state pigments, in
// light or dark.
type neutrals struct {
	ground, paper, card, well, line, lineStrong, ink, ink2, ink3 string
	done, wait, danger, term, termInk, stop                      string
}

var (
	lightNeutrals = neutrals{"#ECEFEF", "#FCFDFD", "#FCFDFD", "#F2F5F5", "#DFE4E5", "#C8D0D2", "#172027", "#4D5961", "#69747B",
		"#1E7A52", "#9A5B00", "#C2361F", "#F5F7F7", "#243039", "#66707A"}
	darkNeutrals = neutrals{"#0E1215", "#161B1F", "#1D2429", "#101619", "#2E373E", "#3E4951", "#E3E9EC", "#A6B1B8", "#8C98A0",
		"#5CC08E", "#F0A242", "#F27C63", "#1B2227", "#D5DEE2", "#98A2AA"}
)

// defaultInstitution is 石青, the series' own color.
const defaultInstitution = "#1D5C99"

// institution is a preset institution color.
type institution struct{ name, hex string }

// institutions are the presets; the first is the default, stored as "".
var institutions = []institution{
	{"石青", defaultInstitution}, {"铜青", "#0F6E73"}, {"黛紫", "#5A3F8E"}, {"胭脂", "#9E2F4D"}, {"松烟", "#172027"},
}

// institutionHex is the institution color an appearance shows: its own
// "#rrggbb", or 石青 for "" and for the preset names older versions kept.
func institutionHex(ap app.Appearance) string {
	if _, ok := parseHex(ap.Accent); ok {
		return strings.ToUpper(ap.Accent)
	}
	return defaultInstitution
}

// derived is an institution color made fit for paper in light and dark,
// as the design system derives it.
type derived struct {
	light, dark     ui.Color
	onLight, onDark ui.Color
	ink             bool // 松烟 and the like: links take 石青
}

// derive darkens an institution color until it reads on light paper
// (contrast 4.5), lightens and calms it for dark paper (contrast 6.5),
// and picks the text that reads on each. 石青 keeps its documented dark.
func derive(hex string) derived {
	c, ok := parseHex(hex)
	if !ok {
		c = ui.Hex(defaultInstitution)
	}
	paperL, paperD := ui.Hex(lightNeutrals.paper), ui.Hex(darkNeutrals.paper)
	onInk := ui.Hex("#0B1722")
	h, s, l := toHSL(c)
	d := derived{ink: s < 0.3 && l < 0.22}
	light, adjusted := c, false
	for i := 0; contrast(light, paperL) < 4.5 && i < 100; i++ {
		l = math.Max(0, l-0.01)
		light, adjusted = fromHSL(h, s, l), true
	}
	d.light = light
	switch {
	case strings.EqualFold(hex, defaultInstitution) && !adjusted:
		d.dark = ui.Hex("#7AAEE4")
	case d.ink:
		d.dark = ui.Hex(darkNeutrals.ink)
	default:
		h2, s2, l2 := toHSL(light)
		s2, l2 = math.Min(s2, 0.72), math.Max(l2, 0.6)
		d.dark = fromHSL(h2, s2, l2)
		for i := 0; contrast(d.dark, paperD) < 6.5 && i < 100; i++ {
			l2 = math.Min(0.92, l2+0.01)
			d.dark = fromHSL(h2, s2, l2)
		}
	}
	d.onLight = ui.RGB(255, 255, 255)
	if contrast(d.onLight, d.light) < 4.5 {
		d.onLight = onInk
	}
	d.onDark = onInk
	if contrast(onInk, d.dark) < 4.5 {
		d.onDark = ui.RGB(255, 255, 255)
	}
	if d.ink {
		d.onDark = paperD
	}
	return d
}

// fill is a primary control's face: its ground, the words on it, and its
// hover and pressed grounds.
type fill struct{ bg, fg, hover, press ui.Color }

// fills keeps the face accentFill worked out for each accent.
var fills sync.Map // ui.Color → fill

// accentFill is the face of a primary control (a filled button, the send
// button): the theme's accent with its text. In the dark the accent is
// lightened to read as ink on the dark paper, and a fill of it with dark
// words looks washed out, so the fill takes the accent's own saturated tone
// with white words on it, at 4.5:1 or more. An ink accent (松烟) keeps its
// light face: it has no hue to saturate.
func accentFill(t *ui.Theme) fill {
	f := fill{t.Accent, t.AccentText, t.AccentHover, t.AccentPressed}
	if !t.Dark {
		return f
	}
	if v, ok := fills.Load(t.Accent); ok {
		return v.(fill)
	}
	h, sat, l := toHSL(t.Accent)
	if sat >= 0.3 {
		sat = math.Max(sat, 0.6)
		bg := fromHSL(h, sat, l)
		for i := 0; contrast(white, bg) < 4.5 && i < 100; i++ {
			l = math.Max(0, l-0.01)
			bg = fromHSL(h, sat, l)
		}
		f = fill{bg, white, bg.Mix(white, 0.1), bg.Mix(black, 0.18)}
	}
	fills.Store(t.Accent, f)
	return f
}

// luminance is a color's relative luminance, as WCAG defines it.
func luminance(c ui.Color) float64 {
	ch := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
}

// contrast is the WCAG contrast ratio of two colors.
func contrast(a, b ui.Color) float64 {
	x, y := luminance(a), luminance(b)
	return (math.Max(x, y) + 0.05) / (math.Min(x, y) + 0.05)
}

func toHSL(c ui.Color) (h, s, l float64) {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	l = (mx + mn) / 2
	if mx == mn {
		return 0, 0, l
	}
	d := mx - mn
	if l > 0.5 {
		s = d / (2 - mx - mn)
	} else {
		s = d / (mx + mn)
	}
	switch mx {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h * 60, s, l
}

func fromHSL(h, s, l float64) ui.Color {
	f := func(n float64) uint8 {
		k := math.Mod(n+h/30, 12)
		a := s * math.Min(l, 1-l)
		v := l - a*math.Max(-1, math.Min(k-3, math.Min(9-k, 1)))
		return uint8(math.Round(math.Max(0, math.Min(255, 255*v))))
	}
	return ui.RGB(f(0), f(8), f(4))
}

// parseHex reads a "#rrggbb" color.
func parseHex(s string) (ui.Color, bool) {
	var r, g, b uint8
	if len(s) != 7 || s[0] != '#' {
		return ui.Color{}, false
	}
	if _, err := fmt.Sscanf(strings.ToLower(s[1:]), "%02x%02x%02x", &r, &g, &b); err != nil {
		return ui.Color{}, false
	}
	return ui.RGB(r, g, b), true
}

func hexOf(c ui.Color) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

// onAccent is the text color that reads on a color.
func onAccent(c ui.Color) ui.Color {
	if contrast(ui.RGB(255, 255, 255), c) >= 4.5 {
		return ui.RGB(255, 255, 255)
	}
	return ui.Hex("#0B1722")
}

type look struct {
	theme *ui.Theme
	pal   palette
}

var looks sync.Map // look key → *look

// lookFor builds (once) the theme and palette of an appearance in light
// or dark.
func lookFor(ap app.Appearance, dark bool) *look {
	inst := institutionHex(ap)
	key := fmt.Sprintf("%s|%s|%v", inst, ap.CodeFont, dark)
	if l, ok := looks.Load(key); ok {
		return l.(*look)
	}
	hx := ui.Hex
	d := derive(inst)
	n, t := lightNeutrals, ui.LightTheme()
	acc, on := d.light, d.onLight
	ink := hx(n.ink)
	if dark {
		n, t = darkNeutrals, ui.DarkTheme()
		acc, on = d.dark, d.onDark
		ink = hx(n.ink)
	}
	text := hx(n.ink)
	card, edge := hx(n.paper), hx(n.line)
	if dark {
		// In the dark a card needs a face of its own: the same paper as the
		// page reads as no card at all, and its edge has to hold the step.
		card, edge = hx(n.card), hx(n.lineStrong)
	}
	p := palette{
		content: hx(n.paper), card: card, edge: edge, canvas: hx(n.ground), sidebar: hx(n.ground),
		selected: text.Alpha(0.075), hover: text.Alpha(0.045),
		userMsg: hx(n.well), code: hx(n.well), hairline: hx(n.line),
		subtle: hx(n.ink3), avatar: hx(n.well),
		running: acc, waiting: hx(n.wait), done: hx(n.done), stopped: hx(n.stop),
		shadow: text.Alpha(0.09), lift: ui.RGBA(0, 0, 0, 0.18), term: hx(n.term), termText: hx(n.termInk),
		termEdge: edge,
		link:     acc, inkAccent: d.ink,
		btn: ink.Alpha(0.06), btnHover: ink.Alpha(0.095), btnPress: ink.Alpha(0.14),
		bevelHi: white.Alpha(0.95), bevelLo: text.Alpha(0.2),
		mono: ap.CodeFont,
	}
	t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = p.content, p.btn, p.btnHover, p.btnPress
	t.Border, t.Text, t.TextMuted = hx(n.lineStrong), text, hx(n.ink2)
	t.Accent, t.AccentText = acc, on
	t.AccentHover, t.AccentPressed = acc.Mix(black, 0.14), acc.Mix(black, 0.26)
	t.Warning, t.Success, t.Danger = p.waiting, p.done, hx(n.danger)
	p.waitEdge, p.waitFill = p.waiting.Alpha(0.45), p.waiting.Alpha(0.08)
	if dark {
		t.AccentHover, t.AccentPressed = acc.Mix(white, 0.14), acc.Mix(black, 0.1)
		// The chosen row has to hold against the dark ground at a glance.
		p.selected, p.hover = text.Alpha(0.14), text.Alpha(0.06)
		p.btn, p.btnHover, p.btnPress = ink.Alpha(0.08), ink.Alpha(0.115), ink.Alpha(0.16)
		t.Surface, t.SurfaceHover, t.SurfacePressed = p.btn, p.btnHover, p.btnPress
		p.shadow, p.lift = ui.RGBA(0, 0, 0, 0.42), ui.RGBA(0, 0, 0, 0.55)
		// Over the dark paper 藤黄 is bright already: the edge takes a little
		// more of it than in the light, enough to read as amber without
		// glaring round the slip.
		p.waitEdge, p.waitFill = p.waiting.Alpha(0.55), p.waiting.Alpha(0.1)
		// Thin, quiet thumbs: the dark theme's own are a heavy grey bar.
		t.Scrollbar, t.ScrollbarWidth = white.Alpha(0.2), 5
		p.bevelHi, p.bevelLo = white.Alpha(0.32), white.Alpha(0.04)
	}
	// What is at work is lit in the institution's color: a task's spinner,
	// a device online, the accent the user picked, so a custom color is the
	// window's color everywhere and not only on its buttons. Ink has no hue
	// to light anything with: an ink accent's work, links and ring take 石青.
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
	t.Radius, t.FontSize, t.Font = 8, 13, ""
	p.md = &markdown.Options{Theme: &markdown.Theme{Link: p.link, CodeBlockBorder: p.edge}}
	if p.mono == "" {
		p.mono = "monospace"
	}
	l, _ := looks.LoadOrStore(key, &look{theme: t, pal: p})
	return l.(*look)
}

// isDark reports whether an appearance shows dark, given the system's.
func isDark(ap app.Appearance, system bool) bool {
	switch ap.Mode {
	case "light":
		return false
	case "dark":
		return true
	}
	return system
}

// useTheme switches the frame to the user's look and returns its palette.
// Over a window material (Liquid Glass on macOS, Mica on Windows) the root
// stays clear, so the sidebar shows it, while the look's mode is the
// system's (the material follows the system).
func useTheme(c *ui.Context, ap app.Appearance) *palette {
	system := c.Theme().Dark
	dark := isDark(ap, system)
	stonesDark = dark
	l := lookFor(ap, dark)
	c.SetTheme(l.theme)
	z := ap.Zoom
	if z == 0 {
		z = 1
	}
	if c.Zoom() != z {
		c.SetZoom(z)
	}
	pal := l.pal
	pal.vibrant = c.Vibrancy() && dark == system
	if pal.vibrant {
		c.Root().Background(ui.Transparent)
	}
	return &pal
}

func icon(shapes string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + shapes + `</svg>`))
}

// Icons, drawn in the text color.
var (
	icPlus     = icon(`<path d="M12 5v14M5 12h14"/>`)
	icMinus    = icon(`<path d="M5 12h14"/>`)
	icFolder   = icon(`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`)
	icChevron  = icon(`<path d="m7 10 5 5 5-5"/>`)
	icGear     = icon(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1.1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1.1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8V9a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z"/>`)
	icPuzzle   = icon(`<path d="M10 4a2 2 0 1 1 4 0v1h3a1 1 0 0 1 1 1v3h1a2 2 0 1 1 0 4h-1v4a1 1 0 0 1-1 1h-4v-1a2 2 0 1 0-4 0v1H5a1 1 0 0 1-1-1v-4h1a2 2 0 1 0 0-4H4V6a1 1 0 0 1 1-1h5z"/>`)
	icMic      = icon(`<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5.5 11.5a6.5 6.5 0 0 0 13 0M12 18v3"/>`)
	icStop     = icon(`<rect x="7" y="7" width="10" height="10" rx="1.5" fill="currentColor" stroke="none"/>`)
	icSend     = icon(`<path d="M12 18V6M7 11l5-5 5 5"/>`)
	icClip     = icon(`<path d="m20 11.5-8.2 8.2a5 5 0 0 1-7.1-7.1l8.6-8.6a3.4 3.4 0 0 1 4.8 4.8l-8.6 8.6a1.7 1.7 0 0 1-2.4-2.4l7.9-7.9"/>`)
	icCheck    = icon(`<path d="m5 12 4.5 4.5L19 7"/>`)
	icX        = icon(`<path d="M6 6l12 12M18 6 6 18"/>`)
	icCloud    = icon(`<path d="M7 18a4.5 4.5 0 0 1-.6-9A6 6 0 0 1 18 8.5a4.5 4.5 0 0 1-.5 9.5z"/>`)
	icBoard    = icon(`<rect x="4" y="4" width="16" height="16" rx="3"/><path d="M10 4v16M15 4v10"/>`)
	icChat     = icon(`<path d="M5 18.5V6a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H8.5z"/>`)
	icMore     = icon(`<circle cx="6" cy="12" r="1" fill="currentColor"/><circle cx="12" cy="12" r="1" fill="currentColor"/><circle cx="18" cy="12" r="1" fill="currentColor"/>`)
	icList     = icon(`<rect x="4" y="4" width="16" height="16" rx="3"/><path d="M8 9h8M8 13h8M8 17h5"/>`)
	icInbox    = icon(`<path d="M4 13h4l1.5 2.5h5L16 13h4"/><path d="M5.5 6.5 4 13v5a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-5l-1.5-6.5a1 1 0 0 0-1-.8H6.5a1 1 0 0 0-1 .8z"/>`)
	icFile     = icon(`<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/>`)
	icPin      = icon(`<path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16h14v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/>`)
	icTerminal = icon(`<path d="m5 8 4 4-4 4M12 17h7"/>`)
	icImage    = icon(`<rect x="3.5" y="5" width="17" height="14" rx="2.5"/><circle cx="9" cy="10" r="1.6"/><path d="m4 17 5-4.5 4 3.5 3-2.5 4 3.5"/>`)
	icGlobe    = icon(`<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3a14 14 0 0 1 0 18M12 3a14 14 0 0 0 0 18"/>`)
	icBack     = icon(`<path d="m15 18-6-6 6-6"/>`)
	icForward  = icon(`<path d="m9 18 6-6-6-6"/>`)
	icReload   = icon(`<path d="M20 11a8 8 0 1 0-2.3 5.7"/><path d="M20 4v7h-7"/>`)
	icDevice   = icon(`<rect x="3" y="4" width="18" height="13" rx="2"/><path d="M12 17v3M8 20h8"/>`)
	icPanel    = icon(`<rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M15 4v16"/>`)
	icSidebar  = icon(`<rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M9 4v16"/>`)
	icHide     = icon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M15 4v16M8 10l2 2-2 2"/>`)
	icClose    = icon(`<path d="M6 6l12 12M18 6 6 18"/>`)
	icAlert    = icon(`<path d="M12 4 2.5 20h19z"/><path d="M12 10v4M12 17h.01"/>`)
	icBranch   = icon(`<circle cx="7" cy="6" r="2"/><circle cx="7" cy="18" r="2"/><circle cx="17" cy="6" r="2"/><path d="M7 8v8M17 8v2a4 4 0 0 1-4 4H7"/>`)
	icBolt     = icon(`<path d="M13 3 5 14h6l-1 7 8-11h-6z"/>`)
	icShield   = icon(`<path d="M12 3 5 6v6c0 4.2 2.9 7.6 7 9 4.1-1.4 7-4.8 7-9V6z"/>`)
	icModel    = icon(`<rect x="4" y="4" width="16" height="16" rx="4"/><path d="M9 12h6M12 9v6"/>`)
	icCode     = icon(`<path d="m8 7-5 5 5 5M16 7l5 5-5 5"/>`)
	icCopy     = icon(`<rect x="9" y="9" width="11" height="11" rx="2.5"/><path d="M15 6.5V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h.5"/>`)

	// The kinds of a task's steps, on the thread of its work.
	icRead    = icon(`<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5M9 13h6M9 17h4"/>`)
	icPencil  = icon(`<path d="M4 20h4L19 9a2.8 2.8 0 0 0-4-4L4 16z"/><path d="m13.5 6.5 4 4"/>`)
	icNewFile = icon(`<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5M12 11v6M9 14h6"/>`)
	icSearch  = icon(`<circle cx="11" cy="11" r="6.5"/><path d="m20 20-4.2-4.2"/>`)
	icAgent   = icon(`<circle cx="12" cy="5.5" r="2.5"/><circle cx="5.5" cy="18.5" r="2.5"/><circle cx="18.5" cy="18.5" r="2.5"/><path d="M12 8v3.5M12 11.5 6.8 16.3M12 11.5l5.2 4.8"/>`)
	icPerson  = icon(`<circle cx="12" cy="8" r="3.5"/><path d="M5 20a7 7 0 0 1 14 0"/>`)
	icPointer = icon(`<path d="m5 3 14 7-6 2-2 6z"/>`)
	icBulb    = icon(`<path d="M9 18h6M10 21h4"/><path d="M12 3a6 6 0 0 0-3.6 10.8c.7.6 1.1 1.3 1.1 2.2h5c0-.9.4-1.6 1.1-2.2A6 6 0 0 0 12 3z"/>`)
	icFold    = icon(`<path d="M4 12h16M9 4l3 3 3-3M9 20l3-3 3 3"/>`)

	// The window's own.
	icCompose = icon(`<path d="M11 4H6a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-5"/><path d="M18.4 2.6a2 2 0 0 1 3 3L12 15l-4 1 1-4z"/>`)
	icOpen    = icon(`<path d="M7 17 17 7M9 7h8v8"/>`)
	icHome    = icon(`<path d="M4 11 12 4l8 7v8a1 1 0 0 1-1 1h-4v-6h-6v6H5a1 1 0 0 1-1-1z"/>`)
	// icPlug is an MCP server: what plugs tools in.
	icPlug    = icon(`<path d="M9 2v6M15 2v6M6 8h12v3a6 6 0 0 1-12 0V8zM12 17v5"/>`)
	icSparkle = icon(`<path d="M12 3c.6 4.4 2.6 6.4 7 7-4.4.6-6.4 2.6-7 7-.6-4.4-2.6-6.4-7-7 4.4-.6 6.4-2.6 7-7z"/>`)
)

// stepIcon is the mark of a tool call on the thread of a task's work.
func stepIcon(tool string) *ui.SVG {
	switch toolVerb(tool) {
	case "运行命令":
		return icTerminal
	case "读取文件":
		return icRead
	case "写入文件":
		return icNewFile
	case "修改文件":
		return icPencil
	case "查看目录":
		return icFolder
	case "搜索":
		return icSearch
	case "子代理":
		return icAgent
	case "点击", "输入", "按键", "滚动页面":
		return icPointer
	}
	if strings.HasPrefix(strings.ToLower(tool), "browser_") || toolVerb(tool) == "访问网页" {
		return icGlobe
	}
	return icSparkle
}

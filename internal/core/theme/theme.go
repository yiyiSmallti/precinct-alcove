// Package theme holds Alcove's appearance theme format, its built-in theme
// library, contrast checks and importers for external theme files.
package theme

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
)

func tx(source string) string { return i18n.T(source) }

// Version is the theme JSON format version Alcove writes.
const Version = 1

// ThemeDef is one complete theme: a palette for each mode and the code
// highlight colors used by editors and diffs.
type ThemeDef struct {
	Version     int        `json:"version,omitempty"`
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Base        string     `json:"base,omitempty"`
	Light       Colors     `json:"light"`
	Dark        Colors     `json:"dark"`
	EditorLight CodeColors `json:"editorLight,omitempty"`
	EditorDark  CodeColors `json:"editorDark,omitempty"`
}

// Colors are the semantic colors of one mode. The fields are deliberately
// named after what they paint rather than after a particular widget.
type Colors struct {
	Ground     string `json:"ground"`
	Paper      string `json:"paper"`
	Card       string `json:"card"`
	Well       string `json:"well"`
	Line       string `json:"line"`
	LineStrong string `json:"lineStrong"`
	Ink        string `json:"ink"`
	InkMuted   string `json:"inkMuted"`
	InkSubtle  string `json:"inkSubtle"`
	Done       string `json:"done"`
	Waiting    string `json:"waiting"`
	Danger     string `json:"danger"`
	Term       string `json:"term"`
	TermInk    string `json:"termInk"`
	Stopped    string `json:"stopped"`
	Accent     string `json:"accent"`
}

// CodeColors is one editor and diff highlight theme.
type CodeColors struct {
	Background       string      `json:"background"`
	Text             string      `json:"text"`
	LineNumber       string      `json:"lineNumber"`
	ActiveLineNumber string      `json:"activeLineNumber"`
	ActiveLine       string      `json:"activeLine"`
	Selection        string      `json:"selection"`
	Cursor           string      `json:"cursor"`
	Added            string      `json:"added"`
	Deleted          string      `json:"deleted"`
	Modified         string      `json:"modified"`
	Tokens           TokenColors `json:"tokens"`
}

// TokenColors color the kinds of syntax tokens an editor highlights.
type TokenColors struct {
	Keyword     string `json:"keyword"`
	Type        string `json:"type"`
	Function    string `json:"function"`
	Variable    string `json:"variable"`
	Property    string `json:"property"`
	Constant    string `json:"constant"`
	Number      string `json:"number"`
	String      string `json:"string"`
	Escape      string `json:"escape"`
	Regexp      string `json:"regexp"`
	Comment     string `json:"comment"`
	Operator    string `json:"operator"`
	Punctuation string `json:"punctuation"`
	Tag         string `json:"tag"`
	Attribute   string `json:"attribute"`
	Meta        string `json:"meta"`
	Heading     string `json:"heading"`
	Emphasis    string `json:"emphasis"`
	Strong      string `json:"strong"`
	Link        string `json:"link"`
	Code        string `json:"code"`
	Inserted    string `json:"inserted"`
	Deleted     string `json:"tokenDeleted"`
	Invalid     string `json:"invalid"`
}

// NormalizeHex reads #rgb, #rgba, #rrggbb, #rrggbbaa or the same without the hash
// and returns #rrggbb in lower case. The alpha channel is dropped because
// theme colors paint opaque surfaces.
func NormalizeHex(value string) (string, bool) {
	s := strings.TrimSpace(value)
	s = strings.TrimPrefix(s, "#")
	s = strings.TrimPrefix(s, "0x")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) == 4 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) == 8 {
		s = s[:6]
	}
	if len(s) != 6 {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return "", false
		}
	}
	return "#" + strings.ToLower(s), true
}

// parseHexRGBA reads the same forms as NormalizeHex but keeps the alpha
// channel: #rgb, #rgba, #rrggbb, #rrggbbaa (with or without a leading hash or
// 0x). alpha is 0..1.
func parseHexRGBA(value string) (r, g, b uint8, alpha float64, ok bool) {
	s := strings.TrimSpace(value)
	s = strings.TrimPrefix(s, "#")
	s = strings.TrimPrefix(s, "0x")
	nibble := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		default:
			return 0, false
		}
	}
	doubled := func(c byte) (uint8, bool) {
		v, good := nibble(c)
		if !good {
			return 0, false
		}
		return v * 17, true
	}
	switch len(s) {
	case 3, 4:
		var channels [3]uint8
		for i := 0; i < 3; i++ {
			v, good := doubled(s[i])
			if !good {
				return 0, 0, 0, 0, false
			}
			channels[i] = v
		}
		alpha = 1
		if len(s) == 4 {
			v, good := doubled(s[3])
			if !good {
				return 0, 0, 0, 0, false
			}
			alpha = float64(v) / 255
		}
		return channels[0], channels[1], channels[2], alpha, true
	case 6, 8:
		var channels [3]uint8
		for i := 0; i < 3; i++ {
			hi, good := nibble(s[i*2])
			if !good {
				return 0, 0, 0, 0, false
			}
			lo, good := nibble(s[i*2+1])
			if !good {
				return 0, 0, 0, 0, false
			}
			channels[i] = hi*16 + lo
		}
		alpha = 1
		if len(s) == 8 {
			hi, good := nibble(s[6])
			if !good {
				return 0, 0, 0, 0, false
			}
			lo, good := nibble(s[7])
			if !good {
				return 0, 0, 0, 0, false
			}
			alpha = float64(hi*16+lo) / 255
		}
		return channels[0], channels[1], channels[2], alpha, true
	}
	return 0, 0, 0, 0, false
}

// compositeOver blends fg over an opaque bg using fg's alpha channel and
// returns an opaque #rrggbb color. A fully transparent fg yields bg itself.
func compositeOver(fg, bg string) (string, bool) {
	fr, fgGreen, fb, alpha, ok := parseHexRGBA(fg)
	if !ok {
		return "", false
	}
	br, bgGreen, bb, ok := rgb(bg)
	if !ok {
		return "", false
	}
	if alpha >= 1 {
		return hexOf(fr, fgGreen, fb), true
	}
	if alpha <= 0 {
		return hexOf(br, bgGreen, bb), true
	}
	blend := func(f, b uint8) uint8 {
		return uint8(math.Round(float64(b) + (float64(f)-float64(b))*alpha))
	}
	return hexOf(blend(fr, br), blend(fgGreen, bgGreen), blend(fb, bb)), true
}

func rgb(hex string) (r, g, b uint8, ok bool) {
	h, ok := NormalizeHex(hex)
	if !ok {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(h[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return uint8(v >> 16), uint8(v >> 8), uint8(v), true
}

func hexOf(r, g, b uint8) string { return fmt.Sprintf("#%02x%02x%02x", r, g, b) }

// Luminance returns a color's WCAG relative luminance.
func Luminance(hex string) float64 {
	r, g, b, ok := rgb(hex)
	if !ok {
		return 0
	}
	channel := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(r) + 0.7152*channel(g) + 0.0722*channel(b)
}

// Contrast returns the WCAG contrast ratio of two colors.
func Contrast(a, b string) float64 {
	x, y := Luminance(a), Luminance(b)
	return (math.Max(x, y) + 0.05) / (math.Min(x, y) + 0.05)
}

// Mix blends a toward b by amount (0..1) in sRGB.
func Mix(a, b string, amount float64) string {
	ar, ag, ab, aok := rgb(a)
	br, bg, bb, bok := rgb(b)
	if !aok || !bok {
		return a
	}
	amount = math.Max(0, math.Min(1, amount))
	lerp := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*amount)) }
	return hexOf(lerp(ar, br), lerp(ag, bg), lerp(ab, bb))
}

// FitContrast moves fg toward black or white until it reads against bg at
// min:1. A color that already passes is returned unchanged.
func FitContrast(fg, bg string, min float64) string {
	f, ok := NormalizeHex(fg)
	b, ok2 := NormalizeHex(bg)
	if !ok || !ok2 || Contrast(f, b) >= min {
		return f
	}
	black, white := "#000000", "#ffffff"
	target := white
	if Contrast(black, b) > Contrast(white, b) {
		target = black
	}
	best := f
	bestRatio := Contrast(f, b)
	for i := 1; i <= 50; i++ {
		next := Mix(f, target, float64(i)/50)
		ratio := Contrast(next, b)
		if ratio > bestRatio {
			best, bestRatio = next, ratio
		}
		if ratio >= min {
			return next
		}
	}
	return best
}

// OnColor returns the text color that reads on a filled surface. White is
// preferred, then the dark ink; a mid-tone surface where neither reaches
// 4.5:1 falls back to black, which always clears white's opposite extreme.
func OnColor(bg string) string {
	if Contrast("#ffffff", bg) >= 4.5 {
		return "#ffffff"
	}
	if Contrast("#0b1722", bg) >= 4.5 {
		return "#0b1722"
	}
	return "#000000"
}

// IsDark reports whether a background reads as a dark surface.
func IsDark(bg string) bool { return Luminance(bg) < 0.38 }

// NormalizeID makes a stable theme identifier from a name or file name.
func NormalizeID(value string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(value)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		return "imported-theme"
	}
	return id
}

// Clone returns an independent copy. ThemeDef is made of values, so the
// copy keeps future callers from sharing a slice-backed field if one is
// added later.
func (d ThemeDef) Clone() ThemeDef { return d }

// Prepare fills missing fields, normalizes every color and repairs contrast
// so an imported theme is usable in both modes. Truly incomplete input is
// rejected with an error.
func Prepare(def ThemeDef, nameHint string) (ThemeDef, error) {
	def.Version = Version
	def.Name = strings.TrimSpace(def.Name)
	if def.Name == "" {
		def.Name = strings.TrimSpace(nameHint)
	}
	if def.Name == "" {
		return ThemeDef{}, fmt.Errorf("%s", tx("主题缺少名称"))
	}
	def.ID = NormalizeID(orDefault(def.ID, def.Name))
	if def.Base != "light" && def.Base != "dark" {
		def.Base = ""
	}
	if def.Base == "" {
		if !colorsEmpty(def.Dark) {
			def.Base = "dark"
		} else {
			def.Base = "light"
		}
	}
	if colorsEmpty(def.Light) && colorsEmpty(def.Dark) {
		return ThemeDef{}, fmt.Errorf("%s", tx("主题没有配色"))
	}
	if !colorsEmpty(def.Light) && !validCoreColors(def.Light) {
		return ThemeDef{}, fmt.Errorf("%s", tx("浅色主题缺少有效的 paper、ink 或 accent"))
	}
	if !colorsEmpty(def.Dark) && !validCoreColors(def.Dark) {
		return ThemeDef{}, fmt.Errorf("%s", tx("深色主题缺少有效的 paper、ink 或 accent"))
	}
	fallback := Default()
	if colorsEmpty(def.Light) {
		def.Light = fallback.Light
		def.Light.Accent = firstValid(def.Dark.Accent, def.Light.Accent)
	}
	if colorsEmpty(def.Dark) {
		def.Dark = fallback.Dark
		def.Dark.Accent = firstValid(def.Light.Accent, def.Dark.Accent)
	}
	def.Light = completeColors(def.Light, false, fallback.Light)
	def.Dark = completeColors(def.Dark, true, fallback.Dark)
	if def.EditorLight == (CodeColors{}) {
		def.EditorLight = derivedCodeColors(def.Light, false, TokenColors{})
	} else {
		def.EditorLight = completeCode(def.EditorLight, def.Light, false, TokenColors{})
	}
	if def.EditorDark == (CodeColors{}) {
		def.EditorDark = derivedCodeColors(def.Dark, true, TokenColors{})
	} else {
		def.EditorDark = completeCode(def.EditorDark, def.Dark, true, TokenColors{})
	}
	return def, nil
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func firstValid(values ...string) string {
	for _, v := range values {
		if _, ok := NormalizeHex(v); ok {
			return v
		}
	}
	return ""
}

func colorsEmpty(c Colors) bool { return c == (Colors{}) }

func validCoreColors(c Colors) bool {
	for _, v := range []string{c.Paper, c.Ink, c.Accent} {
		if _, ok := NormalizeHex(v); !ok {
			return false
		}
	}
	return true
}

func normalizeColors(c Colors) (Colors, bool) {
	fields := []*string{
		&c.Ground, &c.Paper, &c.Card, &c.Well, &c.Line, &c.LineStrong,
		&c.Ink, &c.InkMuted, &c.InkSubtle, &c.Done, &c.Waiting, &c.Danger,
		&c.Term, &c.TermInk, &c.Stopped, &c.Accent,
	}
	for _, f := range fields {
		if *f == "" {
			continue
		}
		v, ok := NormalizeHex(*f)
		if !ok {
			return c, false
		}
		*f = v
	}
	return c, true
}

// completeColors fills every missing semantic color, then makes sure the
// text and state colors read against the surfaces they paint.
func completeColors(c Colors, dark bool, fallback Colors) Colors {
	if v, ok := NormalizeHex(c.Paper); ok {
		c.Paper = v
	} else {
		c.Paper = fallback.Paper
	}
	if v, ok := NormalizeHex(c.Ink); ok {
		c.Ink = v
	} else {
		c.Ink = fallback.Ink
	}
	if v, ok := NormalizeHex(c.Accent); ok {
		c.Accent = v
	} else {
		c.Accent = fallback.Accent
	}
	if c.Ground == "" {
		if dark {
			c.Ground = Mix(c.Paper, "#000000", 0.42)
		} else {
			c.Ground = Mix(c.Paper, c.Ink, 0.07)
		}
	}
	if c.Card == "" {
		if dark {
			c.Card = Mix(c.Paper, c.Ink, 0.055)
		} else {
			c.Card = c.Paper
		}
	}
	if c.Well == "" {
		c.Well = Mix(c.Paper, c.Ground, 0.45)
	}
	if c.Line == "" {
		c.Line = Mix(c.Paper, c.Ink, 0.13)
	}
	if c.LineStrong == "" {
		c.LineStrong = Mix(c.Paper, c.Ink, 0.24)
	}
	if c.InkMuted == "" {
		c.InkMuted = Mix(c.Ink, c.Paper, 0.3)
	}
	if c.InkSubtle == "" {
		c.InkSubtle = Mix(c.Ink, c.Paper, 0.42)
	}
	if v, ok := NormalizeHex(c.Done); ok {
		c.Done = v
	} else {
		c.Done = fallback.Done
	}
	if v, ok := NormalizeHex(c.Waiting); ok {
		c.Waiting = v
	} else {
		c.Waiting = fallback.Waiting
	}
	if v, ok := NormalizeHex(c.Danger); ok {
		c.Danger = v
	} else {
		c.Danger = fallback.Danger
	}
	if v, ok := NormalizeHex(c.Term); ok {
		c.Term = v
	} else {
		c.Term = fallback.Term
	}
	if v, ok := NormalizeHex(c.TermInk); ok {
		c.TermInk = v
	} else {
		c.TermInk = fallback.TermInk
	}
	if v, ok := NormalizeHex(c.Stopped); ok {
		c.Stopped = v
	} else {
		c.Stopped = fallback.Stopped
	}
	c, ok := normalizeColors(c)
	if !ok {
		return fallback
	}
	// Ink is the text of the main reading surface (Paper), so fit it there
	// first. A theme may have a card, well or sidebar from the opposite
	// mode (a light editor with a dark sidebar is legal in VS Code); one
	// ink cannot read on both, so pull those surfaces back toward Paper
	// until Ink is readable on them instead of washing Ink out on Paper.
	c.Ink = FitContrast(c.Ink, c.Paper, 4.5)
	c.Card = fitSurfaceToward(c.Card, c.Ink, c.Paper, 4.5)
	c.Well = fitSurfaceToward(c.Well, c.Ink, c.Paper, 4.5)
	c.Ground = fitSurfaceToward(c.Ground, c.Ink, c.Paper, 4.5)
	c.InkMuted = fitContrastAll(c.InkMuted, []string{c.Paper, c.Card, c.Well}, 4.5)
	c.InkSubtle = fitContrastAll(c.InkSubtle, []string{c.Paper, c.Card, c.Well}, 4.5)
	c.Done = fitContrastAll(c.Done, []string{c.Paper, c.Card, c.Well}, 4.5)
	c.Waiting = fitContrastAll(c.Waiting, []string{c.Paper, c.Card, c.Well}, 4.5)
	c.Danger = fitContrastAll(c.Danger, []string{c.Paper, c.Card, c.Well}, 4.5)
	c.Stopped = fitContrastAll(c.Stopped, []string{c.Paper, c.Card, c.Well}, 4.5)
	c.Accent = fitContrastAll(c.Accent, []string{c.Paper, c.Card}, 4.5)
	c.TermInk = FitContrast(c.TermInk, c.Term, 4.5)
	return c
}

// fitContrastAll moves fg toward black or white until it reads against every
// background at min:1, keeping the smallest move that does. Fitting each
// background in turn can undo an earlier fit when the surfaces are close to
// the light/dark boundary.
func fitContrastAll(fg string, bgs []string, min float64) string {
	f, ok := NormalizeHex(fg)
	if !ok {
		return fg
	}
	minRatio := func(c string) float64 {
		r := math.Inf(1)
		for _, bg := range bgs {
			if v := Contrast(c, bg); v < r {
				r = v
			}
		}
		return r
	}
	if minRatio(f) >= min {
		return f
	}
	best, bestRatio := f, minRatio(f)
	for _, target := range []string{"#000000", "#ffffff"} {
		for i := 1; i <= 100; i++ {
			next := Mix(f, target, float64(i)/100)
			r := minRatio(next)
			if r > bestRatio {
				best, bestRatio = next, r
			}
			if r >= min {
				return next
			}
		}
	}
	return best
}

// fitSurfaceToward moves surface toward toward until ink reads on it at min,
// leaving it alone when it already does. toward must already pass ink.
func fitSurfaceToward(surface, ink, toward string, min float64) string {
	if Contrast(ink, surface) >= min {
		return surface
	}
	for i := 1; i <= 50; i++ {
		next := Mix(surface, toward, float64(i)/50)
		if Contrast(ink, next) >= min {
			return next
		}
	}
	return toward
}

func derivedCodeColors(c Colors, dark bool, seed TokenColors) CodeColors {
	bg := c.Paper
	accent := c.Accent
	tokens := TokenColors{
		Keyword:     accent,
		Type:        Mix(accent, c.Waiting, 0.42),
		Function:    Mix(accent, c.Done, 0.35),
		Variable:    c.Ink,
		Property:    Mix(accent, c.Ink, 0.28),
		Constant:    c.Waiting,
		Number:      c.Waiting,
		String:      c.Done,
		Escape:      Mix(c.Accent, c.Waiting, 0.35),
		Regexp:      Mix(c.Done, c.Accent, 0.35),
		Comment:     c.InkSubtle,
		Operator:    Mix(accent, c.Ink, 0.15),
		Punctuation: c.InkMuted,
		Tag:         c.Danger,
		Attribute:   c.Waiting,
		Meta:        Mix(accent, c.Danger, 0.35),
		Heading:     accent,
		Emphasis:    c.Ink,
		Strong:      c.Ink,
		Link:        accent,
		Code:        c.Done,
		Inserted:    c.Done,
		Deleted:     c.Danger,
		Invalid:     c.Danger,
	}
	tokens = overlayTokens(tokens, seed)
	cc := CodeColors{
		Background:       bg,
		Text:             c.Ink,
		LineNumber:       c.InkSubtle,
		ActiveLineNumber: c.Ink,
		ActiveLine:       Mix(bg, c.Ink, 0.045),
		Selection:        Mix(bg, accent, 0.18),
		Cursor:           accent,
		Added:            c.Done,
		Deleted:          c.Danger,
		Modified:         accent,
		Tokens:           tokens,
	}
	if dark {
		cc.ActiveLine = Mix(bg, c.Ink, 0.055)
		cc.Selection = Mix(bg, accent, 0.25)
	}
	return ensureCodeContrast(cc)
}

func completeCode(in CodeColors, c Colors, dark bool, seed TokenColors) CodeColors {
	base := derivedCodeColors(c, dark, seed)
	if v, ok := NormalizeHex(in.Background); ok {
		base.Background = v
	}
	if v, ok := NormalizeHex(in.Text); ok {
		base.Text = v
	}
	if v, ok := NormalizeHex(in.LineNumber); ok {
		base.LineNumber = v
	}
	if v, ok := NormalizeHex(in.ActiveLineNumber); ok {
		base.ActiveLineNumber = v
	}
	if v, ok := NormalizeHex(in.ActiveLine); ok {
		base.ActiveLine = v
	}
	if v, ok := NormalizeHex(in.Selection); ok {
		base.Selection = v
	}
	if v, ok := NormalizeHex(in.Cursor); ok {
		base.Cursor = v
	}
	if v, ok := NormalizeHex(in.Added); ok {
		base.Added = v
	}
	if v, ok := NormalizeHex(in.Deleted); ok {
		base.Deleted = v
	}
	if v, ok := NormalizeHex(in.Modified); ok {
		base.Modified = v
	}
	base.Tokens = overlayTokens(base.Tokens, in.Tokens)
	return ensureCodeContrast(base)
}

func overlayTokens(base, over TokenColors) TokenColors {
	pairs := []struct {
		dst *string
		src string
	}{
		{&base.Keyword, over.Keyword}, {&base.Type, over.Type}, {&base.Function, over.Function},
		{&base.Variable, over.Variable}, {&base.Property, over.Property}, {&base.Constant, over.Constant},
		{&base.Number, over.Number}, {&base.String, over.String}, {&base.Escape, over.Escape},
		{&base.Regexp, over.Regexp}, {&base.Comment, over.Comment}, {&base.Operator, over.Operator},
		{&base.Punctuation, over.Punctuation}, {&base.Tag, over.Tag}, {&base.Attribute, over.Attribute},
		{&base.Meta, over.Meta}, {&base.Heading, over.Heading}, {&base.Emphasis, over.Emphasis},
		{&base.Strong, over.Strong}, {&base.Link, over.Link}, {&base.Code, over.Code},
		{&base.Inserted, over.Inserted}, {&base.Deleted, over.Deleted}, {&base.Invalid, over.Invalid},
	}
	for _, p := range pairs {
		if v, ok := NormalizeHex(p.src); ok {
			*p.dst = v
		}
	}
	return base
}

func ensureCodeContrast(c CodeColors) CodeColors {
	bg := c.Background
	c.Text = FitContrast(c.Text, bg, 4.5)
	c.Selection = fitSurfaceForText(c.Selection, c.Text, bg, 4.5)
	c.ActiveLine = fitSurfaceForText(c.ActiveLine, c.Text, bg, 4.5)
	c.LineNumber = FitContrast(c.LineNumber, bg, 4.5)
	c.ActiveLineNumber = FitContrast(c.ActiveLineNumber, bg, 4.5)
	c.Cursor = FitContrast(c.Cursor, bg, 4.5)
	c.Added = FitContrast(c.Added, bg, 4.5)
	c.Deleted = FitContrast(c.Deleted, bg, 4.5)
	c.Modified = FitContrast(c.Modified, bg, 4.5)
	tokenFields := []*string{
		&c.Tokens.Keyword, &c.Tokens.Type, &c.Tokens.Function, &c.Tokens.Variable,
		&c.Tokens.Property, &c.Tokens.Constant, &c.Tokens.Number, &c.Tokens.String,
		&c.Tokens.Escape, &c.Tokens.Regexp, &c.Tokens.Comment, &c.Tokens.Operator,
		&c.Tokens.Punctuation, &c.Tokens.Tag, &c.Tokens.Attribute, &c.Tokens.Meta,
		&c.Tokens.Heading, &c.Tokens.Emphasis, &c.Tokens.Strong, &c.Tokens.Link,
		&c.Tokens.Code, &c.Tokens.Inserted, &c.Tokens.Deleted, &c.Tokens.Invalid,
	}
	for _, field := range tokenFields {
		if _, ok := NormalizeHex(*field); !ok {
			*field = c.Text
		}
		*field = FitContrast(*field, bg, 4.5)
	}
	return c
}

// fitSurfaceForText moves a background surface toward the editor background
// until text reads on it at min:1, leaving it alone when it already does.
func fitSurfaceForText(surface, text, bg string, min float64) string {
	s, ok := NormalizeHex(surface)
	if !ok {
		return surface
	}
	t, okText := NormalizeHex(text)
	b, okBG := NormalizeHex(bg)
	if !okText || !okBG || Contrast(t, s) >= min {
		return s
	}
	for i := 1; i <= 50; i++ {
		next := Mix(s, b, float64(i)/50)
		if Contrast(t, next) >= min {
			return next
		}
	}
	return b
}

// Validate checks a complete theme and its contrast. Prepare repairs
// imported themes; Validate is for tests and for definitions loaded from
// settings that must already be usable.
func Validate(def ThemeDef) error {
	if strings.TrimSpace(def.Name) == "" {
		return fmt.Errorf("%s", tx("主题缺少名称"))
	}
	if err := validateMode(tx("浅色"), def.Light, def.EditorLight, false); err != nil {
		return err
	}
	return validateMode(tx("深色"), def.Dark, def.EditorDark, true)
}

func validateMode(name string, c Colors, code CodeColors, dark bool) error {
	if !validCoreColors(c) {
		return fmt.Errorf(tx("%s主题缺少有效的 paper、ink 或 accent"), name)
	}
	fields := []struct {
		label, value, ground string
		min                  float64
	}{
		{"ink / paper", c.Ink, c.Paper, 4.5},
		{"ink / card", c.Ink, c.Card, 4.5},
		{"ink / well", c.Ink, c.Well, 4.5},
		{"ink / ground", c.Ink, c.Ground, 4.5},
		{"muted ink / paper", c.InkMuted, c.Paper, 4.5},
		{"subtle ink / paper", c.InkSubtle, c.Paper, 4.5},
		{"accent / paper", c.Accent, c.Paper, 4.5},
		{"done / paper", c.Done, c.Paper, 4.5},
		{"waiting / paper", c.Waiting, c.Paper, 4.5},
		{"danger / paper", c.Danger, c.Paper, 4.5},
		{"stopped / paper", c.Stopped, c.Paper, 4.5},
		{"terminal ink / terminal", c.TermInk, c.Term, 4.5},
		{"accent text / accent", OnColor(c.Accent), c.Accent, 4.5},
		{"editor text / editor background", code.Text, code.Background, 4.5},
		{"editor text / editor selection", code.Text, code.Selection, 4.5},
		{"editor text / editor active line", code.Text, code.ActiveLine, 4.5},
		{"editor line number / editor background", code.LineNumber, code.Background, 4.5},
		{"editor added / editor background", code.Added, code.Background, 4.5},
		{"editor deleted / editor background", code.Deleted, code.Background, 4.5},
		{"editor modified / editor background", code.Modified, code.Background, 4.5},
	}
	tokens := []struct{ label, value string }{
		{"keyword", code.Tokens.Keyword}, {"type", code.Tokens.Type}, {"function", code.Tokens.Function},
		{"variable", code.Tokens.Variable}, {"property", code.Tokens.Property}, {"constant", code.Tokens.Constant},
		{"number", code.Tokens.Number}, {"string", code.Tokens.String}, {"escape", code.Tokens.Escape},
		{"regexp", code.Tokens.Regexp}, {"comment", code.Tokens.Comment}, {"operator", code.Tokens.Operator},
		{"punctuation", code.Tokens.Punctuation}, {"tag", code.Tokens.Tag}, {"attribute", code.Tokens.Attribute},
		{"meta", code.Tokens.Meta}, {"heading", code.Tokens.Heading}, {"emphasis", code.Tokens.Emphasis},
		{"strong", code.Tokens.Strong}, {"link", code.Tokens.Link}, {"code", code.Tokens.Code},
		{"inserted", code.Tokens.Inserted}, {"deleted", code.Tokens.Deleted}, {"invalid", code.Tokens.Invalid},
	}
	for _, tok := range tokens {
		if _, ok := NormalizeHex(tok.value); !ok {
			return fmt.Errorf(tx("%s主题的编辑器 %s 颜色无效"), name, tok.label)
		}
		if got := Contrast(tok.value, code.Background); got < 4.5 {
			return fmt.Errorf(tx("%s主题的编辑器 %s 对比度 %.2f:1，低于 4.5:1"), name, tok.label, got)
		}
	}
	for _, f := range fields {
		if _, ok := NormalizeHex(f.value); !ok {
			return fmt.Errorf(tx("%s主题的 %s 颜色无效"), name, f.label)
		}
		if _, ok := NormalizeHex(f.ground); !ok {
			return fmt.Errorf(tx("%s主题缺少 %s 的背景色"), name, f.label)
		}
		if got := Contrast(f.value, f.ground); got < f.min {
			return fmt.Errorf(tx("%s主题的 %s 对比度 %.2f:1，低于 %.1f:1"), name, f.label, got, f.min)
		}
	}
	_ = dark
	return nil
}

// ExportJSON writes the stable, user-editable theme JSON format.
func ExportJSON(def ThemeDef) ([]byte, error) {
	prepared, err := Prepare(def, def.Name)
	if err != nil {
		return nil, err
	}
	if err := Validate(prepared); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(prepared, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

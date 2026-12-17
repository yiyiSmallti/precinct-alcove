package theme

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Parse reads one theme file in Alcove's JSON format, a VS Code colour
// theme (JSON/JSONC) or a Warp theme (YAML or JSON), picking the format from
// its contents. nameHint is the file name, used when the theme names no
// itself.
func Parse(data []byte, nameHint string) (ThemeDef, error) {
	hint := fileHint(nameHint)
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if len(data) == 0 {
		return ThemeDef{}, fmt.Errorf("%s", tx("主题文件为空"))
	}
	if clean, err := stripJSONC(data); err == nil {
		clean = bytes.TrimSpace(clean)
		if len(clean) > 0 && (clean[0] == '{' || clean[0] == '[') {
			var obj map[string]json.RawMessage
			if json.Unmarshal(clean, &obj) == nil {
				switch {
				case hasAnyKey(obj, "light", "dark", "editorLight", "editorDark"):
					return parseOwnJSON(obj, clean, hint)
				case hasAnyKey(obj, "colors", "tokenColors", "semanticTokenColors"):
					return parseVSCode(clean, hint)
				case hasAnyKey(obj, "terminal_colors", "background", "foreground"):
					return ParseWarp(clean, hint)
				}
			}
		}
	}
	return ParseWarp(data, hint)
}

func fileHint(nameHint string) string {
	h := strings.TrimSpace(nameHint)
	if h == "" {
		return ""
	}
	base := filepath.Base(h)
	if ext := filepath.Ext(base); ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

func hasAnyKey(m map[string]json.RawMessage, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

// ParseJSON reads an Alcove theme JSON file. Single-mode files are allowed
// and receive a matching counterpart generated from the default theme.
func ParseJSON(data []byte, nameHint string) (ThemeDef, error) {
	clean, err := stripJSONC(bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	if err != nil {
		return ThemeDef{}, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(clean, &obj); err != nil {
		return ThemeDef{}, fmt.Errorf(tx("主题 JSON 无法解析：%w"), err)
	}
	if len(obj) == 0 {
		return ThemeDef{}, fmt.Errorf("%s", tx("主题 JSON 为空"))
	}
	return parseOwnJSON(obj, clean, fileHint(nameHint))
}

func parseOwnJSON(obj map[string]json.RawMessage, clean []byte, hint string) (ThemeDef, error) {
	if !hasAnyKey(obj, "light", "dark", "colors", "paper", "ink") && len(obj) == 1 {
		// A JSON object with only a name/id has no colors.
		if _, ok := obj["name"]; ok {
			return ThemeDef{}, fmt.Errorf("%s", tx("主题 JSON 没有配色"))
		}
	}
	var def ThemeDef
	if err := json.Unmarshal(clean, &def); err != nil {
		return ThemeDef{}, fmt.Errorf(tx("主题 JSON 无法解析：%w"), err)
	}
	if def.Name == "" && hint != "" {
		def.Name = hint
	}
	if def.ID == "" {
		def.ID = NormalizeID(firstNonEmpty(def.Name, hint))
	}
	return Prepare(def, hint)
}

// ParseVSCode reads a VS Code colour theme, including JSONC comments and
// trailing commas. The theme's colors and tokenColors, and semantic colors
// when present, are mapped onto Alcove's palette.
func ParseVSCode(data []byte, nameHint string) (ThemeDef, error) {
	clean, err := stripJSONC(bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	if err != nil {
		return ThemeDef{}, err
	}
	return parseVSCode(clean, fileHint(nameHint))
}

func parseVSCode(clean []byte, hint string) (ThemeDef, error) {
	var raw struct {
		Name        string            `json:"name"`
		Type        string            `json:"type"`
		Colors      map[string]string `json:"colors"`
		TokenColors []struct {
			Scope    any `json:"scope"`
			Settings struct {
				Foreground string `json:"foreground"`
				FontStyle  string `json:"fontStyle"`
			} `json:"settings"`
		} `json:"tokenColors"`
		Semantic map[string]any `json:"semanticTokenColors"`
	}
	if err := json.Unmarshal(clean, &raw); err != nil {
		return ThemeDef{}, fmt.Errorf(tx("VS Code 主题无法解析：%w"), err)
	}
	if len(raw.Colors) == 0 && len(raw.TokenColors) == 0 && len(raw.Semantic) == 0 {
		return ThemeDef{}, fmt.Errorf("%s", tx("VS Code 主题没有 colors 或 tokenColors"))
	}
	name := strings.TrimSpace(raw.Name)
	if name == "" {
		name = strings.TrimSpace(hint)
	}
	if name == "" {
		return ThemeDef{}, fmt.Errorf("%s", tx("VS Code 主题缺少名称"))
	}
	colors := raw.Colors
	bg, hasBG := firstColor(colors, "editor.background", "sideBar.background", "activityBar.background", "panel.background")
	if !hasBG {
		return ThemeDef{}, fmt.Errorf("%s", tx("VS Code 主题缺少编辑器背景色"))
	}
	fg, hasFG := firstColor(colors, "editor.foreground", "foreground", "sideBar.foreground")
	if !hasFG {
		fg = OnColor(bg)
	}
	dark := IsDark(bg)
	switch {
	case strings.Contains(strings.ToLower(raw.Type), "dark"):
		dark = true
	case strings.Contains(strings.ToLower(raw.Type), "light") || strings.EqualFold(strings.ToLower(raw.Type), "vs"):
		dark = false
	}
	fallback := Default().Light
	if dark {
		fallback = Default().Dark
	}
	c := Colors{Paper: bg, Ink: fg}
	if v, ok := firstColor(colors, "sideBar.background", "activityBar.background"); ok {
		c.Ground = v
	}
	if v, ok := firstColor(colors, "editorWidget.background", "input.background", "editorGroup.background"); ok {
		c.Well = v
	}
	if v, ok := firstColor(colors, "panel.border", "editorGroup.border", "editorIndentGuide.background1"); ok {
		c.Line = v
	}
	if v, ok := firstColor(colors, "editorLineNumber.foreground"); ok {
		c.InkSubtle = v
	}
	if v, ok := firstColor(colors, "focusBorder", "button.background", "textLink.foreground", "editorCursor.foreground", "terminal.ansiBlue", "activityBarBadge.background"); ok {
		c.Accent = v
	} else {
		c.Accent = fallback.Accent
	}
	if v, ok := firstColor(colors, "terminal.ansiGreen", "gitDecoration.addedResourceForeground", "testing.iconPassed"); ok {
		c.Done = v
	} else {
		c.Done = fallback.Done
	}
	if v, ok := firstColor(colors, "terminal.ansiYellow", "editorWarning.foreground", "gitDecoration.modifiedResourceForeground"); ok {
		c.Waiting = v
	} else {
		c.Waiting = fallback.Waiting
	}
	if v, ok := firstColor(colors, "editorError.foreground", "errorForeground", "terminal.ansiRed", "gitDecoration.deletedResourceForeground"); ok {
		c.Danger = v
	} else {
		c.Danger = fallback.Danger
	}
	if v, ok := firstColor(colors, "terminal.background", "panel.background"); ok {
		c.Term = v
	} else {
		c.Term = fallback.Term
	}
	if v, ok := firstColor(colors, "terminal.foreground", "editor.foreground", "foreground"); ok {
		c.TermInk = v
	} else {
		c.TermInk = fallback.TermInk
	}
	if v, ok := firstColor(colors, "editorLineNumber.activeForeground", "editorLineNumber.foreground"); ok {
		c.Stopped = v
	} else {
		c.Stopped = fallback.Stopped
	}
	c = completeColors(c, dark, fallback)
	otherFallback := Default().Light
	if dark {
		otherFallback = Default().Light
	} else {
		otherFallback = Default().Dark
	}
	other := completeColors(Colors{
		Paper: otherFallback.Paper, Ground: otherFallback.Ground, Ink: otherFallback.Ink,
		Accent: c.Accent, Done: c.Done, Waiting: c.Waiting, Danger: c.Danger,
		Term: otherFallback.Term, TermInk: otherFallback.TermInk, Stopped: c.Stopped,
	}, !dark, otherFallback)
	def := ThemeDef{Version: Version, ID: NormalizeID(firstNonEmpty(name, hint)), Name: name, Base: "light"}
	if dark {
		def.Base, def.Light, def.Dark = "dark", other, c
	} else {
		def.Light, def.Dark = c, other
	}
	def.EditorLight = derivedCodeColors(def.Light, false, TokenColors{})
	def.EditorDark = derivedCodeColors(def.Dark, true, TokenColors{})
	if dark {
		def.EditorDark = derivedCodeColors(c, true, TokenColors{})
		def.EditorDark.Background = bg
		def.EditorDark.Text = fg
		applyVSCodeEditorColors(&def.EditorDark, colors)
		applyVSCodeTokens(&def.EditorDark, raw.TokenColors, raw.Semantic)
	} else {
		def.EditorLight = derivedCodeColors(c, false, TokenColors{})
		def.EditorLight.Background = bg
		def.EditorLight.Text = fg
		applyVSCodeEditorColors(&def.EditorLight, colors)
		applyVSCodeTokens(&def.EditorLight, raw.TokenColors, raw.Semantic)
	}
	return Prepare(def, hint)
}

// applyVSCodeEditorColors maps the editor's own surface colors that VS Code
// names separately from the global palette. Selection and active-line
// backgrounds often carry an alpha channel (#rrggbbaa); they are composited
// over the editor background into opaque colors because the editor paints
// them as solid fills. If the blended surface no longer gives the text
// enough contrast, the derived color stays in place instead.
func applyVSCodeEditorColors(code *CodeColors, colors map[string]string) {
	text := code.Text
	if v, ok := NormalizeHex(text); ok {
		text = FitContrast(v, code.Background, 4.5)
	}
	applySurface := func(key string, dst *string) {
		raw, ok := colors[key]
		if !ok {
			return
		}
		blended, ok := compositeOver(raw, code.Background)
		if !ok {
			return
		}
		if Contrast(text, blended) < 4.5 {
			return
		}
		*dst = blended
	}
	applySurface("editor.selectionBackground", &code.Selection)
	applySurface("editor.lineHighlightBackground", &code.ActiveLine)
	if v, ok := firstColor(colors, "editorCursor.foreground"); ok {
		code.Cursor = v
	}
	if v, ok := firstColor(colors, "editorLineNumber.activeForeground"); ok {
		code.ActiveLineNumber = v
	}
}

func applyVSCodeTokens(code *CodeColors, tokens []struct {
	Scope    any `json:"scope"`
	Settings struct {
		Foreground string `json:"foreground"`
		FontStyle  string `json:"fontStyle"`
	} `json:"settings"`
}, semantic map[string]any) {
	for _, entry := range tokens {
		color, ok := NormalizeHex(entry.Settings.Foreground)
		if !ok {
			continue
		}
		for _, scope := range scopesOf(entry.Scope) {
			mapTokenScope(&code.Tokens, scope, color)
		}
	}
	// Go map iteration is random; walk the semantic selectors in sorted order
	// so importing the same theme twice always lands on the same colors.
	scopes := make([]string, 0, len(semantic))
	for scope := range semantic {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	for _, scope := range scopes {
		value := semantic[scope]
		var color string
		switch v := value.(type) {
		case string:
			color, _ = NormalizeHex(v)
		case map[string]any:
			if s, ok := v["foreground"].(string); ok {
				color, _ = NormalizeHex(s)
			}
		}
		if color != "" {
			for _, part := range scopesOf(scope) {
				mapTokenScope(&code.Tokens, part, color)
			}
		}
	}
	code.Tokens = overlayTokens(code.Tokens, code.Tokens)
	*code = ensureCodeContrast(*code)
}

func scopesOf(v any) []string {
	var raw []string
	switch s := v.(type) {
	case string:
		raw = []string{s}
	case []any:
		raw = make([]string, 0, len(s))
		for _, item := range s {
			if str, ok := item.(string); ok {
				raw = append(raw, str)
			}
		}
	case []string:
		raw = s
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func mapTokenScope(t *TokenColors, scope, color string) {
	s := strings.ToLower(scope)
	type match struct {
		needle string
		dst    *string
	}
	matches := []match{
		{"invalid", &t.Invalid},
		{"markup.deleted", &t.Deleted}, {"markup.inserted", &t.Inserted},
		{"markup.underline.link", &t.Link}, {"markup.inline.raw", &t.Code},
		{"markup.heading", &t.Heading}, {"markup.bold", &t.Strong}, {"markup.italic", &t.Emphasis},
		{"comment", &t.Comment}, {"string.regexp", &t.Regexp}, {"constant.character.escape", &t.Escape},
		{"string", &t.String}, {"constant.numeric", &t.Number}, {"number", &t.Number},
		{"constant", &t.Constant}, {"entity.other.attribute-name", &t.Attribute},
		{"entity.name.tag", &t.Tag}, {"attribute", &t.Attribute}, {"tag", &t.Tag},
		{"support.type.property-name", &t.Property}, {"variable.other.property", &t.Property},
		{"property", &t.Property}, {"field", &t.Property},
		{"support.function", &t.Function}, {"entity.name.function", &t.Function},
		{"function", &t.Function}, {"method", &t.Function},
		{"support.type", &t.Type}, {"entity.name.type", &t.Type}, {"storage.type", &t.Type},
		{"class", &t.Type}, {"struct", &t.Type}, {"interface", &t.Type}, {"enum", &t.Type}, {"type", &t.Type},
		{"keyword.operator", &t.Operator}, {"operator", &t.Operator},
		{"keyword", &t.Keyword}, {"storage", &t.Keyword}, {"control", &t.Keyword},
		{"punctuation", &t.Punctuation},
		{"variable", &t.Variable}, {"meta", &t.Meta}, {"annotation", &t.Meta}, {"decorator", &t.Meta},
		{"link", &t.Link}, {"code", &t.Code},
	}
	for _, m := range matches {
		if strings.Contains(s, m.needle) {
			*m.dst = color
			return
		}
	}
}

// ParseWarp reads a Warp theme YAML or JSON file. Warp themes are terminal
// themes: background, foreground and at least one ANSI color are required,
// matching Warp's own import rules.
func ParseWarp(data []byte, nameHint string) (ThemeDef, error) {
	var root map[string]any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return ThemeDef{}, fmt.Errorf(tx("Warp 主题无法解析：%w"), err)
	}
	if len(root) == 0 {
		return ThemeDef{}, fmt.Errorf("%s", tx("Warp 主题为空"))
	}
	hint := fileHint(nameHint)
	name := strings.TrimSpace(stringAt(root, "name"))
	if name == "" {
		name = hint
	}
	if name == "" {
		name = tx("导入的 Warp 主题")
	}
	bg, okBG := colorAt(root, "background")
	fg, okFG := colorAt(root, "foreground")
	if !okBG || !okFG {
		return ThemeDef{}, fmt.Errorf("%s", tx("Warp 主题必须包含有效的 background 和 foreground"))
	}
	terminal, _ := mapAt(root, "terminal_colors")
	normal, _ := mapAt(terminal, "normal")
	bright, _ := mapAt(terminal, "bright")
	ansi := map[string]string{}
	for _, key := range []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"} {
		if c, ok := colorAt(normal, key); ok {
			ansi[key] = c
		}
		if c, ok := colorAt(bright, key); ok {
			ansi["bright_"+key] = c
		}
	}
	if len(ansi) == 0 {
		return ThemeDef{}, fmt.Errorf("%s", tx("Warp 主题必须包含至少一个终端 ANSI 颜色"))
	}
	mode := "light"
	dark := IsDark(bg)
	if dark {
		mode = "dark"
	}
	fallback := Default().Light
	if dark {
		fallback = Default().Dark
	}
	c := Colors{Paper: bg, Ink: fg, Ground: "", Accent: "", Done: "", Waiting: "", Danger: "", Term: bg, TermInk: fg, Stopped: ""}
	if v, ok := firstMapColor(root, "cursor", "accent"); ok {
		c.Accent = v
	} else if v, ok := firstNonEmptyColor(ansi["blue"], ansi["bright_blue"]); ok {
		c.Accent = v
	} else {
		c.Accent = fallback.Accent
	}
	c.Done = firstOrDefaultColor(fallback.Done, ansi["green"], ansi["bright_green"])
	c.Waiting = firstOrDefaultColor(fallback.Waiting, ansi["yellow"], ansi["bright_yellow"])
	c.Danger = firstOrDefaultColor(fallback.Danger, ansi["red"], ansi["bright_red"])
	c.Stopped = firstOrDefaultColor(fallback.Stopped, ansi["bright_black"], ansi["black"], ansi["white"])
	c = completeColors(c, dark, fallback)
	otherFallback := Default().Light
	if dark {
		otherFallback = Default().Light
	} else {
		otherFallback = Default().Dark
	}
	other := completeColors(Colors{
		Paper: otherFallback.Paper, Ground: otherFallback.Ground, Ink: otherFallback.Ink,
		Accent: c.Accent, Done: c.Done, Waiting: c.Waiting, Danger: c.Danger,
		Term: otherFallback.Term, TermInk: otherFallback.TermInk, Stopped: c.Stopped,
	}, !dark, otherFallback)
	def := ThemeDef{Version: Version, ID: NormalizeID(firstNonEmpty(name, hint)), Name: name, Base: mode}
	if dark {
		def.Light, def.Dark = other, c
	} else {
		def.Light, def.Dark = c, other
	}
	tokenSeed := TokenColors{
		Keyword: fallbackColor(ansi["blue"], fallback.Accent), Type: fallbackColor(ansi["cyan"], fallback.Waiting),
		Function: fallbackColor(ansi["magenta"], fallback.Accent), Variable: fg,
		Property: fallbackColor(ansi["cyan"], fallback.Accent), Constant: fallbackColor(ansi["magenta"], fallback.Waiting),
		Number: fallbackColor(ansi["yellow"], fallback.Waiting), String: fallbackColor(ansi["green"], fallback.Done),
		Escape: fallbackColor(ansi["cyan"], fallback.Accent), Regexp: fallbackColor(ansi["green"], fallback.Done),
		Comment: fallbackColor(ansi["bright_black"], fallback.InkSubtle), Operator: fg,
		Punctuation: fg, Tag: fallbackColor(ansi["red"], fallback.Danger), Attribute: fallbackColor(ansi["yellow"], fallback.Waiting),
		Meta: fallbackColor(ansi["magenta"], fallback.Accent), Heading: fallbackColor(ansi["blue"], fallback.Accent),
		Emphasis: fg, Strong: fg, Link: fallbackColor(ansi["cyan"], fallback.Accent),
		Code: fallbackColor(ansi["green"], fallback.Done), Inserted: fallbackColor(ansi["green"], fallback.Done),
		Deleted: fallbackColor(ansi["red"], fallback.Danger), Invalid: fallbackColor(ansi["red"], fallback.Danger),
	}
	def.EditorLight = derivedCodeColors(def.Light, false, seedIf(!dark, tokenSeed))
	def.EditorDark = derivedCodeColors(def.Dark, true, seedIf(dark, tokenSeed))
	return Prepare(def, hint)
}

func seedIf(ok bool, seed TokenColors) TokenColors {
	if ok {
		return seed
	}
	return TokenColors{}
}

func fallbackColor(value, fallback string) string {
	if v, ok := NormalizeHex(value); ok {
		return v
	}
	return fallback
}

func firstOrDefaultColor(fallback string, values ...string) string {
	for _, v := range values {
		if h, ok := NormalizeHex(v); ok {
			return h
		}
	}
	return fallback
}

func firstNonEmptyColor(values ...string) (string, bool) {
	return firstColor(map[string]string{"a": values[0], "b": values[1]}, "a", "b")
}

func mapAt(m map[string]any, key string) (map[string]any, bool) {
	if m == nil {
		return nil, false
	}
	v, ok := m[key]
	if !ok {
		return nil, false
	}
	switch x := v.(type) {
	case map[string]any:
		return x, true
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if s, ok := k.(string); ok {
				out[s] = val
			}
		}
		return out, true
	}
	return nil, false
}

func stringAt(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func colorAt(m map[string]any, key string) (string, bool) {
	if m == nil {
		return "", false
	}
	v, ok := m[key]
	if !ok {
		return "", false
	}
	return colorValue(v)
}

func firstMapColor(m map[string]any, keys ...string) (string, bool) {
	for _, key := range keys {
		if c, ok := colorAt(m, key); ok {
			return c, true
		}
	}
	return "", false
}

func colorValue(v any) (string, bool) {
	if s, ok := v.(string); ok {
		return NormalizeHex(s)
	}
	switch m := v.(type) {
	case map[string]any:
		for _, key := range []string{"top", "bottom", "left", "right"} {
			if c, ok := m[key].(string); ok {
				if h, ok := NormalizeHex(c); ok {
					return h, true
				}
			}
		}
	case map[any]any:
		for _, key := range []string{"top", "bottom", "left", "right"} {
			if c, ok := m[key].(string); ok {
				if h, ok := NormalizeHex(c); ok {
					return h, true
				}
			}
		}
	}
	return "", false
}

func firstColor(colors map[string]string, keys ...string) (string, bool) {
	for _, key := range keys {
		if v, ok := colors[key]; ok {
			if isFullyTransparent(v) {
				continue
			}
			if h, ok := NormalizeHex(v); ok {
				return h, true
			}
		}
	}
	return "", false
}

// isFullyTransparent reports whether a color has an explicit zero alpha
// channel. Editors often use such values to hide a decoration (for example
// "focusBorder": "#00000000"); the color carries no visible paint and should
// not shadow a later fallback.
func isFullyTransparent(value string) bool {
	_, _, _, alpha, ok := parseHexRGBA(value)
	return ok && alpha <= 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// stripJSONC removes // and /* */ comments and trailing commas outside
// strings, leaving valid JSON for encoding/json.
func stripJSONC(src []byte) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(src))
	inString, escaped := false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
			out.WriteByte(c)
		case '/':
			if i+1 < len(src) && src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) {
					out.WriteByte('\n')
				}
			} else if i+1 < len(src) && src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 >= len(src) {
					return nil, fmt.Errorf("%s", tx("JSONC 注释没有结束"))
				}
				i++
			} else {
				out.WriteByte(c)
			}
		default:
			out.WriteByte(c)
		}
	}
	clean := out.Bytes()
	// Remove trailing commas before } or ], outside strings.
	trimmed := make([]byte, 0, len(clean))
	inString, escaped = false, false
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if inString {
			trimmed = append(trimmed, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			trimmed = append(trimmed, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(clean) && (clean[j] == ' ' || clean[j] == '\t' || clean[j] == '\n' || clean[j] == '\r') {
				j++
			}
			if j < len(clean) && (clean[j] == '}' || clean[j] == ']') {
				continue
			}
		}
		trimmed = append(trimmed, c)
	}
	return trimmed, nil
}

package theme

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuiltinLibrary(t *testing.T) {
	defs := Builtins()
	if len(defs) < 10 {
		t.Fatalf("built-in library has %d themes, want at least 10", len(defs))
	}
	seen := map[string]bool{}
	for _, def := range defs {
		if def.ID == "" || def.Name == "" {
			t.Fatalf("theme without id or name: %+v", def)
		}
		if seen[def.ID] {
			t.Fatalf("duplicate theme id %q", def.ID)
		}
		seen[def.ID] = true
		if err := Validate(def); err != nil {
			t.Errorf("%s: %v", def.Name, err)
		}
	}
	def := Default()
	if def.ID != "shiqing" || def.Light.Paper != "#fffdf9" || def.Dark.Paper != "#161b1f" || def.Light.Accent != "#1f5785" || def.Dark.Accent != "#7aaee4" {
		t.Fatalf("default theme changed: %+v", def)
	}
}

func TestThemeJSONRoundTrip(t *testing.T) {
	for _, original := range Builtins() {
		data, err := ExportJSON(original)
		if err != nil {
			t.Fatalf("%s export: %v", original.Name, err)
		}
		var decoded ThemeDef
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("%s decode: %v", original.Name, err)
		}
		if err := Validate(decoded); err != nil {
			t.Fatalf("%s decoded validation: %v", original.Name, err)
		}
		if decoded.Name != original.Name || decoded.Light != original.Light || decoded.Dark != original.Dark {
			t.Fatalf("%s round trip changed colors", original.Name)
		}
		round, err := ParseJSON(data, "")
		if err != nil {
			t.Fatalf("%s parse: %v", original.Name, err)
		}
		if round.Light != original.Light || round.Dark != original.Dark || round.EditorLight.Tokens.Keyword != original.EditorLight.Tokens.Keyword {
			t.Fatalf("%s parse changed colors", original.Name)
		}
	}
}

func TestVSCodeThemeImport(t *testing.T) {
	input := `{
  // VS Code themes are JSONC.
  "name": "North Night",
  "type": "dark",
  "colors": {
    "editor.background": "#101820",
    "editor.foreground": "#E6EEF4",
    "sideBar.background": "#0B1117",
    "button.background": "#64A8E8",
    "editorError.foreground": "#F07D78",
    "terminal.ansiGreen": "#79C99A",
  },
  "tokenColors": [
    {"scope": "comment", "settings": {"foreground": "#8797A6"}},
    {"scope": ["keyword", "storage"], "settings": {"foreground": "#E58BB0"}},
    {"scope": "string", "settings": {"foreground": "#8BC7A2"}},
  ],
}`
	def, err := Parse([]byte(input), "north.json")
	if err != nil {
		t.Fatal(err)
	}
	if def.Name != "North Night" || def.Base != "dark" {
		t.Fatalf("unexpected theme: %+v", def)
	}
	if def.Dark.Paper != "#101820" || def.Dark.Ink != "#e6eef4" {
		t.Fatalf("background/foreground not mapped: %+v", def.Dark)
	}
	if def.EditorDark.Tokens.Keyword != "#e58bb0" || def.EditorDark.Tokens.String != "#8bc7a2" {
		t.Fatalf("token colors not mapped: %+v", def.EditorDark.Tokens)
	}
	if err := Validate(def); err != nil {
		t.Fatalf("imported theme invalid: %v", err)
	}
}

func TestWarpThemeImportYAMLAndJSON(t *testing.T) {
	yamlTheme := `
name: Harbor
background: "#10161B"
foreground: "#DCE6EC"
cursor: "#7DC4E8"
details: darker
terminal_colors:
  normal:
    black: "#1B232A"
    red: "#EF7E78"
    green: "#7BC99B"
    yellow: "#E4BC68"
    blue: "#78B7E8"
    magenta: "#D6A3E8"
    cyan: "#7DCED0"
    white: "#DCE6EC"
  bright:
    black: "#7A8892"
`
	for _, input := range []string{yamlTheme, `{
  "name":"Harbor","background":"#10161B","foreground":"#DCE6EC","cursor":"#7DC4E8","details":"darker",
  "terminal_colors":{"normal":{"black":"#1B232A","red":"#EF7E78","green":"#7BC99B","yellow":"#E4BC68","blue":"#78B7E8","magenta":"#D6A3E8","cyan":"#7DCED0","white":"#DCE6EC"},"bright":{"black":"#7A8892"}}
}`} {
		def, err := Parse([]byte(input), "harbor.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if def.Name != "Harbor" || def.Base != "dark" || def.Dark.Paper != "#10161b" || def.Dark.Accent != "#7dc4e8" || def.Dark.Done != "#7bc99b" {
			t.Fatalf("unexpected warp theme: %+v", def)
		}
		if err := Validate(def); err != nil {
			t.Fatalf("imported warp theme invalid: %v", err)
		}
	}
}

func TestInvalidThemesRejected(t *testing.T) {
	cases := []string{
		"",
		"{}",
		`{"name":"No colors"}`,
		`{"name":"Bad","light":{"paper":"#fff","ink":"nope","accent":"#123456"},"dark":{"paper":"#000","ink":"#fff","accent":"#123456"}}`,
		`{"name":"VS","colors":{}}`,
		"name: No Colors\nbackground: '#ffffff'\n",
	}
	for _, input := range cases {
		if _, err := Parse([]byte(input), "bad.json"); err == nil {
			t.Errorf("invalid theme accepted: %q", input)
		}
	}
}

func TestJSONCCommentsAndTrailingCommas(t *testing.T) {
	clean, err := stripJSONC([]byte("{\n // hi\n \"a\": \"// not a comment\", /* x */ \"b\": [1,2,],\n}"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(clean, &got); err != nil {
		t.Fatalf("cleaned JSON does not parse: %v\n%s", err, clean)
	}
	if got["a"] != "// not a comment" {
		t.Fatalf("string content changed: %v", got)
	}
	if !strings.Contains(string(clean), "[1,2]") {
		t.Fatalf("trailing comma not removed: %s", clean)
	}
}

func TestLeadingCommentJSONCAndEmptyID(t *testing.T) {
	input := `// exported by an editor
{
  "name": "Morning Paper",
  "type": "light",
  "colors": {
    "editor.background": "#FCFAF5",
    "editor.foreground": "#211E1A",
    "button.background": "#245C8A",
  },
}`
	def, err := Parse([]byte(input), "morning.jsonc")
	if err != nil {
		t.Fatal(err)
	}
	if def.Name != "Morning Paper" || def.Base != "light" || def.Light.Paper != "#fcfaf5" {
		t.Fatalf("unexpected leading-comment theme: %+v", def)
	}
	if err := Validate(def); err != nil {
		t.Fatalf("imported theme invalid: %v", err)
	}
	if _, ok := Find("", []ThemeDef{def}); ok {
		t.Fatal("empty theme id matched a custom theme")
	}
	if got, ok := Find("morning-paper", []ThemeDef{def}); !ok || got.ID != "morning-paper" {
		t.Fatalf("custom theme lookup = %+v, %v", got, ok)
	}
	if got, ok := NormalizeHex("#0f08"); !ok || got != "#00ff00" {
		t.Fatalf("normalize #rgba = %q, %v", got, ok)
	}
}

func TestVSCodeKeywordOperatorAndCommaScopes(t *testing.T) {
	input := `{
  "name": "Scopes",
  "type": "dark",
  "colors": {
    "editor.background": "#101820",
    "editor.foreground": "#E6EEF4",
    "button.background": "#64A8E8"
  },
  "tokenColors": [
    {"scope": "keyword", "settings": {"foreground": "#AABBCC"}},
    {"scope": "keyword.operator", "settings": {"foreground": "#E58BB0"}},
    {"scope": "string.quoted, variable.other", "settings": {"foreground": "#7DC9A0"}}
  ],
  "semanticTokenColors": {
    "constant, number": "#D0A0FF"
  }
}`
	def, err := Parse([]byte(input), "scopes.json")
	if err != nil {
		t.Fatal(err)
	}
	tok := def.EditorDark.Tokens
	if tok.Keyword != "#aabbcc" {
		t.Errorf("keyword = %q, want #aabbcc", tok.Keyword)
	}
	if tok.Operator != "#e58bb0" {
		t.Errorf("keyword.operator = %q, want #e58bb0", tok.Operator)
	}
	if tok.String != "#7dc9a0" || tok.Variable != "#7dc9a0" {
		t.Errorf("comma scope string/variable = %q/%q, want #7dc9a0", tok.String, tok.Variable)
	}
	if tok.Constant != "#d0a0ff" || tok.Number != "#d0a0ff" {
		t.Errorf("semantic comma scope constant/number = %q/%q, want #d0a0ff", tok.Constant, tok.Number)
	}
	if err := Validate(def); err != nil {
		t.Fatalf("imported theme invalid: %v", err)
	}
}

func TestVSCodeImportIsDeterministic(t *testing.T) {
	input := `{
  "name": "Deterministic",
  "type": "dark",
  "colors": {
    "editor.background": "#101820",
    "editor.foreground": "#E6EEF4",
    "button.background": "#64A8E8"
  },
  "semanticTokenColors": {
    "variable": "#80C0FF",
    "variable.other": "#FF9F9F",
    "variable.readonly": "#9FE0A0",
    "string": "#A0D0FF",
    "string.quoted": "#FFD080"
  }
}`
	first, err := Parse([]byte(input), "deterministic.json")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		got, err := Parse([]byte(input), "deterministic.json")
		if err != nil {
			t.Fatal(err)
		}
		if got != first {
			t.Fatalf("import %d changed colors: %+v vs %+v", i, got.EditorDark.Tokens, first.EditorDark.Tokens)
		}
	}
	if first.EditorDark.Tokens.Variable != "#9fe0a0" {
		t.Errorf("variable = %q, want last sorted selector #9fe0a0", first.EditorDark.Tokens.Variable)
	}
	if first.EditorDark.Tokens.String != "#ffd080" {
		t.Errorf("string = %q, want last sorted selector #ffd080", first.EditorDark.Tokens.String)
	}
}

func TestVSCodeLegalThemesAccepted(t *testing.T) {
	cases := []struct {
		name, input, base, paper string
	}{
		{
			name: "light editor with dark sidebar",
			input: `{
  "name": "Mixed Sidebar",
  "type": "light",
  "colors": {
    "editor.background": "#FBFBFB",
    "editor.foreground": "#1F2328",
    "sideBar.background": "#20252B",
    "button.background": "#1D5C99",
    "panel.border": "#D0D7DE"
  }
}`,
			base: "light", paper: "#fbfbfb",
		},
		{
			name: "dark theme with mid-tone accent",
			input: `{
  "name": "Midtone Accent",
  "type": "dark",
  "colors": {
    "editor.background": "#000000",
    "editor.foreground": "#D0D0D0",
    "button.background": "#7A7A7A",
    "focusBorder": "#7A7A7A"
  }
}`,
			base: "dark", paper: "#000000",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def, err := Parse([]byte(tc.input), "legal.json")
			if err != nil {
				t.Fatalf("legal theme rejected: %v", err)
			}
			if def.Base != tc.base {
				t.Fatalf("base = %q, want %q", def.Base, tc.base)
			}
			var paper string
			if def.Base == "dark" {
				paper = def.Dark.Paper
			} else {
				paper = def.Light.Paper
			}
			if paper != tc.paper {
				t.Fatalf("paper = %q, want %q", paper, tc.paper)
			}
			if err := Validate(def); err != nil {
				t.Fatalf("legal theme invalid: %v", err)
			}
		})
	}
}

func TestVSCodeTransparentFocusBorderSkipped(t *testing.T) {
	cases := []struct {
		name, input, base, want string
	}{
		{
			name: "dark",
			input: `{
  "name": "Hidden Focus Dark",
  "type": "dark",
  "colors": {
    "editor.background": "#101820",
    "editor.foreground": "#E6EEF4",
    "focusBorder": "#00000000",
    "button.background": "#64A8E8"
  }
}`,
			base: "dark", want: "#64a8e8",
		},
		{
			name: "light",
			input: `{
  "name": "Hidden Focus Light",
  "type": "light",
  "colors": {
    "editor.background": "#FBFBFB",
    "editor.foreground": "#1F2328",
    "focusBorder": "#00000000",
    "button.background": "#1D5C99"
  }
}`,
			base: "light", want: "#1d5c99",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def, err := Parse([]byte(tc.input), "transparent-focus.json")
			if err != nil {
				t.Fatal(err)
			}
			got := def.Light.Accent
			if tc.base == "dark" {
				got = def.Dark.Accent
			}
			if got != tc.want {
				t.Fatalf("accent = %q, want %q from button.background (transparent focusBorder skipped)", got, tc.want)
			}
			if err := Validate(def); err != nil {
				t.Fatalf("imported theme invalid: %v", err)
			}
		})
	}
}

func TestVSCodeSelectionAndActiveLineImported(t *testing.T) {
	input := `{
  "name": "Selection",
  "type": "dark",
  "colors": {
    "editor.background": "#101820",
    "editor.foreground": "#E6EEF4",
    "editor.selectionBackground": "#264F78",
    "editor.lineHighlightBackground": "#2A2D2E"
  }
}`
	def, err := Parse([]byte(input), "selection.json")
	if err != nil {
		t.Fatal(err)
	}
	if def.EditorDark.Selection != "#264f78" {
		t.Errorf("selection = %q, want #264f78", def.EditorDark.Selection)
	}
	if def.EditorDark.ActiveLine != "#2a2d2e" {
		t.Errorf("active line = %q, want #2a2d2e", def.EditorDark.ActiveLine)
	}
	if err := Validate(def); err != nil {
		t.Fatalf("imported theme invalid: %v", err)
	}
}

func TestVSCodeAlphaSelectionAndActiveLineComposited(t *testing.T) {
	baselineInput := `{
  "name": "Fallback",
  "type": "dark",
  "colors": {
    "editor.background": "#101820",
    "editor.foreground": "#E6EEF4",
    "button.background": "#64A8E8"
  }
}`
	baseline, err := Parse([]byte(baselineInput), "fallback.json")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, input, base string
		selection         string
		activeLine        string
	}{
		{
			name: "Cursor dark selection",
			input: `{"name":"Cursor Dark","type":"dark","colors":{
  "editor.background":"#1E1E1E","editor.foreground":"#F5F5F5",
  "editor.selectionBackground":"#F5F5F514"}}`,
			base: "dark", selection: "#2f2f2f",
		},
		{
			name: "Cursor light selection",
			input: `{"name":"Cursor Light","type":"light","colors":{
  "editor.background":"#FFFFFF","editor.foreground":"#1C1C1C",
  "editor.selectionBackground":"#1C1C1C14"}}`,
			base: "light", selection: "#ededed",
		},
		{
			name: "Red active line",
			input: `{"name":"Red","type":"dark","colors":{
  "editor.background":"#390000","editor.foreground":"#F8F8F8",
  "editor.lineHighlightBackground":"#FF000033"}}`,
			base: "dark", activeLine: "#610000",
		},
		{
			name: "Monokai selection",
			input: `{"name":"Monokai","type":"dark","colors":{
  "editor.background":"#272822","editor.foreground":"#F8F8F2",
  "editor.selectionBackground":"#878B9180"}}`,
			base: "dark", selection: "#575a5a",
		},
		{
			name: "faint white active line",
			input: `{"name":"Faint Line","type":"dark","colors":{
  "editor.background":"#161B1F","editor.foreground":"#E6EEF4",
  "editor.lineHighlightBackground":"#FFFFFF0A"}}`,
			base: "dark", activeLine: "#1f2428",
		},
		{
			name: "fully transparent selection equals background",
			input: `{"name":"Transparent","type":"dark","colors":{
  "editor.background":"#101820","editor.foreground":"#E6EEF4",
  "editor.selectionBackground":"#F5F5F500"}}`,
			base: "dark", selection: "#101820",
		},
		{
			name: "unreadable selection falls back to derived",
			input: `{"name":"Fallback","type":"dark","colors":{
  "editor.background":"#101820","editor.foreground":"#E6EEF4",
  "button.background":"#64A8E8",
  "editor.selectionBackground":"#E6EEF499",
  "editor.lineHighlightBackground":"#FFFFFFCC"}}`,
			base: "dark",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def, err := Parse([]byte(tc.input), "alpha.json")
			if err != nil {
				t.Fatal(err)
			}
			var code CodeColors
			if tc.base == "dark" {
				code = def.EditorDark
			} else {
				code = def.EditorLight
			}
			if tc.selection != "" && code.Selection != tc.selection {
				t.Errorf("selection = %q, want %q", code.Selection, tc.selection)
			}
			if tc.activeLine != "" && code.ActiveLine != tc.activeLine {
				t.Errorf("active line = %q, want %q", code.ActiveLine, tc.activeLine)
			}
			if Contrast(code.Text, code.Selection) < 4.5 {
				t.Errorf("text/selection contrast %.2f:1, want 4.5:1", Contrast(code.Text, code.Selection))
			}
			if Contrast(code.Text, code.ActiveLine) < 4.5 {
				t.Errorf("text/active line contrast %.2f:1, want 4.5:1", Contrast(code.Text, code.ActiveLine))
			}
			if err := Validate(def); err != nil {
				t.Fatalf("imported theme invalid: %v", err)
			}
			if tc.name == "unreadable selection falls back to derived" {
				baseCode := baseline.EditorDark
				if code.Selection != baseCode.Selection {
					t.Errorf("fallback selection = %q, want derived %q", code.Selection, baseCode.Selection)
				}
				if code.ActiveLine != baseCode.ActiveLine {
					t.Errorf("fallback active line = %q, want derived %q", code.ActiveLine, baseCode.ActiveLine)
				}
			}
		})
	}
}

func TestCompositeOverKeepsAlpha(t *testing.T) {
	cases := []struct {
		fg, bg, want string
	}{
		{"#F5F5F514", "#1E1E1E", "#2f2f2f"},
		{"#F5F5F500", "#101820", "#101820"},
		{"#F5F5F5", "#101820", "#f5f5f5"},
		{"#fff8", "#000000", "#888888"},
		{"#0f08", "#000000", "#008800"},
	}
	for _, tc := range cases {
		got, ok := compositeOver(tc.fg, tc.bg)
		if !ok || got != tc.want {
			t.Errorf("compositeOver(%q, %q) = %q, %v; want %q", tc.fg, tc.bg, got, ok, tc.want)
		}
	}
}

func TestValidateChecksSelectionAndActiveLineContrast(t *testing.T) {
	def := Default()
	def.EditorDark.Selection = def.EditorDark.Text
	if err := Validate(def); err == nil || !strings.Contains(err.Error(), "selection") {
		t.Fatalf("low-contrast selection accepted: %v", err)
	}
	def = Default()
	def.EditorLight.ActiveLine = def.EditorLight.Text
	if err := Validate(def); err == nil || !strings.Contains(err.Error(), "active line") {
		t.Fatalf("low-contrast active line accepted: %v", err)
	}
}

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
	if def.ID != "shiqing" || def.Light.Paper != "#fcfdfd" || def.Dark.Paper != "#161b1f" || def.Light.Accent != "#1d5c99" || def.Dark.Accent != "#7aaee4" {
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

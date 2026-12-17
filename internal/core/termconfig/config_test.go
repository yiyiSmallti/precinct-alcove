package termconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTerminalImports(t *testing.T) {
	orig := Default()
	p, err := parse(orig, "Ghostty", "config", `font-family = "Mono One"
font-family = Fallback
font-size = 15.5
adjust-cell-height = +25%
theme = Dracula
cursor-style = bar
cursor-style-blink = false
macos-option-as-alt = true
copy-on-select = clipboard
palette = 0xf=#abcdef
palette = 99=#ffffff
background = 102030
command = ignore`)
	if err != nil || p.Font != "Mono One" || p.Size != 15.5 || p.Height != 1.25 || p.Cursor != "bar" || p.Blink || !p.Alt || !p.Copy || p.Colors["color15"] != "#abcdef" || len(p.Colors) != 2 || len(orig.Colors) > 0 || p.Shell != "" {
		t.Fatal(p, err)
	}
	p, err = parse(p, "Kitty", "kitty.conf", `font_family family="Mono Two" style=Bold
color1 #abc # note
cursor_shape beam
cursor_blink_interval 0
scrollback_lines 7000
selection_foreground #abcdef`)
	if err != nil || p.Font != "Mono Two" || p.Colors["color1"] != "#aabbcc" || p.Colors["selection-foreground"] != "#abcdef" || p.Rows != 7000 {
		t.Fatal(p, err)
	}
	p, err = parse(p, "Warp", "demo.yaml", `background: {top: "#123456"}
foreground: "#fedcba"
accent: "#f00"
terminal_colors:
  bright:
    green: "#00ff00"`)
	if err != nil || p.Themes["Warp · demo"]["color10"] != "#00ff00" || p.Themes[p.Theme]["cursor-color"] != "#ff0000" || len(p.Colors) != 0 {
		t.Fatal(p, err)
	}
	if _, err = parse(p, "Warp", "bad", "foreground: red"); err == nil {
		t.Fatal("invalid theme accepted")
	}
}
func TestTerminalCommandScopeAndInput(t *testing.T) {
	q := Command{Project: "one", Text: "echo a\r\n\n echo b", Enter: true}
	if q.Visible("two") || !q.Visible("one") || q.Input(false) != "echo a; echo b\r" || q.Input(true) != "echo a & echo b\r" {
		t.Fatal(q)
	}
	q.Enter = false
	q.Project = ""
	if !q.Visible("two") || q.Input(false) != "echo a; echo b" {
		t.Fatal(q)
	}
}
func TestTerminalConfigPreservesFields(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "terminal.json")
	raw := `{"Future":123,"Commands":[{"ID":"id","Other":true}]}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	p.Commands[0].Label = "build"
	p.Font = "Test"
	if err = p.Save(root); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(path + ".bak")
	data, _ := os.ReadFile(path)
	var check struct {
		Future   int
		Commands []struct {
			Other bool
			Label string
		}
	}
	if string(old) != raw || json.Unmarshal(data, &check) != nil || check.Future != 123 || len(check.Commands) != 1 || !check.Commands[0].Other || check.Commands[0].Label != "build" {
		t.Fatal(string(data))
	}
}

func TestTerminalThemeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "midnight.conf")
	if err := os.WriteFile(path, []byte("foreground #eeeeee\nbackground #111111\ncolor0 #000000\ncursor_blink_interval 0 linear\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := Import(Default(), "Kitty", path)
	if err != nil || p.Blink || p.Theme != "Kitty · midnight" || p.Themes[p.Theme]["color0"] != "#000000" {
		t.Fatal(p, err)
	}
	again, err := Import(p, "Kitty", path)
	if err != nil || len(again.Themes) != 2 || len(p.Themes) != 1 {
		t.Fatal(again, err)
	}
}

func TestTerminalOptionSideImport(t *testing.T) {
	for _, tt := range []struct {
		source, line string
		alt          bool
		side         string
	}{
		{"Ghostty", "macos-option-as-alt = left", true, "left"},
		{"Ghostty", "macos-option-as-alt = right", true, "right"},
		{"Ghostty", "macos-option-as-alt = true", true, ""},
		{"Ghostty", "macos-option-as-alt = false", false, ""},
		{"Kitty", "macos_option_as_alt left", true, "left"},
		{"Kitty", "macos_option_as_alt both", true, ""},
		{"Kitty", "macos_option_as_alt no", false, ""},
	} {
		p := Default()
		p.Alt, p.AltSide = !tt.alt, "right"
		p, err := parse(p, tt.source, "config", tt.line)
		if err != nil || p.Alt != tt.alt || p.AltSide != tt.side {
			t.Errorf("%s: alt=%v side=%q %v", tt.line, p.Alt, p.AltSide, err)
		}
		root := t.TempDir()
		if err := p.Save(root); err != nil {
			t.Fatal(err)
		}
		if got, err := Read(root); err != nil || got.AltSide != tt.side {
			t.Errorf("%s: read back %q %v", tt.line, got.AltSide, err)
		}
	}
	p := Default()
	p.AltSide = "middle"
	if p.Validate() == nil {
		t.Fatal("an unknown side was accepted")
	}
}

func TestTrimIndent(t *testing.T) {
	for in, want := range map[string]string{
		"  a\n    b\n\n  c": "a\n  b\n\nc",
		"a\n  b":            "a\n  b",
		"  a\r\n\r\n  b\r":  "a\r\n\r\nb\r",
		"  \n ":             "  \n ",
	} {
		if got := TrimIndent(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// A file from before a field was keeps what terminals did then.
func TestOldFileKeepsDefaults(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "terminal.json"), []byte(`{"Size":18}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Read(root)
	d := Default()
	if err != nil || p.Size != 18 || p.Weight != d.Weight || !p.Ligatures || p.PadX != d.PadX || p.Scroll != 1 || !p.ClipboardWrite || p.InactiveOpacity != 1 {
		t.Fatalf("%+v %v", p, err)
	}
}

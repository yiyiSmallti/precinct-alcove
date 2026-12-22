package fileops

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildLaunch(t *testing.T) {
	file := LaunchTarget{Path: "/ws/a b.go", Line: 42, Column: 5}
	for _, c := range []struct {
		command, found string
		target         LaunchTarget
		want           []string
	}{
		{"code", "/bin/code", file, []string{"--goto", "/ws/a b.go:42:5"}},
		{"cursor -r", "/bin/cursor", LaunchTarget{Path: "/ws/a", Line: 1}, []string{"-r", "--goto", "/ws/a:1"}},
		{"zed", "/bin/zed", file, []string{"/ws/a b.go:42:5"}},
		{"code", "/bin/code", LaunchTarget{Path: "/ws", IsDir: true}, []string{"/ws"}},
		{"goland", "/bin/goland", file, []string{"--line", "42", "/ws/a b.go"}},
		{"open -a 'Sublime Text'", "/usr/bin/open", file, []string{"-a", "Sublime Text", "/ws/a b.go"}},
		{"ed --at={line}:{col} {file}", "/bin/ed", file, []string{"--at=42:5", "/ws/a b.go"}},
		{"ed {file} {line}", "/bin/ed", LaunchTarget{Path: "/ws/{line}"}, []string{"/ws/{line}", "1"}},
	} {
		inv, err := BuildLaunch("darwin", ExternalEditor{Command: c.command}, c.found, c.target)
		if err != nil || inv.Exe != c.found || !slices.Equal(inv.Args, c.want) {
			t.Errorf("%s: %+v %v, want %q", c.command, inv, err, c.want)
		}
	}
}

func TestBuildLaunchBatchFile(t *testing.T) {
	ed := ExternalEditor{Command: "code"}
	inv, err := BuildLaunch("windows", ed, `C:\VS Code\bin\code.cmd`, LaunchTarget{Path: `C:\ws\a&calc.ts`, Line: 3})
	want := `/d /v:off /s /c ""C:\VS Code\bin\code.cmd" "--goto" "C:\ws\a&calc.ts:3""`
	if err != nil || inv.Exe != "cmd.exe" || inv.RawArgs != want {
		t.Errorf("%+v %v", inv, err)
	}
	if _, err := BuildLaunch("windows", ed, `C:\code.cmd`, LaunchTarget{Path: `C:\%PATH%`}); err == nil {
		t.Error("a path with % went to cmd.exe")
	}
	inv, err = BuildLaunch("windows", ed, `C:\Code.exe`, LaunchTarget{Path: `C:\%a%`})
	if err != nil || inv.Exe != `C:\Code.exe` {
		t.Errorf("%+v %v", inv, err)
	}
}

func TestEditors(t *testing.T) {
	if got := DefaultEditor(nil, ""); got.ID != "vscode" || len(EffectiveEditors(nil)) != 3 {
		t.Error("builtin:", got)
	}
	mine := []ExternalEditor{{ID: "a", Label: "A", Command: "a"}, {ID: "a", Label: "dup", Command: "x"}, {ID: "v", Label: "Vim", Command: "vim"}, {ID: "b", Label: "B", Command: "b"}}
	if got := EffectiveEditors(mine); len(got) != 2 || DefaultEditor(mine, "b").ID != "b" || DefaultEditor(mine, "gone").ID != "a" {
		t.Errorf("%+v", got)
	}
	for _, c := range []string{"", " ", `"code`, "nvim", "/usr/bin/vim -p", "a\nb"} {
		if ValidateEditorCommand(c) == nil {
			t.Errorf("%q passed", c)
		}
	}
}

func TestLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("runs a shell script")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "my editor")
	out := filepath.Join(dir, "out")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s|' \"$@\" > '"+out+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ed := ExternalEditor{ID: "m", Label: "M", Command: script}
	if err := Launch(ed, LaunchTarget{Path: "/ws/a b.go"}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, out); got != "/ws/a b.go|" {
		t.Error(got)
	}
	os.WriteFile(script, []byte("#!/bin/sh\nexit 3\n"), 0o755)
	if err := Launch(ed, LaunchTarget{Path: "/ws/a"}); err == nil {
		t.Error("an editor that failed passed as opened")
	}
	os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 4\n"), 0o755)
	began := time.Now()
	if err := Launch(ed, LaunchTarget{Path: "/ws/a"}); err != nil || time.Since(began) > 3500*time.Millisecond {
		t.Error("waited for an editor that stays open:", err)
	}
	ed.Command = "no-such-editor-here"
	if err := Launch(ed, LaunchTarget{Path: "/ws/a"}); err == nil || !strings.Contains(err.Error(), "没有找到") {
		t.Error(err)
	}
}

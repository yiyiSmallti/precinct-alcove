package app

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestTerminalShellSelection(t *testing.T) {
	p := termconfig.Default()
	p.Shell = "/bin/bash"
	t.Setenv("ALCOVE_TEST_PRIVATE", "local")
	l := termsess.Launch{Program: termsess.Codex}
	if !slices.Equal(l.Command(), TerminalCommand(l, p)) {
		t.Fatal("shell preference leaked into agent launch")
	}
	l.Program = termsess.Shell
	if runtime.GOOS == "windows" {
		p.Shell = "cmd"
	}
	argv := TerminalCommand(l, p)
	if runtime.GOOS != "windows" && argv[0] != p.Shell || !strings.Contains(argv[len(argv)-1], "ALCOVE_TEST_PRIVATE") {
		t.Fatal("lost shell or private variable filtering")
	}
	if got := windowsShell("WSL", `C:\work tree`); !slices.Equal(got, []string{"wsl.exe", "--cd", `C:\work tree`}) {
		t.Fatal(got)
	}
	if got := windowsShell("cmd", ""); !slices.Equal(got, []string{"cmd.exe"}) {
		t.Fatal(got)
	}
	if got := windowsShell("Git Bash", ""); len(got) != 3 || !strings.HasSuffix(got[0], "bash.exe") {
		t.Fatal(got)
	}
}

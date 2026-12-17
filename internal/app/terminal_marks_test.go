package app

import (
	"encoding/base64"
	"encoding/binary"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestPowerShellMarksCommands(t *testing.T) {
	for _, tt := range []struct {
		argv []string
		rest []string
		has  string
	}{
		{[]string{"powershell.exe", "-NoLogo", "-NoExit", "-Command", "Remove-Item Env:ALCOVE_X; "}, []string{"powershell.exe", "-NoLogo", "-NoExit"}, "Remove-Item Env:ALCOVE_X; "},
		{[]string{"pwsh.exe", "-NoLogo"}, []string{"pwsh.exe", "-NoLogo", "-NoExit"}, ""},
	} {
		given := slices.Clone(tt.argv)
		got := instrumentPowerShell(tt.argv)
		n := len(got)
		if n < 2 || got[n-2] != "-EncodedCommand" || !slices.Equal(got[:n-2], tt.rest) || !slices.Equal(tt.argv, given) {
			t.Fatalf("%q became %q", tt.argv, got)
		}
		raw, err := base64.StdEncoding.DecodeString(got[n-1])
		if err != nil {
			t.Fatal(err)
		}
		var u []uint16
		for i := 0; i < len(raw); i += 2 {
			u = append(u, binary.LittleEndian.Uint16(raw[i:]))
		}
		script := string(utf16.Decode(u))
		if !strings.HasPrefix(script, tt.has) || !strings.HasSuffix(script, powerShellMarks) {
			t.Fatal("lost part of the script:", script)
		}
	}
	for path, want := range map[string]bool{`C:\Program Files\PowerShell\7\pwsh.exe`: true, "powershell.exe": true, "cmd.exe": false, `C:\Git\bin\bash.exe`: false} {
		if isPowerShell(path) != want {
			t.Error(path)
		}
	}
}

func TestWindowsShellEnv(t *testing.T) {
	if env := windowsShellEnv("Git Bash", false, ""); len(env) != 1 || !strings.HasPrefix(env[0], `PS0=\e]777;notify;alcove-history;`) {
		t.Fatal(env)
	}
	if env := windowsShellEnv("WSL", false, "A/p"); len(env) != 2 || env[1] != "WSLENV=A/p:PS0/u" {
		t.Fatal(env)
	}
	if windowsShellEnv("cmd", false, "") != nil || windowsShellEnv("", false, "") != nil || windowsShellEnv("WSL", true, "") != nil {
		t.Fatal("changed an environment that is not bash's, or the user's own PS0")
	}
}

func TestTerminalShellKind(t *testing.T) {
	p := termconfig.Default()
	p.Shell = "cmd"
	if terminalShellKind("windows", termsess.Shell, p) != "cmd" || terminalShellKind("windows", termsess.Codex, p) != "" || terminalShellKind("darwin", termsess.Shell, p) != "" {
		t.Fatal("wrong shell")
	}
	p.Shell = "PowerShell"
	if terminalShellKind("windows", termsess.Shell, p) != "" {
		t.Fatal("PowerShell taken for cmd")
	}
}

// Only a resident host clears a terminal for another: it is never typed into
// instead.
func TestRemoteTerminalClearIsNotInput(t *testing.T) {
	c := &fakeController{}
	_, ok, err := callADE(t, &App{Terminals: c}, mesh.MethodTerminalInput, mesh.TerminalInputRequest{WorkspaceID: "w", SessionID: "s", Clear: true})
	if !ok || err == nil || len(c.inputs) != 0 {
		t.Fatalf("handled=%v err=%v inputs=%q", ok, err, c.inputs)
	}
}

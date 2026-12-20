package termsess

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestPluginLaunch(t *testing.T) {
	t.Setenv("PLUGIN_TEST_API_KEY", "mine")
	l := Launch{Program: Claude, ID: "t", Node: "node", HookFile: "h", SettingsFile: "s.json", LoginShell: "/bin/sh"}
	if l.CommandLine() == "" || !strings.Contains(strings.Join(l.Command(), " "), "PLUGIN_TEST_API_KEY") {
		t.Fatal(l.Command())
	}
	matcher := func() string {
		var out struct {
			Hooks map[string][]struct{ Matcher string }
		}
		if err := json.Unmarshal(l.ClaudeSettings(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Hooks["PreToolUse"][0].Matcher
	}
	if matcher() != TerminalTools {
		t.Error("every tool call is reported without a plugin asking:", matcher())
	}
	l.AllTools = true
	if matcher() != "" {
		t.Error("only some tool calls are reported:", matcher())
	}
	if runtime.GOOS == "windows" {
		return
	}
	out := filepath.Join(t.TempDir(), "out")
	l.Raw = `printf '%s|' "$PLUGIN_TEST_API_KEY" "it's" > '` + out + `'; exit 3`
	// The user's own settings for the agent stay; a plugin's value wins.
	l.ExtraEnv = []string{"PLUGIN_TEST_API_KEY=set", "MINE=1"}
	l.PluginEnv = []string{"PLUGIN_TEST_API_KEY=given"}
	if !slices.Contains(l.Env(), "MINE=1") {
		t.Error(l.Env())
	}
	if !slices.Contains(l.Env(), "PLUGIN_TEST_API_KEY=given") {
		t.Error(l.Env())
	}
	argv := l.Command()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), l.Env()...)
	err := cmd.Run()
	got, _ := os.ReadFile(out)
	if cmd.ProcessState.ExitCode() != 3 || string(got) != "given|it's|" {
		t.Errorf("ran %q: %q %v", argv, got, err)
	}
}

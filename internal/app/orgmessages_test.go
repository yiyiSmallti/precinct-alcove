package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The native refusal names only the executors that would run here, by the
// names the picker uses: never one that is not installed.
func TestOrgNativeRefusalNamesInstalledExecutors(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "cmd")
	if err := os.WriteFile(cmd, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	m := &alrt.Manager{}
	a := &App{Runtimes: m}
	msg := a.orgNativeRefusal()
	if !strings.Contains(msg, "本机模式不支持") || strings.Contains(msg, "Index") || strings.Contains(msg, "DSH") {
		t.Fatalf("nothing installed: %q", msg)
	}
	m.IndexBin = cmd
	for _, sp := range []alrt.ProviderSpec{
		{Kind: "codex", Title: "Codex", Plugin: "@precinct/codex", Command: cmd},
		{Kind: "codex-native", Title: "Codex（本机）", Plugin: "@precinct/codex", Command: cmd, Mode: "native"},
	} {
		if err := m.RegisterProvider(sp); err != nil {
			t.Fatal(err)
		}
	}
	msg = a.orgNativeRefusal()
	if !strings.HasSuffix(msg, "请换用 内置执行者 或 Codex。") || strings.Contains(msg, "dsh") || strings.Contains(msg, "本机）") {
		t.Fatalf("Index and managed Codex: %q", msg)
	}
}

func TestBuiltinExecutorAgentTitle(t *testing.T) {
	if got := agentTitle(indexAgent); got != "内置执行者" {
		t.Fatalf("agentTitle(index) = %q", got)
	}
	if got := agentTitle("index"); got != "内置执行者" {
		t.Fatalf("agentTitle(index) = %q", got)
	}
}

func TestExecutorTitle(t *testing.T) {
	for _, c := range []struct{ kind, title, mode, want string }{
		{"index", "", "", "内置执行者"},
		{"dsh", "dsh", "managed", "旧版 内置执行者"},
		{"codex", "Codex", "managed", "Codex"},
		{"codex-native", "Codex（本机）", "native", "Codex · 本机"},
		{"pi", "", "managed", "pi"},
	} {
		if got := executorTitle(c.kind, c.title, c.mode); got != c.want {
			t.Errorf("executorTitle(%q, %q, %q) = %q, want %q", c.kind, c.title, c.mode, got, c.want)
		}
	}
}

package agents

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func TestCatalogCoverage(t *testing.T) {
	if len(Catalog) != 48 {
		t.Fatal(len(Catalog))
	}
	ids := map[string]bool{}
	for _, a := range Catalog {
		if a.ID == "" || ids[a.ID] || a.Home == "" || a.Title == "" || len(a.Argv("")) == 0 {
			t.Fatal(a)
		}
		ids[a.ID] = true
	}
	for id := range acpLaunches {
		if !ids[id] {
			t.Fatal(id)
		}
	}
	for _, id := range []string{"gemini", "opencode", "goose", "kimi", "qwen-code", "cline", "copilot", "cursor", "antigravity"} {
		a, ok := Get(id)
		spec, support := a.ACP()
		if !ok || !support || len(spec.Args) == 0 {
			t.Fatal(id)
		}
	}
	dir := t.TempDir()
	name := "cbc"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(""), 0700); err != nil {
		t.Fatal(err)
	}
	mini, _ := Get("minimax-code")
	if got := mini.Argv("logout"); got[len(got)-1] != "logout " {
		t.Fatal(got)
	}
	a, _ := Get("codebuddy")
	if a.Resolve(dir, "") != p || strings.Join(a.Argv("-test"), " ") != "codebuddy -- -test" {
		t.Fatal(a)
	}
}
func TestLaunchSettings(t *testing.T) {
	s := Settings{Root: t.TempDir(), Secrets: &credentials.MemorySecrets{}}
	if err := s.Save("gemini", LaunchOptions{}); err != nil {
		t.Fatal(err)
	}
	p := s.file("gemini")
	if err := os.WriteFile(p, []byte(`{"future":{"value":9}}`), 0600); err != nil {
		t.Fatal(err)
	}
	o := LaunchOptions{Preferences: Preferences{Path: "other", Disabled: true, Surface: "terminal"}, Env: []string{"TOKEN=hidden"}, Args: []string{"--name", "a b"}}
	if err := s.Save("gemini", o); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p, p + ".bak"} {
		b, e := os.ReadFile(f)
		if e != nil || strings.Contains(string(b), "hidden") || !strings.Contains(string(b), "future") {
			t.Fatal(e, string(b))
		}
	}
	v, e := s.Load("gemini")
	if e != nil || v.AutoUpdate || !v.Disabled || v.Env[0] != o.Env[0] || v.Args[1] != "a b" {
		t.Fatal(e, v)
	}
	if _, err := s.Resolve(t.Context(), "gemini", true); err == nil {
		t.Fatal("disabled agent ran")
	}
	o.Env = []string{"ALCOVE_TERMINAL_SOCKET=x"}
	if s.Save("gemini", o) == nil {
		t.Fatal("reserved variable accepted")
	}
}

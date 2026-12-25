package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestNewTaskLocalAgentOnce(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	report := &agents.Report{}
	for _, id := range []string{"claude", "codex", "agy"} {
		a, _ := agents.Get(id)
		report.Agents = append(report.Agents, agents.Status{Agent: a, Path: "/fake/" + id})
	}
	if _, err := s.App.SyncLocalAgentBots(report.InstalledAgents()); err != nil {
		t.Fatal(err)
	}
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.agents.report = report
	s.page = pageWS + v.ws.ID
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.contacts) >= 6 })
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("%v: %v", err, tt.Texts())
		}
		tt.Frame()
	}
	click("运行时")
	shot(t, tt, "task-assignee")
	for _, st := range report.Agents {
		if !tt.HasText(st.Title + "（我的账号）") {
			t.Fatalf("duplicate or missing %s: %v", st.ID, tt.Texts())
		}
	}
	click("Codex（我的账号）")
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.draftRuntime != draftTerminal+"codex" {
		t.Fatalf("runtime %q", v.draftRuntime)
	}
}

func TestCodexModelAndRuntimeSelection(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.page = pageWS + v.ws.ID
	s.settings.DefaultRuntime = "codex"
	s.creds = []credentials.Credential{{ID: "route", Label: "test", Provider: "custom", Model: "gateway/selected-model"}}
	s.agents.report = &agents.Report{}
	s.availRuntimes = []alrt.ProviderInfo{
		{Kind: "index", Title: "Index", Ready: true, Builtin: true},
		{Kind: "codex", Title: "Codex", Ready: true},
		{Kind: "codex-native", Title: "Codex（本机）", Mode: "native", Ready: true},
	}
	s.mu.Unlock()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	if !tt.HasText("Codex · 托管") || !tt.HasText("selected-model") {
		t.Fatal(tt.Texts())
	}
	click("运行时")
	click("Codex · 本机")
	if tt.HasText("selected-model") || !tt.HasText("跟随本机配置") || v.draftRuntime != "codex-native" {
		t.Fatal(tt.Texts(), v.draftRuntime)
	}
	click("运行时")
	// The sidebar names the built-in executor too: choose in the open menu.
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !s.indexTask(v, nil) || !tt.HasText("交给 内置执行者") {
		t.Fatal(tt.Texts(), v.draftRuntime)
	}
	click("运行时")
	click("Codex · 托管（默认）")
	if s.indexTask(v, nil) || s.nativeModel(v, nil) || !tt.HasText("selected-model") {
		t.Fatal(tt.Texts(), v.draftRuntime)
	}
}

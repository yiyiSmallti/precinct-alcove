package app

import (
	"context"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
)

func TestSyncLocalAgentBots(t *testing.T) {
	a, err := New(Config{
		DataDir:        t.TempDir(),
		Secrets:        credentials.FileSecrets{Dir: t.TempDir()},
		MeshListenAddr: "-",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	claude, ok := agents.Get("claude")
	if !ok {
		t.Fatal("missing claude in catalog")
	}
	gemini, ok := agents.Get("gemini")
	if !ok {
		t.Fatal("missing gemini in catalog")
	}

	// 1. Detected local agents are added as bots and appear in Contacts and localSummaries (mobile snapshot).
	changed, err := a.SyncLocalAgentBots([]agents.Agent{claude, gemini})
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected changed=true on first sync")
	}

	for _, id := range []string{"claude", "gemini"} {
		b, err := a.Bots.Get(id)
		if err != nil {
			t.Fatalf("bot %s not registered: %v", id, err)
		}
		if b.Source != bots.SourceLocalAgent {
			t.Fatalf("bot %s source = %q, want %q", id, b.Source, bots.SourceLocalAgent)
		}
		if b.Avatar != LocalAgentAvatarPrefix+id {
			t.Fatalf("bot %s avatar = %q, want %q", id, b.Avatar, LocalAgentAvatarPrefix+id)
		}
	}

	// Claude gets claude-code executor; gemini has no runtime plugin executor by default.
	cb, _ := a.Bots.Get("claude")
	if len(cb.Hands.Executors) != 1 || cb.Hands.Executors[0] != "claude-code" {
		t.Fatalf("claude executors = %v, want [claude-code]", cb.Hands.Executors)
	}

	// Contacts (desktop) and localSummaries (mobile snapshot) both include them.
	foundContact := map[string]bool{}
	for _, ct := range a.Contacts() {
		foundContact[ct.ID] = true
	}
	if !foundContact["claude"] || !foundContact["gemini"] {
		t.Fatalf("Contacts missing local agent bots: %v", foundContact)
	}
	foundSummary := map[string]bool{}
	for _, s := range a.localSummaries() {
		foundSummary[s.ID] = true
	}
	if !foundSummary["claude"] || !foundSummary["gemini"] {
		t.Fatalf("localSummaries (mobile) missing local agent bots: %v", foundSummary)
	}

	// 2. Idempotent: syncing the same list again reports changed=false and keeps customizations.
	customFace := stoneface.ForID("code").String()
	if err := a.SetBotAvatar("claude", customFace, ""); err != nil {
		t.Fatal(err)
	}
	changed, err = a.SyncLocalAgentBots([]agents.Agent{claude, gemini})
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("expected changed=false on repeat sync")
	}
	cb, _ = a.Bots.Get("claude")
	if cb.Avatar != customFace {
		t.Fatalf("repeat sync overwrote custom avatar: %q", cb.Avatar)
	}
	// Restoring default avatar restores agent:claude.
	if err := a.SetBotAvatar("claude", "", ""); err != nil {
		t.Fatal(err)
	}
	cb, _ = a.Bots.Get("claude")
	if cb.Avatar != LocalAgentAvatarPrefix+"claude" {
		t.Fatalf("restore default avatar = %q, want %q", cb.Avatar, LocalAgentAvatarPrefix+"claude")
	}

	// 3. Uninstalled local agent is removed, while user-created bots with a catalog ID are never touched.
	if _, err := a.PutBot(bots.Def{
		ID:     "aider",
		Name:   "My Custom Aider",
		Source: bots.SourceSelf,
		Home:   a.Identity.ID,
	}, ""); err != nil {
		t.Fatal(err)
	}
	changed, err = a.SyncLocalAgentBots([]agents.Agent{claude})
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected changed=true when gemini removed")
	}
	if _, err := a.Bots.Get("gemini"); err != bots.ErrNotFound {
		t.Fatalf("expected gemini to be removed, got err=%v", err)
	}
	custom, err := a.Bots.Get("aider")
	if err != nil || custom.Source != bots.SourceSelf {
		t.Fatalf("custom self bot aider was modified or removed: %+v, err=%v", custom, err)
	}
}

func TestDetectLocalAgentBotsOnStart(t *testing.T) {
	codex, ok := agents.Get("codex")
	if !ok {
		t.Fatal("missing codex in catalog")
	}
	a, err := New(Config{
		DataDir:        t.TempDir(),
		Secrets:        credentials.FileSecrets{Dir: t.TempDir()},
		MeshListenAddr: "-",
		LocalAgentDetector: func(context.Context) []agents.Agent {
			return []agents.Agent{codex}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	a.detectLocalAgentBots(context.Background())
	b, err := a.Bots.Get("codex")
	if err != nil {
		t.Fatalf("expected codex bot after detectLocalAgentBots: %v", err)
	}
	if b.Source != bots.SourceLocalAgent || b.Name != "Codex" {
		t.Fatalf("unexpected codex bot: %+v", b)
	}
}

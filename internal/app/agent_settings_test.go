package app

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func TestLocalAgentDisabledPreservesContact(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &credentials.MemorySecrets{}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ag, _ := agents.Get("gemini")
	if _, err = a.SyncLocalAgentBots([]agents.Agent{ag}); err != nil {
		t.Fatal(err)
	}
	if err = a.AgentSettings().Save(ag.ID, agents.LaunchOptions{Preferences: agents.Preferences{Disabled: true}}); err != nil {
		t.Fatal(err)
	}
	if changed, err := a.SyncLocalAgentBots(nil); err != nil || changed {
		t.Fatal(changed, err)
	}
	if _, err = a.Bots.Get(ag.ID); err != nil {
		t.Fatal(err)
	}
}

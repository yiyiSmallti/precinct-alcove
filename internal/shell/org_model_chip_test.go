package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// TestOrgModelChipKeepsTheModelName: an org workspace's chip says the model the
// gateway runs with. The name has a floor (orgModelNameW), so a card narrowed
// by the side column takes the room from the other words in the foot instead
// of cutting the name down to 默… or a single letter.
func TestOrgModelChipKeepsTheModelName(t *testing.T) {
	s, tt := newShell(t)
	// A window narrow enough that the foot is at a tighter level than its
	// widest, where the name's own width is what it gets.
	tt.SetSize(700, 700)
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{
		ID: "w2", Name: "季度报表", Dir: t.TempDir(), Profile: "ws-w2", Owner: cloisterPluginName,
	})
	s.settings.OrganizationModels = map[string]app.OrganizationModel{"w2": {Model: "deepseek-v4-pro"}}
	v := s.view("w2")
	v.runtimeID = "rt2"
	s.byRuntime["rt2"] = "w2"
	s.focus("w2")
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	const name = "deepseek-v4-pro"
	if !tt.HasText(name) {
		t.Fatalf("the chip does not say the model; texts: %v", tt.Texts())
	}
	r, ok := tt.Find(name)
	if !ok {
		t.Fatal("no box for the model's name")
	}
	if r.W < orgModelNameW {
		t.Errorf("the model's name got %v wide, want at least %v", r.W, orgModelNameW)
	}
}

func TestOrgCatalogAfterApproval(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	// The workspace is visible before its grant is available.
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "org", Owner: cloisterPluginName})
	s.cloisterMember = cloisterMembership{Server: "https://example.org", State: "pending"}
	s.preloadOrgModels()
	if len(s.orgModels) != 0 {
		s.mu.Unlock()
		t.Fatal("loaded before approval")
	}
	s.cloisterMember.State = "approved"
	s.preloadOrgModels()
	entry := s.orgModels["org"]
	if len(s.orgModels) != 1 || entry == nil || !entry.loading {
		s.mu.Unlock()
		t.Fatal("expected automatic organization lookup")
	}
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !entry.loading })
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry.models != nil || entry.retryAt.IsZero() {
		t.Fatal("failed lookup cached as success")
	}
	s.preloadOrgModels()
	if entry.loading {
		t.Fatal("retried during backoff")
	}
	entry.retryAt = entry.retryAt.Add(-time.Minute)
	s.preloadOrgModels()
	if !entry.loading {
		t.Fatal("did not retry")
	}
	s.refreshCloisterStateLocked()
	s.finishOrgCatalog("org", entry, []string{"old"}, nil, false)
	if entry.models != nil || len(s.orgModels) != 0 {
		t.Fatal("accepted previous membership result")
	}
}

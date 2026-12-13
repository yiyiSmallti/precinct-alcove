package shell

import (
	"testing"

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

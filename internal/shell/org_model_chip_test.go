package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// TestOrgModelChipKeepsTheModel: an org workspace's chip says the service, the
// model and its effort. A card narrowed by the side column takes that room
// from the service's name first, so the model and its effort keep their least
// width: 组织… still says where the turn goes, 默… said nothing.
func TestOrgModelChipKeepsTheModel(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(900, 760)
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{
		ID: "w2", Name: "季度报表", Dir: t.TempDir(), Profile: "ws-w2", Owner: cloisterPluginName,
	})
	s.settings.OrganizationModels = map[string]app.OrganizationModel{"w2": {Model: "auto"}}
	v := s.view("w2")
	v.runtimeID = "rt2"
	s.byRuntime["rt2"] = "w2"
	s.focus("w2")
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	tail := " · auto · 默认"
	if !tt.HasText(tail) {
		t.Fatalf("the chip does not say the model and its effort; texts: %v", tt.Texts())
	}
	r, ok := tt.Find(tail)
	if !ok {
		t.Fatal("no box for the model's words")
	}
	if r.W < orgModelTailW {
		t.Errorf("the model and its effort got %v wide, want at least %v", r.W, orgModelTailW)
	}
}

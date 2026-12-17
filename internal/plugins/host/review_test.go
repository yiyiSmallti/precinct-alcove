package host

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

func TestExtensionReview(t *testing.T) {
	a := &pkg.Alcove{Capabilities: []string{"browser", "background"}}
	p := Plan{Package: &pkg.Package{Alcove: a}, Replaces: &Installed{Capabilities: []string{"background", "browser"}}}
	if p.NeedsReview() {
		t.Fatal("reordered permissions")
	}
	a.Capabilities = a.Capabilities[:1]
	if !p.NeedsReview() {
		t.Fatal("permission removal ignored")
	}
	a.Capabilities = p.Replaces.Capabilities
	a.Contributes = &pkg.Contributions{Hooks: []pkg.Hook{{Event: "editor.save.after", Command: "run"}}}
	if !p.NeedsReview() {
		t.Fatal("new hook ignored")
	}
}

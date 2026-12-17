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

// The same version of a plugin from elsewhere, and a panel it did not have,
// are new things to agree to.
func TestExtensionReviewSourceAndPanels(t *testing.T) {
	old := &Installed{Source: GitSource + "https://example.org/a.git @ 111"}
	a := &pkg.Alcove{}
	p := Plan{Package: &pkg.Package{Alcove: a}, Replaces: old}
	for source, want := range map[string]bool{
		GitSource + "https://example.org/a.git @ 222": false,
		GitSource + "https://example.org/b.git @ 111": true,
		FolderSource + "/tmp/a":                       true,
		MarketSource:                                  true,
		BundledSource:                                 true,
		"":                                            true,
	} {
		if p.Source = source; p.NeedsReview() != want {
			t.Errorf("from %q: review = %v", source, !want)
		}
	}
	old.Source, p.Source = BundledSource, MarketSource
	if p.NeedsReview() {
		t.Error("the market's update of a bundled plugin is another source")
	}
	old.Source, p.Source = "", BundledSource
	if p.NeedsReview() {
		t.Error("a record from before sources were kept is asked about")
	}
	a.Contributes = &pkg.Contributions{Panels: []pkg.Panel{{Named: pkg.Named{ID: "new", Title: "新面板"}, Items: []pkg.PanelItem{{Text: "x"}}}}}
	if !p.NeedsReview() {
		t.Error("a new panel is not asked about")
	}
	old.Contributes = a.Contributes
	if p.NeedsReview() {
		t.Error("the same panel is asked about")
	}
}

func TestInstalledScope(t *testing.T) {
	org := Installed{Name: "acme", Targets: []string{"acme"}}
	data := Installed{Name: "data"}
	for _, c := range []struct {
		r              Installed
		kind           string
		enabled, shown bool
	}{
		{org, "acme", true, true}, {org, "personal", false, false},
		{data, "personal", false, true}, {data, "acme", false, true},
		{Installed{Name: "data", Incomplete: true}, "personal", false, false},
		{Installed{Name: "mine", Targets: []string{"personal"}}, "acme", false, false},
	} {
		if c.r.EnabledFor(c.kind) != c.enabled || c.r.ShownFor(c.kind) != c.shown {
			t.Errorf("%+v in %s", c.r, c.kind)
		}
	}
}

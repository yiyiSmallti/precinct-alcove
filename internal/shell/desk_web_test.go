package shell

import (
	"testing"

	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
)

// A page shown only in a main tab or a window of its own is in use: tidying
// the side columns, or the agent closing its browser, must not end it.
func TestDeskKeepsBrowserPages(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	d := &v.desk
	docked, popped := d.layout.NewPage(), d.layout.NewPage()
	d.layout.Open(d.layout.Root, docked)
	d.windows = map[string]*deskWindow{popped.Key(): {tab: popped}}
	side := tabIDBrowser("profile:one")
	v.homeSide.tab(sideTab{kind: tabBrowser, id: side})
	a, b, c := &browserTab{url: "https://example.invalid/a"}, &browserTab{}, &browserTab{}
	s.extraWeb = map[string]*browserTab{"w|" + docked.Resource: a, "w|" + popped.Resource: b, "w|" + side: c}
	s.browsers["w"] = &browserTab{}
	if got := s.detachStrayWeb(); len(got) != 0 {
		t.Fatal("pages in use were retired", len(got))
	}
	s.mu.Unlock()
	s.closeBrowser("w")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.browsers["w"] != nil || s.webTabOf("w", side) != nil || s.webTabOf("w", docked.Resource) != a || s.webTabOf("w", popped.Resource) != b {
		t.Fatal("closing the agent's browser retired the wrong pages")
	}
	s.closeDeskTab(v, docked.Key())
	if s.webTabOf("w", docked.Resource) != nil || d.returnURLs[docked.Key()] != a.url {
		t.Fatal("a closed main tab kept its page, or forgot its address")
	}
}

// A profile page moved out of a column ends with its main tab, unless a
// column still shows it.
func TestDeskClosesMovedProfilePage(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deskStart(v, tabs.Center)
	d := &v.desk
	tab := tabs.Tab{Kind: tabs.Browser, Resource: tabIDBrowser("profile:one")}
	page := &browserTab{}
	s.extraWeb = map[string]*browserTab{"w|" + tab.Resource: page}
	v.homeSide.tab(sideTab{kind: tabBrowser, id: tab.Resource})
	d.layout.Open(d.layout.Root, tab)
	s.closeDeskTab(v, tab.Key())
	if s.webTabOf("w", tab.Resource) != page {
		t.Fatal("the column lost its page")
	}
	v.homeSide.closeTab(tab.Resource)
	d.layout.Open(d.layout.Root, tab)
	s.closeDeskTab(v, tab.Key())
	if s.webTabOf("w", tab.Resource) != nil {
		t.Fatal("the page outlived its last tab")
	}
}

func TestDeskBrowserTools(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PickFiles = func() ([]string, error) { return nil, nil }
	s.deskStart(v, tabs.Center)
	d := &v.desk
	tab := d.layout.NewPage()
	d.layout.Open(d.layout.Root, tab)
	d.sync(v)
	page := &browserTab{}
	s.extraWeb = map[string]*browserTab{"w|" + tab.Resource: page}
	if !s.webShowing(v, page) || s.designInputFor(v, page) != &v.tasks["chat-a"].input {
		t.Fatal("a design note in a main tab lost its conversation")
	}
	s.openWebProfile(v, page, tabIDBrowser("workspace"))
	if d.pending == nil || v.homeSide.find(tabIDBrowser("workspace")) != nil {
		t.Fatal("the profile opened out of sight")
	}
	d.pending()
	if d.selected().Resource != tabIDBrowser("workspace") || s.webShowing(v, page) {
		t.Fatal("the profile did not open beside the page")
	}
}

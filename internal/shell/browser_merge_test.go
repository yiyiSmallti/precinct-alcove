package shell

import (
	"errors"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
)

// The Agent works in the shared profile's tabs alone, and closing one takes
// it out of the main tabs too.
func TestAgentTabsAcrossDesk(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	d := &v.desk
	docked := d.layout.NewPage()
	d.layout.Open(d.layout.Root, docked)
	private := tabIDBrowser("profile:one")
	v.homeSide.tab(sideTab{kind: tabBrowser, id: private})
	page, own := &browserTab{}, &browserTab{}
	s.extraWeb = map[string]*browserTab{"w|" + docked.Resource: page, "w|" + private: own}
	s.mu.Unlock()
	x, err := s.ControlBrowser(t.Context(), "w", browserctl.Command{Op: "tab_list"})
	if list, _ := x.([]controlledTab); err != nil || len(list) != 1 || list[0].Page != docked.Resource || !list[0].Current {
		t.Fatalf("%v %v", x, err)
	}
	if _, err := s.ControlBrowser(t.Context(), "w", browserctl.Command{Op: "snapshot", Page: private}); err == nil {
		t.Fatal("the Agent reached a page of another profile")
	}
	if _, err := s.closeControlledTab(t.Context(), "w", docked.Resource, page); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.usesWeb(docked.Resource) || s.webTabOf("w", docked.Resource) != nil || s.webTabOf("w", private) != own {
		t.Fatal("the wrong tab closed")
	}
}

// A tab of the Agent's needs its place in a column before its page is made,
// and leaves none behind when the page cannot be.
func TestAgentTabPlace(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	s.browsers["w"] = &browserTab{}
	s.mu.Unlock()
	if _, err := s.ControlBrowser(t.Context(), "w", browserctl.Command{Op: "tab_create"}); !errors.Is(err, errNoBrowser) {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.usesWebTab(tabIDBrowser("agent-00000001")) {
		t.Fatal("a failed tab stayed")
	}
}

// A takeover outlives the closing and the moving of the tab it began in.
func TestBrowserTakeoverFollowsPages(t *testing.T) {
	s := New(nil)
	a, b, moved := &browserTab{}, &browserTab{}, &browserTab{}
	s.browsers["w"] = a
	s.extraWeb = map[string]*browserTab{"w|web:2": b}
	s.holdBrowser("w", b, true)
	delete(s.extraWeb, "w|web:2")
	if !s.browserHeld("w") {
		t.Fatal("closing a tab handed the browser back")
	}
	s.inherit("w", moved, a)
	s.browsers["w"] = moved
	if !s.browserHeld("w") {
		t.Fatal("moving a tab handed the browser back")
	}
}

func TestAgentDownloadListed(t *testing.T) {
	tab := &browserTab{webTools: webTools{profile: &webProfile{downloads: []webDownload{{path: "/tmp/part", status: "已完成", done: true}, {path: "/tmp/other", status: "正在下载"}}}}}
	tab.settleDownload("/tmp/part", "/work/a.txt", nil)
	tab.settleDownload("/tmp/other", "/work/b.txt", errors.New("gone"))
	if got := tab.profile.downloads; got[0].path != "/work/a.txt" || !got[0].done || got[1].done || got[1].status == "正在下载" {
		t.Fatalf("%+v", got)
	}
}

package shell

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
)

func TestBrowserExtraPageLifetime(t *testing.T) {
	s := New(nil)
	a, b, main, other := &browserTab{}, &browserTab{}, &browserTab{}, &browserTab{}
	id := tabIDBrowser("profile:one")
	s.extraWeb = map[string]*browserTab{"a|" + id: a, "a|web:workspace": b, "aa|" + id: other}
	s.browsers["a"] = main
	tk := &taskView{}
	v := &wsView{tasks: map[string]*taskView{"task": tk}}
	tab := sideTab{kind: tabBrowser, id: id}
	v.homeSide.tab(tab)
	tk.side.tab(tab)
	tk.side.hide()
	v.homeSide.closeTab(id)
	if retired := s.detachExtraWeb("a", v); !slices.Equal(retired, []*browserTab{b}) || s.webTabOf("a", id) != a {
		t.Fatal("folded task lost its page")
	}
	tk.side.closeTab(id)
	a.busy = true
	if retired := s.detachExtraWeb("a", v); !slices.Equal(retired, []*browserTab{a}) || a.busy || s.webTabOf("a", id) != nil {
		t.Fatal("last close did not retire page")
	}
	s.extraWeb["a|"+id] = a
	retired := s.detachBrowser("a")
	if len(retired) != 2 || !slices.Contains(retired, a) || !slices.Contains(retired, main) || s.browsers["a"] != nil || len(s.extraWeb) != 1 || s.extraWeb["aa|"+id] != other {
		t.Fatal("incorrect workspace retirement")
	}
}

// Leaving a device retires its pages, and a removed task keeps its page
// until the removal can no longer be undone.
func TestBrowserStrayPages(t *testing.T) {
	s := New(nil)
	id := tabIDBrowser("profile:one")
	local, gone, remote := &browserTab{}, &browserTab{}, &browserTab{}
	tk := &taskView{}
	tk.side.tab(sideTab{kind: tabBrowser, id: id})
	here := &wsView{tasks: map[string]*taskView{"t": tk}}
	here.ws.ID = "here"
	there := &wsView{}
	there.homeSide.tab(sideTab{kind: tabBrowser, id: id})
	s.extraWeb = map[string]*browserTab{"here|" + id: local, "there|" + id: remote}
	s.browsers["there"] = gone
	s.views = map[string]*wsView{"there": there}
	s.remote.local = &localSnapshot{views: map[string]*wsView{"here": here}}
	if got := s.detachStrayWeb(); len(got) != 0 {
		t.Fatal("pages in use were retired while a device is shown")
	}
	s.views, s.remote.local = s.remote.local.views, nil
	if got := s.detachStrayWeb(); len(got) != 2 || !slices.Contains(got, gone) || !slices.Contains(got, remote) || s.webTabOf("here", id) != local {
		t.Fatal("the device's pages outlived it")
	}
	s.holdWeb(here, tk)
	delete(here.tasks, "t")
	if got := s.detachStrayWeb(); len(got) != 0 {
		t.Fatal("undo would bring back a tab without its page")
	}
	delete(s.heldWeb, tk)
	if got := s.detachStrayWeb(); !slices.Equal(got, []*browserTab{local}) {
		t.Fatal("the deleted task's page stayed")
	}
}

func TestBrowserSameDocumentRoute(t *testing.T) {
	s := New(nil)
	tab := &browserTab{url: "https://example.org/", address: "https://example.org/", webTools: webTools{profile: s.profileFor(""), panel: "design", note: "保留"}}
	s.syncBrowserRoute(tab, "https://example.org/orders")
	if tab.url != tab.address || tab.address != "https://example.org/orders" {
		t.Fatal(tab)
	}
	tab.address = "输入中"
	s.syncBrowserRoute(tab, "https://example.org/#/settings")
	s.syncBrowserRoute(tab, tab.url)
	tab.preview = true
	s.syncBrowserRoute(tab, "https://example.org/stale")
	tab.preview = false
	s.saves.pending.Wait()
	if len(tab.profile.History) != 2 || tab.profile.History[0].URL != tab.url || tab.address != "输入中" || tab.note != "保留" || tab.panel != "design" {
		t.Fatal(tab)
	}
}

func TestBrowserPauseThenFind(t *testing.T) {
	tab := &browserTab{webTools: webTools{panel: "design", note: "间距", designStarted: true, drawing: true}}
	tab.resetPanel()
	tab.panel = "find"
	tab.busy = true
	pause := tab.generation
	first := tab.beginFind()
	second := tab.beginFind()
	if first == second || tab.generation != pause {
		t.Fatal("typing invalidated pending pause")
	}
	tab.resetPanel()
	if !tab.drawing || tab.note != "间距" || !tab.designStarted || tab.findSeq == second {
		t.Fatal("lost design draft or retained stale search")
	}
	tab.resetTools()
	if tab.note != "" || tab.designStarted || tab.drawing {
		t.Fatal("draft survived new document")
	}
}

func TestBrowserHistoryPanelUndo(t *testing.T) {
	s, _ := newShell(t)
	p := s.profileFor("")
	tab := &browserTab{webTools: webTools{panel: "history", profile: p, pendingClear: "今天"}}
	now := time.Date(2026, 12, 17, 0, 10, 0, 0, time.FixedZone("test", -8*3600))
	p.Visit("https://a.test/", "昨晚", now.Add(-time.Hour))
	p.Visit("https://b.test/", "今天", now)
	s.clearHistory(tab, now)
	if len(p.History) != 1 || p.History[0].Title != "昨晚" {
		t.Fatal(p.History)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		pal := useTheme(c, s.settings.Appearance)
		ui.Column(c).Width(320).Children(func() { s.webPanel(c, pal, nil, tab) })
	}, 640, 480)
	click := func(label string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("撤销")
	if len(p.History) != 2 || len(tab.removed) != 0 {
		t.Fatal(p.History)
	}
	tab.pendingClear = "全部"
	click("取消")
	if len(p.History) != 2 || tab.pendingClear != "" {
		t.Fatal("cancel changed history")
	}
	tab.pendingClear = "全部"
	click("确认清除")
	if len(p.History) != 0 {
		t.Fatal(p.History)
	}
	click("撤销")
	s.saves.pending.Wait()
	_, saved, err := browser.Open(s.App.Layout.Root, "")
	if err != nil || len(saved.History) != 2 {
		t.Fatal(saved, err)
	}
}

func TestBrowserDesignViewportAndFrames(t *testing.T) {
	out := webInspection{Width: 300, Height: 200, Strokes: 1, Offscreen: true}
	if prompt, err := out.prompt("https://example.org", ""); err == nil || prompt != "" {
		t.Fatal("offscreen drawing accepted")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	cmd := exec.Command(node, "testdata/browser_design.cjs")
	cmd.Stdin = strings.NewReader(designScript)
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
}

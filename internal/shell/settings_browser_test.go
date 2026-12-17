package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func setBrowser(s *Shell, change func(*app.BrowserOptions)) {
	s.mu.Lock()
	s.setBrowserOpts(change)
	s.mu.Unlock()
	s.saves.pending.Wait()
}

// browserSettingsPage opens the 浏览器 page.
func browserSettingsPage(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	s, tt := newShell(t)
	tt.SetSize(1280, 1800)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	s.mu.Lock()
	s.prefs.tab = tabBrowserPage
	s.mu.Unlock()
	tt.Frame()
	return s, tt
}

func TestSettingsBrowserSavedAndReopened(t *testing.T) {
	s, tt := browserSettingsPage(t)
	if o := s.browserOpts(); o != (app.BrowserOptions{}) || o.PageZoom() != 100 {
		t.Fatalf("defaults %+v", o)
	}
	controls, ok := tt.Find("点链接时用 系统浏览器")
	for _, label := range []string{"让 Agent 使用浏览器", "按住 Shift 换一个打开"} {
		r, found := tt.Find(label)
		if !ok || !found {
			t.Fatalf("no %s", label)
		}
		tt.ClickAt(controls.X+12, r.Y+r.H/2) // the switch, after the row's name
		tt.Frame()
	}
	for _, label := range []string{"点链接时用 内置浏览器", "本机网址 系统浏览器"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	s.mu.Lock()
	s.browserUI.home = "user:secret@Example.com/start"
	s.saveBrowserHome()
	stale := s.settings
	stale.Browser = app.BrowserOptions{}
	s.setBrowserOpts(func(o *app.BrowserOptions) { o.Zoom, o.SleepHours = 125, 4 })
	s.saveSettings(stale) // another page's change, from before
	s.mu.Unlock()
	s.saves.pending.Wait()
	want := app.BrowserOptions{AgentOff: true, ShiftFlips: true, OpenLinks: "app", Localhost: "system", Zoom: 125, SleepHours: 4, Home: "https://Example.com/start"}
	if got := New(s.App).browserOpts(); got != want {
		t.Fatalf("reopened with %+v", got)
	}
	s.mu.Lock()
	s.browserUI.home = "two words"
	s.saveBrowserHome()
	s.mu.Unlock()
	if s.browserUI.homeErr == "" || s.browserOpts().Home != want.Home {
		t.Fatal("a search was taken for a home page")
	}
}

func TestSettingsBrowserLinkRules(t *testing.T) {
	app1 := app.BrowserOptions{OpenLinks: "app"}
	flips := app.BrowserOptions{ShiftFlips: true}
	for _, tc := range []struct {
		o     app.BrowserOptions
		url   string
		shift bool
		in    bool
	}{
		{app.BrowserOptions{}, "https://a.test/", false, false},
		{app.BrowserOptions{}, "https://a.test/", true, false},
		{app1, "https://a.test/", false, true},
		{app1, "https://a.test/", true, true},
		{app.BrowserOptions{OpenLinks: "app", ShiftFlips: true}, "https://a.test/", true, false},
		{flips, "https://a.test/", true, true},
		{app.BrowserOptions{Localhost: "app"}, "http://localhost:5173/x", false, true},
		{app.BrowserOptions{Localhost: "app"}, "http://127.0.0.1:80", false, true},
		{app.BrowserOptions{Localhost: "app"}, "https://a.test/", false, false},
		{app.BrowserOptions{OpenLinks: "app", Localhost: "system"}, "http://[::1]:3000/", false, false},
		{app1, "https://accounts.google.com/o/oauth2", false, false},
		{app1, "https://a.test/oauth?redirect_uri=http://localhost", false, false},
		{app1, "file:///etc/hosts", false, false},
	} {
		if got := linkInApp(tc.o, tc.url, tc.shift); got != tc.in {
			t.Errorf("%+v %s shift=%v: %v", tc.o, tc.url, tc.shift, got)
		}
	}
}

// A link in a reply and one in a terminal open where the settings say, and
// in the other browser with Shift held.
func TestSettingsBrowserLinksFollowed(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	var out []string
	kept := openURL
	openURL = func(raw string) { out = append(out, raw) }
	t.Cleanup(func() { openURL = kept })
	s.factory = func(string, *sleepingPage) (*mygo.WebView, error) { return nil, errors.New("no web view") }
	tt.Frame()
	if s.terminalLink(v, nil, nil, "https://a.test/0") {
		t.Fatal("the default is not the system's own way")
	}
	setBrowser(s, func(o *app.BrowserOptions) { o.OpenLinks, o.ShiftFlips = "app", true })
	tt.Frame()
	tabsOpen := func() (urls []string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, tab := range s.sideOf(v).tabs {
			urls = append(urls, tab.url)
		}
		return urls
	}
	if !s.terminalLink(v, nil, nil, "https://a.test/1") {
		t.Fatal("the terminal's link was left to the system")
	}
	s.linkMods.Store(0)
	var md func(string)
	root := ui.NewTester(func(c *ui.Context) {
		s.mu.Lock()
		defer s.mu.Unlock()
		md = s.extensionTheme(c).md.OnLink
	}, 200, 200)
	root.Frame()
	click := func(u string) { s.mu.Lock(); md(u); s.mu.Unlock() }
	click("https://a.test/2")
	if got := tabsOpen(); !slices.Equal(got, []string{"https://a.test/1", "https://a.test/2"}) || len(out) != 0 {
		t.Fatalf("tabs %v, system %v", got, out)
	}
	root.HoldModifiers(ui.Shift)
	root.Frame()
	click("https://a.test/3")
	if len(tabsOpen()) != 2 || !slices.Equal(out, []string{"https://a.test/3"}) {
		t.Fatalf("with Shift: tabs %v, system %v", tabsOpen(), out)
	}
	root.HoldModifiers(0)
	root.Frame()
	// Nothing is beside a link on another page.
	s.mu.Lock()
	s.page = PageTasks
	md("https://a.test/4")
	s.mu.Unlock()
	if len(out) != 2 {
		t.Fatalf("system %v", out)
	}
}

func TestSettingsBrowserNewTabProfile(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.factory = func(string, *sleepingPage) (*mygo.WebView, error) { return nil, errors.New("no web view") }
	open := func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.newBrowserTab(v)
		return browserScope("w1", s.sideOf(v).cur)
	}
	if open() != "" || open() != "" {
		t.Fatal("not shared by default")
	}
	setBrowser(s, func(o *app.BrowserOptions) { o.NewTabs = app.BrowserTabsIsolated })
	if a, b := open(), open(); a != "workspace:w1" || a != b {
		t.Fatal(a, b)
	}
	setBrowser(s, func(o *app.BrowserOptions) { o.NewTabs = app.BrowserTabsNamed + "设计" })
	if a, b := open(), open(); a != "named:设计" || a != b {
		t.Fatal(a, b)
	}
	if n := len(s.sideOf(v).tabs); n != 6 {
		t.Fatalf("%d tabs", n)
	}
}

func TestSettingsBrowserPageOptions(t *testing.T) {
	o := browserPageOptions("", app.BrowserOptions{})
	if o.Page.ZoomFactor != 1 || o.Page.UserAgent != "" || o.Page.UserAgentSuffix != "" {
		t.Fatalf("%+v", o.Page)
	}
	o = browserPageOptions("", app.BrowserOptions{Zoom: 150, Identity: app.BrowserAsCustom, UserAgent: "Test/1"})
	if o.Page.ZoomFactor != 1.5 || o.Page.UserAgent != "Test/1" {
		t.Fatalf("%+v", o.Page)
	}
	if _, suffix := browserIdentity(app.BrowserOptions{Identity: app.BrowserAsSafari}, "darwin"); suffix == "" {
		t.Fatal("no Safari")
	}
	if userAgentText("a\nb") != "" || userAgentText(" Test/1 ") != "Test/1" {
		t.Fatal("identity text")
	}
}

func TestSettingsBrowserDownloadFolder(t *testing.T) {
	s, _ := newShell(t)
	dir, system := t.TempDir(), t.TempDir()
	event := func() *mygo.DownloadEvent {
		return &mygo.DownloadEvent{SuggestedName: "../a.zip", Path: filepath.Join(system, "a.zip")}
	}
	e := event()
	if s.placeDownload(e); e.Path != filepath.Join(system, "a.zip") {
		t.Fatal(e.Path)
	}
	setBrowser(s, func(o *app.BrowserOptions) { o.Downloads = dir })
	if err := os.WriteFile(filepath.Join(dir, "a.zip"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Two at once, neither on disk yet, do not share a name either.
	for _, name := range []string{"a (2).zip", "a (3).zip"} {
		e = event()
		if s.placeDownload(e); e.Path != filepath.Join(dir, name) {
			t.Fatalf("%s, want %s", e.Path, name)
		}
	}
	setBrowser(s, func(o *app.BrowserOptions) { o.Downloads = filepath.Join(dir, "gone") })
	e = event()
	if s.placeDownload(e); e.Path != filepath.Join(system, "a.zip") || s.notice == "" {
		t.Fatal(e.Path, s.notice)
	}
}

func TestSettingsBrowserSitePermissions(t *testing.T) {
	s, _ := newShell(t)
	kept := webRemembersGrants
	webRemembersGrants = false
	t.Cleanup(func() { webRemembersGrants = kept })
	tab := &browserTab{webTools: webTools{profile: s.profileFor("")}}
	asked, answer := 0, 1
	s.askPermission = func(mygo.MessageOptions) int { asked++; return answer }
	req := mygo.PermissionRequest{Origin: "https://meet.test/room", Permissions: []mygo.Permission{mygo.PermissionCamera}}
	ask := func(want bool, times int) {
		t.Helper()
		if got := s.permitSite(tab, req); got != want || asked != times {
			t.Fatalf("%v after %d questions, want %v after %d", got, asked, want, times)
		}
	}
	ask(true, 1) // once
	answer = 0
	ask(false, 2)
	answer = 2
	ask(true, 3)
	ask(true, 3) // always
	s.saves.pending.Wait()
	again := New(s.App)
	again.askPermission = func(mygo.MessageOptions) int { t.Fatal("asked again"); return 0 }
	if !again.permitSite(&browserTab{webTools: webTools{profile: again.profileFor("")}}, req) {
		t.Fatal("forgotten")
	}
	s.mu.Lock()
	grants := s.siteGrants()
	s.revokeSite(grants[0])
	s.mu.Unlock()
	answer = 0
	ask(false, 4)
	if len(grants) != 1 || grants[0].origin != "https://meet.test" {
		t.Fatalf("%+v", grants)
	}
}

func TestSettingsBrowserSleep(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	defer s.mu.Unlock()
	page := func() *browserTab {
		return &browserTab{url: "https://a.test/x", title: "A", webTools: webTools{profile: s.profileFor(""), zoom: 80}}
	}
	seen, hidden, agents, shared := page(), page(), page(), page()
	agents.agentAt = time.Now()
	s.browsers["w1"] = shared
	s.extraWeb = map[string]*browserTab{"w1|web:2": seen, "w1|web:3": hidden, "w1|web:agent-1": agents}
	for _, id := range []string{"web:3", "web:agent-1", "web:2"} {
		v.homeSide.tab(sideTab{kind: tabBrowser, id: id})
	}
	now := time.Now()
	later := now.Add(5 * time.Hour)
	if s.idlePages(now); len(s.idlePages(later)) != 0 {
		t.Fatal("pages sleep by default")
	}
	s.setBrowserOpts(func(o *app.BrowserOptions) { o.SleepHours = 4 })
	if len(s.idlePages(now.Add(3*time.Hour))) != 0 {
		t.Fatal("too early")
	}
	idle := s.idlePages(later)
	if len(idle) != 2 || !slices.ContainsFunc(idle, func(p idlePage) bool { return p.tab == hidden }) || !slices.ContainsFunc(idle, func(p idlePage) bool { return p.tab == shared }) {
		t.Fatalf("%+v", idle)
	}
	for _, p := range idle {
		if !s.sleepPage(p, []byte("state")) {
			t.Fatal("not put to sleep")
		}
	}
	if s.webTabOf("w1", "web:3") != nil || s.browsers["w1"] != nil || s.tabTitle(sideTab{kind: tabBrowser, id: "web:3"}, v) != "A" {
		t.Fatal("still there")
	}
	if s.freeWebID(v) != "web:4" {
		t.Fatal("a sleeping tab's id was given away")
	}
	woken := &browserTab{}
	s.wakeWeb("w1|web:3", woken, s.asleep["w1|web:3"])
	if woken.url != "https://a.test/x" || woken.zoom != 80 || s.asleep["w1|web:3"] != nil {
		t.Fatalf("%+v", woken)
	}
	// Closing a tab forgets the page that slept in it.
	s.sleepPage(idlePage{"w1", "web:2", seen}, nil)
	s.asleep["w1|web:9"] = &sleepingPage{}
	s.releaseUnusedWeb(v)
	if s.asleep["w1|web:9"] != nil || s.asleep["w1|web"] == nil {
		t.Fatal("wrong pages forgotten")
	}
}

func TestSettingsBrowserProfiles(t *testing.T) {
	s, tt := browserSettingsPage(t)
	var cleared []string
	fail := false
	s.clearSite = func(scope string) error {
		cleared = append(cleared, scope)
		if fail {
			return errors.New("busy")
		}
		return nil
	}
	s.mu.Lock()
	s.browserUI.profile = "设计"
	s.addWebProfile()
	s.setSearchEngine("Bing")
	lib := s.profileFor("named:设计")
	if lib.Engine != "Bing" {
		t.Error("the engine is not every profile's")
	}
	now := time.Now()
	lib.Visit("https://old.test", "", now.Add(-48*time.Hour))
	lib.Visit("https://new.test", "", now)
	lib.Grant("https://a.test", []string{"camera"})
	s.saveBrowser(lib)
	s.setBrowserOpts(func(o *app.BrowserOptions) { o.NewTabs = "named:设计" })
	if n := s.clearWebHistory(now.Add(-time.Hour)); n != 1 || len(lib.History) != 1 {
		t.Errorf("cleared %d", n)
	}
	s.mu.Unlock()
	s.saves.pending.Wait()
	root := s.App.Layout.Root
	if !browser.Saved(root, "named:设计") {
		t.Fatal("nothing saved")
	}
	idle := func() bool { return !s.browserUI.busy }
	tt.Frame()
	// Clearing asks first, and keeps the profile. 共享 stands first.
	if err := tt.Click("清除数据"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(cleared) != 0 {
		t.Fatal("cleared without asking")
	}
	if err := tt.Click("确认清除"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, idle)
	if !slices.Equal(cleared, []string{""}) {
		t.Fatalf("cleared %q", cleared)
	}
	named := webScope{scope: "named:设计", name: "设计", named: "设计"}
	s.mu.Lock()
	s.clearWebProfile(named)
	s.mu.Unlock()
	until(t, tt, s, idle)
	if len(lib.Grants) != 0 || len(lib.History) != 1 {
		t.Fatal("wrong data cleared")
	}
	// A failure keeps the profile.
	fail = true
	remove := func() {
		t.Helper()
		if err := tt.Click("删除"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click("确认删除"); err != nil {
			t.Fatal(err)
		}
		until(t, tt, s, idle)
		tt.Frame()
	}
	remove()
	if !slices.Contains(s.profileFor("").Profiles, "设计") {
		t.Fatal("gone although its data is not")
	}
	fail = false
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.page = PageSettings
	id := tabIDBrowser("profile:设计") + "|2"
	v.homeSide.tab(sideTab{kind: tabBrowser, id: id})
	s.extraWeb = map[string]*browserTab{webKey(v.ws.ID, id): {webTools: webTools{scope: named.scope, profile: lib}}}
	s.saveBrowser(lib)
	s.mu.Unlock()
	remove()
	s.saves.pending.Wait()
	if len(s.extraWeb) != 0 || v.homeSide.find(id) != nil || s.browserOpts().NewTabs != "" || browser.Saved(root, named.scope) {
		t.Fatal("something of the profile is left")
	}
	if got := New(s.App).profileFor(""); len(got.Profiles) != 0 || got.Engine != "Bing" {
		t.Fatalf("reopened with %+v", got.Library)
	}
}

func TestSettingsBrowserAgentOff(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	stopped := false
	s.mu.Lock()
	s.browserQueues = map[string]*browserQueue{"w1": {slot: make(chan struct{}, 1), stop: func() { stopped = true }}}
	s.mu.Unlock()
	if _, err := s.ControlBrowser(context.Background(), v.ws.ID, browserctl.Command{Op: "tab_list"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.browserQueues["w1"].stop = func() { stopped = true }
	s.mu.Unlock()
	setBrowser(s, func(o *app.BrowserOptions) { o.AgentOff = true })
	if !stopped {
		t.Fatal("the command at work goes on")
	}
	if _, err := s.ControlBrowser(context.Background(), v.ws.ID, browserctl.Command{Op: "tab_list"}); !errors.Is(err, errAgentOff) {
		t.Fatal(err)
	}
	if _, err := s.Browse(context.Background(), "p", v.ws.ID, sidecar.BrowserOp{Op: "navigate", URL: "https://a.test"}); !errors.Is(err, errAgentOff) {
		t.Fatal(err)
	}
}

// The page is about this computer also while the window shows another.
func TestSettingsBrowserStaysLocal(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	s.remote.local = &localSnapshot{settings: s.settings}
	s.remote.activeID = "other"
	remote := s.isRemote()
	s.setBrowserOpts(func(o *app.BrowserOptions) { o.Home = "https://a.test" })
	local := s.remote.local.settings.Browser.Home
	s.remote.activeID = ""
	s.mu.Unlock()
	s.saves.pending.Wait()
	if st, err := s.App.Settings(); err != nil || !remote || local != "https://a.test" || st.Browser.Home != local {
		t.Fatal(remote, local, err)
	}
}

func TestSettingsBrowserShot(t *testing.T) {
	s, tt := browserSettingsPage(t)
	s.mu.Lock()
	s.browserUI.profile = "设计"
	s.addWebProfile()
	s.profileFor("").Grant("https://meet.example.com", []string{"camera", "microphone"})
	s.browserUI.customAgent = true
	s.danger.press("web-delete:named:设计")
	s.mu.Unlock()
	tt.Frame()
	shot(t, tt, "settings-browser")
}

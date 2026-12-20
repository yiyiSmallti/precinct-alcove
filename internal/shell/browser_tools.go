package shell

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"
)

//go:embed browser_records.js
var browserRecords string

type browserTools struct {
	factory  func(scope string, saved *sleepingPage) (*mygo.WebView, error)
	profiles map[string]*webProfile
	temp     browserTempDir
	// askUser and touched stand in for the dialog and the page in tests.
	askUser func(mygo.MessageOptions) bool
	touched func(*browserTab) time.Time
	// readClip and writeClip are the clipboard's, nil for the system's.
	readClip  func() string
	writeClip func(string)
	cookieSeams
	browserPrefs
}

type webProfile struct {
	*browser.Library
	store     *browser.Store
	rev       uint64
	grantMu   sync.Mutex // Grants: pages ask on the UI thread, which may not wait for s.mu
	downloads []webDownload
}

type webDownload struct {
	path, name, status string
	done               bool
	// transfer is how to pause it, nil when it cannot be or is over.
	transfer webnative.Transfer
	paused   bool
	busy     bool  // it is being paused, resumed or canceled
	got, all int64 // bytes, all is 0 when it is not known
}

type webTools struct {
	profile          *webProfile
	scope            string
	panel            string
	filter, query    string
	profileLabel     string
	noteVersion      int
	matches          mygo.FindResult
	generation       uint64
	findSeq          uint64
	pendingClear     string
	removed          []browser.Entry
	designStarted    bool
	zoom             int
	width, height    int
	customW, customH string
	entries          []string
	reading          bool
	refresh          time.Time
	note             string
	busy             bool
	drawing          bool
	preview          bool
	net              networkPanel
}

// EnableBrowser keeps the browser's inspector and page instrumentation out
// of file previews, which use Shell.NewWebView directly.
func (s *Shell) EnableBrowser(win *mygo.Window) {
	go sweepBrowserTemp(os.TempDir())
	s.factory = func(scope string, saved *sleepingPage) (*mygo.WebView, error) {
		opts := browserPageOptions(scope, s.browserOpts())
		if saved != nil {
			opts.URL, opts.Page.SessionState, opts.Page.ZoomFactor = saved.url, saved.state, float64(saved.zoom)/100
		}
		return win.NewWebView(opts)
	}
	go s.watchSleep()
}

// browserPageOptions are a browser page's, in whichever window it stands.
func browserPageOptions(scope string, o app.BrowserOptions) mygo.WebViewOptions {
	opts := mygo.WebViewOptions{URL: "about:blank", BackgroundColor: "#ffffff",
		Page: mygo.PageOptions{Session: mygo.NewSession(browser.ProfileID(scope)), SwipeNavigation: true,
			PinchZoom: true, DevTools: mygo.DevToolsEnabled, PreloadScript: browserRecords, Untrusted: true,
			ZoomFactor: float64(o.PageZoom()) / 100}}
	opts.Page.UserAgent, opts.Page.UserAgentSuffix = browserIdentity(o, runtime.GOOS)
	return opts
}

func (s *Shell) newBrowserPage(scope string, saved *sleepingPage) (*mygo.WebView, error) {
	if s.factory != nil {
		return s.factory(scope, saved)
	}
	if scope == "" && s.NewWebView != nil {
		return s.NewWebView()
	}
	return nil, errNoBrowser
}

func (s *Shell) profileFor(scope string) *webProfile {
	if p := s.profiles[scope]; p != nil {
		return p
	}
	root := ""
	if s.App != nil {
		root = s.App.Layout.Root
	}
	store, l, err := browser.Open(root, scope)
	if err != nil {
		s.notice = tx("无法加载浏览器数据，已暂停保存：") + describe(err)
	}
	if scope != "" && !browser.Saved(root, scope) {
		l.Engine = s.profileFor("").Engine
	}
	p := &webProfile{Library: l, store: store}
	if s.profiles == nil {
		s.profiles = map[string]*webProfile{}
	}
	s.profiles[scope] = p
	return p
}

func (s *Shell) saveBrowser(p *webProfile) {
	p.rev++
	p.grantMu.Lock()
	rev, data := p.rev, p.Snapshot()
	p.grantMu.Unlock()
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		if err := p.store.Save(data, rev); err != nil {
			s.post(func() { s.notice = tx("保存浏览器数据失败：") + describe(err) })
		}
	}()
}

func (s *Shell) browserLoaded(tab *browserTab) {
	if !tab.preview && browser.SafeURL(tab.url, true) != "" {
		tab.profile.Visit(tab.url, tab.title, time.Now())
		s.saveBrowser(tab.profile)
	}
}

// MyGo reports document commits, but pushState and hash changes may
// only update Page.URL. Do not reset the document's tools on those changes.
// A preview's address is set before its load starts and must not go back.
func (s *Shell) syncBrowserRoute(t *browserTab, current string) {
	if t.preview || current == t.url || browser.SafeURL(current, false) == "" {
		return
	}
	if t.address == shownURL(t.url) {
		t.address = shownURL(current)
	}
	t.url = current
	s.browserLoaded(t)
}

func (t *browserTab) resetTools() {
	panel, net := t.panel, t.net
	t.resetPanel()
	if panel == "network" {
		// Reloading is how to see a page's requests from its first on.
		t.panel, t.net = panel, networkPanel{on: net.on, plain: net.plain, fresh: net.on}
	}
	t.noteVersion++
	t.note = ""
	t.drawing, t.designStarted = false, false
}

func (t *browserTab) resetPanel() {
	t.generation++
	t.findSeq++
	t.pendingClear, t.removed = "", nil
	t.panel, t.query, t.filter = "", "", ""
	t.entries = nil
	t.matches = mygo.FindResult{}
	t.busy = false
	t.refresh = time.Time{}
	t.net = networkPanel{}
}

func (t *browserTab) navigate(v *wsView, raw string) {
	if !web(raw) {
		return
	}
	v.cancelPendingPreview()
	t.downloads.release()
	t.preview = false
	t.address, t.failed = shownURL(raw), ""
	go t.view.Page().LoadURL(raw)
}

func (s *Shell) wireBrowserTools(tab *browserTab) {
	page := tab.view.Page()
	page.OnWillDownload(func(e *mygo.DownloadEvent) { s.startDownload(tab, e) })
	page.OnDownloadDone(func(d *mygo.Download) {
		if !webnative.OnlyPaused(tab.view, d.Path, d.Err) {
			s.downloadEnded(tab, d.Path, d.Err)
		}
	})
	_ = webnative.WatchDownloads(tab.view, func(path string, err error) { s.downloadEnded(tab, path, err) })
	page.SetPermissionHandler(func(req mygo.PermissionRequest) bool {
		return s.permitSite(tab, req)
	})
}

// settleDownload gives the Agent's download in the list the place it was
// kept at, or says that it was not: part is a temporary file, gone by now.
func (t *browserTab) settleDownload(part, path string, err error) {
	item := t.listed(part)
	if item == nil {
		return
	}
	item.path, item.done, item.status = path, err == nil, "已完成"
	item.over()
	if err != nil {
		item.status = downloadFailed(err)
	}
}

var permissionNames = map[mygo.Permission]string{mygo.PermissionCamera: "相机", mygo.PermissionMicrophone: "麦克风", mygo.PermissionGeolocation: "位置", mygo.PermissionNotifications: "通知"}

func browserPermission(req mygo.PermissionRequest) string {
	u, err := url.Parse(req.Origin)
	if err != nil || !web(req.Origin) || u.Hostname() == "" || u.User != nil || len(req.Permissions) == 0 {
		return ""
	}
	var labels []string
	for _, k := range req.Permissions {
		label := permissionNames[k]
		if label == "" {
			return ""
		}
		labels = append(labels, tx(label))
	}
	return fmt.Sprintf(tx("允许 %s://%s 使用%s吗？"), u.Scheme, u.Host, strings.Join(labels, tx("、")))
}

// Find can start before the asynchronous design pause completes. Its
// latest-result check must not invalidate the design completion callback.
func (t *browserTab) beginFind() uint64 {
	t.findSeq++
	t.matches = mygo.FindResult{}
	return t.findSeq
}

func (s *Shell) findPage(t *browserTab, next, back bool) {
	gen, q := t.beginFind(), t.query
	page := t.view.Page()
	if q == "" {
		page.StopFindInPage()
		return
	}
	go func() {
		res, err := page.FindInPage(q, mygo.FindOptions{FindNext: next, Backward: back})
		s.post(func() {
			if t.findSeq != gen {
				return
			}
			if err != nil {
				s.notice = tx("页内查找失败：") + describe(err)
				return
			}
			t.matches = res
		})
	}()
}

func pageJSON(page *mygo.Page, code string, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	x, err := page.EvalContext(ctx, code)
	if err != nil {
		return err
	}
	raw, ok := x.(string)
	if !ok || len(raw) > 1024*1024 {
		return fmt.Errorf("网页返回的数据无效或过大")
	}
	return json.Unmarshal([]byte(raw), out)
}

func (s *Shell) readRecords(t *browserTab, clear bool) {
	if t.reading || !slices.Contains([]string{"console", "network"}, t.panel) {
		return
	}
	t.reading = true
	gen := t.generation
	code := fmt.Sprintf("window.__alcoveRecords(%q,%t)", t.panel, clear)
	go func() {
		var entries []string
		err := pageJSON(t.view.Page(), code, &entries)
		if err != nil {
			entries = []string{tx("无法读取记录，请刷新网页重试")}
		}
		entries = entries[:min(200, len(entries))]
		for i, line := range entries {
			entries[i] = browser.Public(line, 1000)
		}
		s.post(func() {
			t.reading = false
			if gen == t.generation {
				t.entries = entries
				t.refresh = time.Now().Add(time.Second)
			}
		})
	}()
}

// browserScope is the profile a tab belongs to, which its id says: one that
// is not the profile's first ends in "|" and a number.
func browserScope(ws, id string) string {
	id, _, _ = strings.Cut(id, "|")
	if id == tabIDBrowser("workspace") {
		return "workspace:" + ws
	}
	if label, ok := strings.CutPrefix(id, tabIDBrowser("profile:")); ok && label != "" {
		return "named:" + label
	}
	return ""
}

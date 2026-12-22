package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Alcove's browser: each workspace has one page, shown in a pane beside its
// tasks. The user browses in it, and a plugin with the browser capability
// drives it for the workspace's Agent (sidecar.Browser), which the user
// watches and can take over at any time: the page is a real one, the same
// for both. Pages keep their sign-ins in a data store of their own, apart
// from the user's browsers.
//
// The pane also shows pages that plugins of the workspace's runtime serve
// from the dsh process (app.Pane, app.OpenPreview): Quire's preview of a
// Word file. That is not the Agent browsing, so such a page opens without
// the Agent's mark; and the app is told what each pane shows (paneChanged),
// because the runtime must stay up while its page is on screen.

// browserTab is a workspace's page.
type browserTab struct {
	webTools
	view    *mygo.WebView
	window  *mygo.Window // the window of its own the page was moved to, nil in the main one
	address string       // the address field
	url     string       // the page shown, as last loaded or navigated to
	title   string       // the page's title
	failed  string       // why the last load failed
	agentAt time.Time    // when a plugin last acted on the page
	shown   time.Time    // when the pane last drew the page
	// held: the user took the page over; plugins' calls are refused until
	// they hand it back.
	held        bool
	recording   bool     // the Agent records the page's console and network
	lastCapture [32]byte // the Agent's last screenshot, to say it is unchanged
	downloads   downloadGuard
	dialog      dialogBox // what the page waits on (browser_dialog.go)
	label       string    // the name the Agent gave the tab
	netMu       sync.Mutex
	recorded    bool      // the page's requests are being recorded
	seenAt      time.Time // when it was last on screen (browser_sleep.go)
}

// errHeld is what a plugin hears while the user holds the page. It goes
// on to the Agent, in English, as its tools' errors do.
var errHeld = errors.New("the user has taken over the browser and is using it; wait until they hand it back (ask them if needed), then continue")

// errPaneHeld is what a plugin hears when it asks to show its page while
// the user holds the pane; the page they are on stays.
var errPaneHeld = errors.New("the user has taken over the pane and is using it, so the page was not opened there")

// agentShown is how long the pane says the Agent is at work after its last
// action.
const agentShown = 4 * time.Second

// agentLately is how long after the Agent's last action the pane offers
// to take the page over from it.
const agentLately = 2 * time.Minute

// loadTimeout bounds how long an op waits for its page to load; the page
// goes on loading after.
const loadTimeout = 30 * time.Second

var errNoBrowser = errors.New("浏览器不可用")

// browserTab returns the workspace's page, making it if create is set.
// It must be called without mu: making a page waits for the UI thread,
// which takes mu to draw.
func (s *Shell) browserTab(ws string, create bool) (*browserTab, error) {
	s.mu.Lock()
	tab := s.browsers[ws]
	owner := s.views[ws]
	known := s.find(ws) != nil
	s.mu.Unlock()
	if !known {
		// A removed workspace's page is no one's to drive any more.
		if tab != nil {
			s.closeBrowser(ws)
		}
		if create {
			return nil, fmt.Errorf("no workspace %s", ws)
		}
		return nil, nil
	}
	if tab != nil || !create {
		return tab, nil
	}
	key := webKey(ws, "web")
	saved := s.sleeping(key)
	view, err := s.newBrowserPage("", saved)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errNoBrowser, err)
	}
	s.mu.Lock()
	if s.find(ws) == nil || owner != nil && s.views[ws] != owner {
		s.mu.Unlock()
		view.Destroy()
		return nil, errNoBrowser
	}
	if prev := s.browsers[ws]; prev != nil {
		s.mu.Unlock()
		view.Destroy()
		return prev, nil
	}
	tab = &browserTab{view: view, held: s.browserHeld(ws), webTools: webTools{profile: s.profileFor("")}}
	s.wakeWeb(key, tab, saved)
	s.browsers[ws] = tab
	s.mu.Unlock()
	s.wireBrowser(ws, tab)
	return tab, nil
}

// wireBrowser gives a page the callbacks the pane and the Agent's tools read.
func (s *Shell) wireBrowser(ws string, tab *browserTab) {
	page := tab.view.Page()
	page.OnDOMReady(func() {
		go s.resumeBrowserLog(ws, tab)
		go s.followNetwork(tab)
	})
	page.OnDidNavigate(func(u string) {
		tab.dialog.drop()
		s.post(func() {
			tab.resetTools()
			tab.address, tab.failed, tab.url = shownURL(u), "", u
			s.paneChanged(ws)
		})
	})
	page.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		s.post(func() { tab.title = e.Title })
	})
	page.OnDidFailLoad(func(e *mygo.LoadError) {
		s.post(func() { tab.failed = e.Description })
	})
	// The toolbar shows loading: redraw as it starts and stops.
	page.OnWillNavigate(func(*mygo.NavigateEvent) { s.post(func() {}) })
	page.OnDidFinishLoad(func() { s.post(func() { s.browserLoaded(tab) }) })
	// Links that open a new window open in the page instead.
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if web(req.URL) {
			go page.LoadURL(req.URL)
		}
		return nil
	})
	s.wireBrowserTools(tab)
	s.wireDialogs(tab)
}

// webTab is a browser tab's page: the workspace's own for id "web", or a tab
// of its own that a newer click made.
func (s *Shell) webTab(ws, id string, create bool) (*browserTab, error) {
	if id == "" || id == "web" {
		return s.browserTab(ws, create)
	}
	key := ws + "|" + id
	s.mu.Lock()
	tab := s.extraWeb[key]
	owner := s.views[ws]
	known := s.find(ws) != nil && owner.usesWebTab(id)
	s.mu.Unlock()
	if !known || tab != nil || !create {
		return tab, nil
	}
	scope := browserScope(ws, id)
	saved := s.sleeping(key)
	view, err := s.newBrowserPage(scope, saved)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errNoBrowser, err)
	}
	s.mu.Lock()
	if s.find(ws) == nil || s.views[ws] != owner {
		s.mu.Unlock()
		view.Destroy()
		return nil, errNoBrowser
	}
	// Native creation waits for the UI thread. The last column or main tab
	// showing this page may already have closed while we were waiting.
	if !owner.usesWebTab(id) {
		s.mu.Unlock()
		view.Destroy()
		return nil, nil
	}
	if prev := s.extraWeb[key]; prev != nil {
		s.mu.Unlock()
		view.Destroy()
		return prev, nil
	}
	if s.extraWeb == nil {
		s.extraWeb = map[string]*browserTab{}
	}
	tab = &browserTab{view: view, held: s.browserHeld(ws), webTools: webTools{profile: s.profileFor(scope), scope: scope}}
	s.wakeWeb(key, tab, saved)
	s.extraWeb[key] = tab
	s.mu.Unlock()
	s.wireBrowser(ws, tab)
	return tab, nil
}

// webTabOf is a browser tab's page, nil when it has none yet. The caller
// holds s.mu: it is read while the window is drawn, which holds it already.
func (s *Shell) webTabOf(ws, id string) *browserTab {
	if id == "" || id == "web" {
		return s.browsers[ws]
	}
	return s.extraWeb[ws+"|"+id]
}

// web reports whether u is a page the browser opens: http(s) and about:blank.
func web(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "https" || p.Scheme == "http") && p.Host != "" || u == "about:blank"
}

// shownURL is what the address field shows for u.
func shownURL(u string) string {
	if u == "about:blank" {
		return ""
	}
	return u
}

// Browse is the sidecars' browser (sidecar.Browser).
func (s *Shell) Browse(ctx context.Context, plugin, ws string, op sidecar.BrowserOp) (any, error) {
	if op.Op != "state" {
		if s.browserOpts().AgentOff {
			return nil, errAgentOff
		}
		s.mu.Lock()
		held := s.browserHeld(ws)
		s.mu.Unlock()
		if held {
			return nil, errHeld
		}
	}
	switch op.Op {
	case "state":
		tab, err := s.browserTab(ws, false)
		if err != nil || tab == nil {
			return sidecar.BrowserState{}, err
		}
		return s.browserState(tab), nil
	case "close":
		tab, err := s.browserTab(ws, false)
		if err != nil {
			return nil, err
		}
		if tab != nil {
			s.mu.Lock()
			held := s.browserHeld(ws)
			s.mu.Unlock()
			if held {
				return nil, errHeld // the user's page until they hand it back
			}
		}
		s.closeBrowser(ws)
		return sidecar.BrowserState{}, nil
	}
	if op.Op == "navigate" && !web(op.URL) {
		return nil, fmt.Errorf("browser.navigate: only http and https pages open, not %q", op.URL)
	}
	tab, err := s.browserTab(ws, true)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	held := s.browserHeld(ws)
	s.mu.Unlock()
	if held {
		return nil, errHeld
	}
	s.agentActed(ws, tab)
	if op.Op != "capture" {
		defer tab.downloads.acts()()
	}
	page := tab.view.Page()
	switch op.Op {
	case "eval":
		v, err := page.EvalContext(ctx, op.Code)
		if err != nil {
			return nil, err
		}
		return map[string]any{"value": v}, nil
	case "capture":
		png, err := tab.view.CapturePage()
		if err != nil {
			return nil, err
		}
		return map[string]any{"png": base64.StdEncoding.EncodeToString(png)}, nil
	case "navigate":
		s.post(func() { tab.preview = false; tab.address, tab.failed = shownURL(op.URL), "" })
		if err := page.LoadURL(op.URL); err != nil {
			return nil, err
		}
	case "back":
		page.GoBack()
	case "forward":
		page.GoForward()
	case "reload":
		page.Reload()
	default:
		return nil, fmt.Errorf("unknown browser op %q", op.Op)
	}
	waitLoaded(ctx, page)
	return s.browserState(tab), nil
}

// waitLoaded waits for the page to start loading, briefly, and then to
// finish, at most loadTimeout.
func waitLoaded(ctx context.Context, page *mygo.Page) {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	started := false
	for i := 0; ; i++ {
		loading := page.IsLoading()
		started = started || loading
		if !loading && (started || i >= 5) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Shell) browserState(tab *browserTab) sidecar.BrowserState {
	page := tab.view.Page()
	st := sidecar.BrowserState{Open: true, URL: page.URL(), Loading: page.IsLoading(),
		CanGoBack: page.CanGoBack(), CanGoForward: page.CanGoForward()}
	s.mu.Lock()
	st.Title, st.Error = tab.title, tab.failed
	s.mu.Unlock()
	return st
}

func (v *wsView) cancelPendingPreview() {
	if v == nil {
		return
	}
	v.previewSeq++
	v.previewing = ""
	if v.previewCancel != nil {
		v.previewCancel()
		v.previewCancel = nil
	}
}

// agentActed says the Agent is at work in the workspace's page, for
// agentShown, and shows the page in the column of the task whose agent it
// is: only while that task is the one on screen, so a background agent does
// not pop the column of the task the user reads.
func (s *Shell) agentActed(ws string, tab *browserTab) {
	s.post(func() {
		tab.agentAt = time.Now()
		if v := s.views[ws]; v != nil {
			v.cancelPendingPreview()
			if tk := runningTask(v); tk != nil && tk.meta.ID == v.current {
				s.sideShowTask(v, tk, sideTab{kind: tabBrowser, id: tabIDBrowser("")})
			}
		}
		s.paneChanged(ws)
	})
	time.AfterFunc(agentShown+50*time.Millisecond, func() { s.post(func() {}) })
	time.AfterFunc(agentLately+50*time.Millisecond, func() { s.post(func() {}) })
}

// runningTask is the task of the workspace at work now, nil when none is.
func runningTask(v *wsView) *taskView {
	for _, tk := range v.tasks {
		if tk.session.Running() || tk.starting {
			return tk
		}
	}
	return nil
}

// closeBrowser drops the workspace's page and those of its columns, and
// hides the pane. An agent can ask for it, so the pages the user keeps in
// main tabs and windows of their own stay; disposeDesk retires those.
func (s *Shell) closeBrowser(ws string) {
	s.mu.Lock()
	if s.find(ws) == nil && !s.isRemote() {
		s.dropBrowserQueue(ws)
	}
	if v := s.views[ws]; v != nil {
		v.cancelPendingPreview()
		// No task of the workspace shows a browser once its pages are gone.
		for _, tk := range v.tasks {
			dropBrowserTabs(&tk.side)
		}
		dropBrowserTabs(&v.homeSide)
	}
	owner, _ := s.webOwner(ws)
	retired := s.detachExtraWeb(ws, owner)
	if tab := s.detachMainWeb(ws); tab != nil {
		retired = append(retired, tab)
	}
	s.mu.Unlock()
	for _, tab := range retired {
		tab.destroy()
	}
	s.paneChanged(ws)
}

// paneChanged tells the app what the workspace's pane shows now: the page,
// or nothing when the pane is hidden or closed. The app holds the
// workspace's runtime while that is a page the runtime serves
// (app.PaneShows). Every place the pane shows, hides or goes to another
// page calls it; it reads the state when it runs, one call at a time, so
// the last call always reports what is true.
func (s *Shell) paneChanged(ws string) {
	if s.App == nil {
		return
	}
	go func() {
		s.paneMu.Lock()
		defer s.paneMu.Unlock()
		s.mu.Lock()
		shown := ""
		if tab, v := s.browsers[ws], s.views[ws]; tab != nil && v != nil && s.browsing(v) {
			shown = tab.url
		}
		s.mu.Unlock()
		s.App.PaneShows(ws, shown)
	}()
}

// OpenPane is app.Pane: a plugin of the workspace's runtime asks to show a
// page it serves. While the user holds the pane it stays theirs.
func (s *Shell) OpenPane(ctx context.Context, ws, addr string) error {
	return s.showPage(ws, addr, false)
}

// OpenFile is app.Pane: a plugin asks to open a workspace file with its
// default application (the preview's "用 Word 打开").
func (s *Shell) OpenFile(ctx context.Context, path string) error {
	if s.OpenPath == nil {
		return errors.New("this Alcove cannot open files")
	}
	return s.OpenPath(path)
}

// showPage shows a plugin's page in the workspace's pane, bringing the pane
// up. It is not the Agent at work: what the Agent did on the page before is
// forgotten, so the pane says nothing of an Agent and offers no takeover.
// user says the person asked for the page themselves (a click on a file):
// then it opens even while they hold the pane.
func (s *Shell) showPage(ws, addr string, user bool) error {
	return s.showPageForPreview(ws, addr, user, 0)
}

func (s *Shell) showPageForPreview(ws, addr string, user bool, reqSeq uint64) error {
	tab, err := s.browserTab(ws, true)
	if err != nil {
		return err
	}
	refused := false
	superseded := false
	s.now(func() {
		v := s.view(ws)
		if reqSeq != 0 {
			if v == nil || v.previewSeq != reqSeq {
				superseded = true
				return
			}
		}
		if refused = s.browserHeld(ws) && !user; refused {
			return
		}
		if reqSeq == 0 && v != nil {
			v.cancelPendingPreview()
		}
		tab.preview = true
		tab.downloads.release()
		tab.address, tab.failed, tab.url, tab.agentAt = shownURL(addr), "", addr, time.Time{}
		if v != nil {
			s.sideOpen(v, sideTab{kind: tabBrowser, id: tabIDBrowser("")})
		}
	})
	if superseded {
		return nil
	}
	if refused {
		return errPaneHeld
	}
	s.paneChanged(ws)
	return tab.view.Page().LoadURL(addr)
}

// describePreview says why a preview did not start.
func describePreview(err error) string {
	switch {
	case errors.Is(err, app.ErrPreviewNotReady):
		return tx("预览插件在运行时就绪后迟迟没有准备好页面")
	case errors.Is(err, app.ErrPreviewStopped):
		return tx("运行时在预览准备好之前退出了")
	}
	return describe(err)
}

// browserPanel is the workspace's page in the right column's 浏览器 panel,
// under its toolbar: back, forward, reload, the address, and while a plugin
// acts on the page, a note that the Agent is at work, which the page's
// accent ring repeats.
func (s *Shell) browserPanelFor(c *ui.Context, pal *palette, v *wsView, id, wanted string) {
	t := c.Theme()
	tab := s.webTabOf(v.ws.ID, id)
	if p := s.asleep[webKey(v.ws.ID, id)]; tab == nil && p != nil && !p.waking {
		p.waking = true
		s.startWeb(v.ws.ID, sideTab{kind: tabBrowser, id: id})
	}
	held := s.browserHeld(v.ws.ID)
	agent := !held && tab != nil && time.Since(tab.agentAt) < agentShown
	lately := tab != nil && s.browserActiveRecently(v.ws.ID)
	// The agent's hand on the page is the accent, or the blue of work in
	// progress when the accent is the ink: a black ring would read as a
	// frame, not as someone at work.
	hand := t.Accent
	if pal.inkAccent {
		hand = pal.running
	}
	ui.Column(c).Key("browser-panel:" + v.ws.ID + "|" + id).Grow(1).MinHeight(0).Background(pal.content).Children(func() {
		// One compact bar, as the other panels' toolbars: the three ways
		// through history close together, the address taking the rest, and
		// the way out to the system's browser at the end.
		r := ui.Row(c).Height(paneHeadH).Shrink(0).Padding(0, 8).Gap(2).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		if c.TitleBar().Height > 0 {
			r.DragWindow()
		}
		r.Children(func() {
			var page *mygo.Page
			if tab != nil {
				page = tab.view.Page()
				if !page.IsLoading() {
					s.syncBrowserRoute(tab, page.URL())
					c.After(500 * time.Millisecond)
				}
			}
			nav := func(ic *ui.SVG, label string, ok bool, fn func(*mygo.Page)) {
				b := iconButton(c, pal, ic, label, false).Size(28, 28)
				if !ok {
					b.Opacity(0.4)
				}
				if b.Clicked() && ok {
					go fn(page)
				}
			}
			nav(icBack, tx("后退"), page != nil && page.CanGoBack(), (*mygo.Page).GoBack)
			nav(icForward, tx("前进"), page != nil && page.CanGoForward(), (*mygo.Page).GoForward)
			loading := page != nil && page.IsLoading()
			if loading {
				nav(icClose, tx("停止加载"), true, (*mygo.Page).Stop)
			} else {
				nav(icReload, tx("重新加载"), page != nil, (*mygo.Page).Reload)
			}
			if tab == nil {
				// The page is being made: the bar stands as it will be, and
				// shows the address it is going to — never a status word in
				// the place a URL belongs.
				address := wanted
				if address == "" {
					address = v.previewing
				}
				ui.Row(c).Key("browser-opening").Height(btnM.h).Grow(1).MinWidth(0).Margin(0, 4, 0, 4).Padding(0, 8).
					AlignItems(ui.Center).Radius(radM).Border(1, pal.hairline).Background(pal.code).Children(func() {
					if address == "" {
						ui.Text(c, tx("输入网址或搜索")).FontSize(12.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).Label(tx("网址"))
						return
					}
					ui.Text(c, address).FontSize(12.5).TextColor(t.Text).SingleLine().Ellipsis("…").Grow(1).Label(tx("网址"))
				})
			} else {
				in := textField(c, pal, &tab.address, btnM, true).Placeholder(tx("输入网址或搜索")).Grow(1).MinWidth(0).Margin(0, 4, 0, 4).Label(tx("网址"))
				if in.Submitted() && strings.TrimSpace(tab.address) != "" {
					if addr := browser.Address(tab.address, tab.profile.Engine); addr != "" {
						tab.navigate(v, addr)
					} else {
						s.notice = tx("网址格式有误，未发送搜索请求")
					}
				}
			}
			external := ""
			if page != nil {
				external = page.URL()
			}
			nav(icOpen, tx("在系统浏览器中打开"), strings.HasPrefix(external, "http"), func(*mygo.Page) { openURL(external) })
			if tab != nil {
				s.webMenu(c, pal, v, tab)
			}
			switch {
			case tab != nil && held:
				if smallButton(c, btnSecondary, tx("交还给 Agent")).Tooltip(tx("让 Agent 继续使用浏览器")).Clicked() {
					s.holdBrowser(v.ws.ID, tab, false)
				}
			case lately:
				if agent {
					ui.Row(c).Height(btnS.h).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).Background(hand.Alpha(0.14)).Shrink(0).Children(func() {
						ui.Row(c).Size(7, 7).Radius(4).Background(hand)
						ui.Text(c, tx("Agent 正在操作")).FontSize(12).FontWeight(600).TextColor(tagInk(t, pal, hand))
					})
				}
				if smallButton(c, btnPrimary, tx("接手")).Tooltip(tx("暂停 Agent 使用浏览器，由你来操作")).Clicked() {
					s.holdBrowser(v.ws.ID, tab, true)
				}
			}
		})
		if tab != nil && held {
			ui.Row(c).Padding(4, 12).Gap(8).AlignItems(ui.Center).Background(pal.hover).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Text(c, tx("你在操作浏览器，Agent 暂时不能用它；需要它继续时点“交还给 Agent”。")).FontSize(12).TextColor(t.TextMuted).Grow(1)
			})
		}
		if tab != nil && tab.failed != "" {
			ui.Row(c).Padding(4, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Icon(c, icAlert).Size(14, 14).TextColor(t.Danger)
				ui.Text(c, tx("打不开这个页面：")+tab.failed).FontSize(12).TextColor(t.Danger).Grow(1).Selectable()
			})
		}
		if tab != nil {
			s.dialogBar(c, pal, tab)
		}
		if tab != nil && v.previewing == "" {
			s.webPanel(c, pal, v, tab)
		}
		// A thin bar under the toolbar while a page loads. A page still being
		// made has its spinner in the body instead: one sign per state.
		bar := ui.Row(c).Height(2).Shrink(0)
		if tab != nil && tab.view.Page().IsLoading() {
			bar.Background(hand.Alpha(0.8))
		}
		// The Agent's hand on the page is a ring around it.
		body := ui.Column(c).Grow(1).MinHeight(0)
		if agent {
			body.Border(2, hand.Alpha(0.7))
		}
		body.Children(func() {
			switch {
			case v.previewing != "":
				// The runtime may have to start, and its plugin to bring
				// its page up, before there is anything to show.
				ui.Column(c).Grow(1).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Spinner(c).Size(18, 18)
					ui.Text(c, tx("正在启动预览")).FontSize(13).TextColor(t.TextMuted)
					ui.Text(c, v.previewing).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MaxWidthPercent(80)
				})
			case tab != nil:
				s.webBody(c, pal, v, tab)
			default:
				// Nothing to show yet: one sign that the page is on its way,
				// not three; the site it is going to under it, and the way
				// to see it now in the system's browser.
				host := ""
				if u, err := url.Parse(wanted); err == nil && strings.HasPrefix(u.Scheme, "http") {
					host = u.Host
				}
				ui.Column(c).Grow(1).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Padding(0, 16).Children(func() {
					ui.Spinner(c).Size(18, 18)
					ui.Text(c, tx("正在打开页面")).FontSize(13).TextColor(t.TextMuted)
					if host != "" {
						ui.Text(c, host).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MaxWidthPercent(90).Tooltip(wanted)
						if smallButton(c, btnSecondary, tx("在系统浏览器中打开")).Margin(4, 0, 0).Clicked() {
							openURL(wanted)
						}
					}
				})
			}
		})
	})
}

// browserTabsState is the browser pane's state kept on Shell.
type browserTabsState struct {
	browserTools
	browserQueues map[string]*browserQueue // by workspace id: the Agent's commands, one at a time

	browsers map[string]*browserTab // by workspace id: the workspace's own page
	extraWeb map[string]*browserTab // by workspace id + "|" + tab id: the browser's other tabs
	heldWeb  map[*taskView]string   // removed tasks that can still be undone, with their workspace: their pages stay
	paneMu   sync.Mutex             // one paneChanged report at a time
}

// dropBrowserTabs takes every browser tab out of a column.
func dropBrowserTabs(st *sideState) {
	kept := st.tabs[:0]
	for _, t := range st.tabs {
		if t.kind != tabBrowser {
			kept = append(kept, t)
		}
	}
	st.tabs = kept
	if t := st.front(); t == nil || t.kind == tabBrowser {
		st.cur = ""
		if len(st.tabs) > 0 {
			st.cur = st.tabs[len(st.tabs)-1].id
		}
	}
}

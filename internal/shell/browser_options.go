package shell

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
)

// What the 浏览器 settings do: the pages are made, the downloads placed and
// the links followed by the rules here. They are always this computer's,
// where the pages run, also while the window shows another device.

// errAgentOff is what an Agent hears with the browser switched off for it.
var errAgentOff = errors.New("the user has turned off browser use for agents in Alcove's settings; do the task without the browser")

// browserPrefs is the options' state on Shell.
type browserPrefs struct {
	// options is read without s.mu: pages ask on the UI thread.
	options  atomic.Pointer[app.BrowserOptions]
	linkMods atomic.Uint32 // the keys held, as last drawn
	routedMD map[*markdown.Options]*markdown.Options
	// sizedMD are the plain options with code at sizedCode (chatTheme).
	sizedMD   map[*markdown.Options]*markdown.Options
	sizedCode float32
	saving    sync.Map // the paths downloads are being written to
	asleep    map[string]*sleepingPage
	browserUI browserSettingsState
	// clearSite and askPermission stand in for the web engine and the dialog
	// in tests.
	clearSite     func(scope string) error
	askPermission func(mygo.MessageOptions) int
}

// browserOpts are the options in force. It takes no lock of s.
func (s *Shell) browserOpts() app.BrowserOptions {
	if o := s.options.Load(); o != nil {
		return *o
	}
	if s.App == nil {
		return app.BrowserOptions{}
	}
	st, err := s.App.Settings()
	if err != nil {
		return app.BrowserOptions{} // asked again: the file may come right
	}
	s.options.CompareAndSwap(nil, &st.Browser)
	return *s.options.Load()
}

// setBrowserOpts changes and saves the options. Called under s.mu.
func (s *Shell) setBrowserOpts(change func(*app.BrowserOptions)) {
	o := s.browserOpts()
	change(&o)
	s.options.Store(&o)
	s.settings.Browser = o
	if s.isRemote() && s.remote.local != nil {
		s.remote.local.settings.Browser = o
	}
	if o.AgentOff {
		for _, q := range s.browserQueues {
			q.generation++
			if q.stop != nil {
				q.stop()
			}
		}
	}
	if s.App == nil {
		return
	}
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		s.settingsSave.Lock()
		defer s.settingsSave.Unlock()
		// The newest, whichever of two quick changes gets here first.
		if err := s.App.SaveBrowserOptions(s.browserOpts()); err != nil {
			s.post(func() { s.notice = tx("无法保存设置：") + describe(err) })
		}
	}()
}

// safariSuffix completes the Mac web view's identity to Safari's.
const safariSuffix = "Version/26.0 Safari/605.1.15"

// browserIdentity is the user agent of new pages, or what goes after the web
// view's own.
func browserIdentity(o app.BrowserOptions, goos string) (agent, suffix string) {
	switch o.Identity {
	case app.BrowserAsCustom:
		return o.UserAgent, ""
	case app.BrowserAsSafari:
		if goos == "darwin" {
			return "", safariSuffix
		}
	}
	return "", ""
}

// userAgentText is text as a user agent, "" when it cannot be one.
func userAgentText(text string) string {
	text = strings.TrimSpace(text)
	if len(text) > 512 || strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' }) {
		return ""
	}
	return text
}

// homeAddress is the home page text names, without a login that would lie in
// the settings file.
func homeAddress(text string) string {
	u, err := url.Parse(browser.Site(text))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	u.User = nil
	return u.String()
}

func webKey(ws, id string) string { return ws + "|" + id }

// newWebScope is the id a new tab of workspace ws starts from: that of its
// profile, which the project's settings choose before the browser's.
func (s *Shell) newWebScope(ws string) string {
	if s.factory == nil {
		return ""
	}
	if !s.isRemote() {
		switch page := s.settings.Project(ws).BrowserPage; {
		case page == projectSharedPage:
			return ""
		case page == "workspace":
			return tabIDBrowser(page)
		case strings.HasPrefix(page, "profile:") && slices.Contains(s.profileFor("").Profiles, strings.TrimPrefix(page, "profile:")):
			return tabIDBrowser(page)
		}
	}
	o := s.browserOpts()
	if name, ok := strings.CutPrefix(o.NewTabs, app.BrowserTabsNamed); ok && name != "" {
		return tabIDBrowser("profile:" + name)
	}
	if o.NewTabs == app.BrowserTabsIsolated {
		return tabIDBrowser("workspace")
	}
	return ""
}

// firstWebID is the tab 浏览器 opens where none is open: the workspace's own,
// or the first of the profile new tabs use.
func (s *Shell) firstWebID(v *wsView) string {
	if id := s.newWebScope(v.ws.ID); id != "" {
		return id
	}
	return tabIDBrowser("")
}

// freeWebID is the id of one more tab, in the profile new tabs use.
func (s *Shell) freeWebID(v *wsView) string {
	scope := s.newWebScope(v.ws.ID)
	if scope != "" && s.webIDFree(v, v.ws.ID, scope) {
		return scope
	}
	for n := 2; ; n++ {
		id := tabIDBrowser(strconv.Itoa(n))
		if scope != "" {
			id = scope + "|" + strconv.Itoa(n)
		}
		if s.webIDFree(v, v.ws.ID, id) {
			return id
		}
	}
}

// webIDFree reports whether no tab and no page has id.
func (s *Shell) webIDFree(v *wsView, ws, id string) bool {
	return s.webUnmade(ws, id) && !v.usesWebTab(id) && !s.holdsWebTab(ws, id)
}

// webUnmade reports whether a tab never had a page, or has none any more.
func (s *Shell) webUnmade(ws, id string) bool {
	return s.webTabOf(ws, id) == nil && s.asleep[webKey(ws, id)] == nil
}

// startWeb makes the page of a tab the user opens. Called under s.mu.
func (s *Shell) startWeb(ws string, t sideTab) {
	fresh := s.webUnmade(ws, t.id)
	go func() {
		tab, err := s.webTab(ws, t.id, true)
		if err == nil && tab != nil && fresh {
			s.firstPage(tab, t.url)
		}
	}()
}

// firstPage loads a new tab's page: the one it was opened for, or the home
// page. A page someone went on with meanwhile stays.
func (s *Shell) firstPage(tab *browserTab, addr string) {
	if addr == "" {
		addr = s.browserOpts().Home
	}
	if !isWebPage(addr) {
		return
	}
	s.mu.Lock()
	taken := tab.preview || !tab.agentAt.IsZero() || shownURL(tab.url) != ""
	if !taken {
		tab.address = addr
	}
	s.mu.Unlock()
	if !taken && tab.view != nil {
		_ = tab.view.Page().LoadURL(addr)
	}
}

// placeDownload has a download go to the folder chosen. It runs on the UI
// thread, without s.mu.
func (s *Shell) placeDownload(e *mygo.DownloadEvent) {
	dir := s.browserOpts().Downloads
	if dir == "" || e.Path == "" {
		return
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		s.post(func() {
			s.notice = tx("找不到设置里的下载文件夹，这次存到了系统的下载文件夹")
		})
		return
	}
	name := filepath.Base(filepath.Clean("/" + strings.ReplaceAll(e.SuggestedName, `\`, "/")))
	if name == string(filepath.Separator) || name == "." {
		name = "download"
	}
	ext := filepath.Ext(name)
	path := filepath.Join(dir, name)
	// A second file of the name may come before the first one is on disk.
	for n := 2; ; n++ {
		if _, err := os.Lstat(path); err != nil {
			if _, taken := s.saving.LoadOrStore(path, true); !taken {
				break
			}
		}
		path = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext))
	}
	e.Path = path
}

// --- links

// linkRoutes reports whether links may open anywhere but in the system's
// browser, which is what they do by themselves.
func (s *Shell) linkRoutes() bool {
	o := s.browserOpts()
	return o.OpenLinks == app.BrowserLinksInApp || o.Localhost == app.BrowserLinksInApp || o.ShiftFlips
}

// linkInApp reports whether a link opens in Alcove's browser.
func linkInApp(o app.BrowserOptions, raw string, shift bool) bool {
	u, err := url.Parse(raw)
	if err != nil || !isWebPage(raw) || signInPage(u) {
		return false
	}
	in := o.OpenLinks == app.BrowserLinksInApp
	if o.Localhost != "" && loopback(u) {
		in = o.Localhost == app.BrowserLinksInApp
	}
	return in != (shift && o.ShiftFlips)
}

func loopback(u *url.URL) bool {
	h := strings.ToLower(u.Hostname())
	ip := net.ParseIP(h)
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || ip.IsLoopback() || ip.IsUnspecified()
}

// signInPage reports whether u signs the user in to an app or a command:
// those need the browser they are signed in with, and several refuse a web
// view.
func signInPage(u *url.URL) bool {
	q := u.Query()
	if q.Has("redirect_uri") || q.Has("code_challenge") || q.Has("user_code") {
		return true
	}
	switch strings.ToLower(u.Hostname()) {
	case "accounts.google.com", "login.microsoftonline.com", "appleid.apple.com", "auth.openai.com":
		return true
	case "github.com":
		return strings.HasPrefix(u.Path, "/login")
	}
	return false
}

// followLink opens a link where the settings say. v is the workspace it
// stands in, nil for the one on screen; a link anywhere else has no place
// beside it for a page, and opens in the system's browser. Called under s.mu.
func (s *Shell) followLink(v *wsView, raw string) {
	if !isWebPage(raw) {
		return
	}
	if v == nil {
		v = s.pageView()
	}
	shown := v != nil && s.views[v.ws.ID] == v && s.page == pageWS+v.ws.ID && (s.factory != nil || s.NewWebView != nil)
	if !shown || !linkInApp(s.browserOpts(), raw, ui.Modifiers(s.linkMods.Load())&ui.Shift != 0) {
		openURL(raw)
		return
	}
	st := s.sideOf(v)
	for _, t := range st.tabs {
		if t.kind != tabBrowser {
			continue
		}
		if b := s.webTabOf(v.ws.ID, t.id); b != nil && b.url == raw {
			s.sideOpen(v, t)
			return
		}
	}
	s.sideOpen(v, sideTab{kind: tabBrowser, id: s.freeWebID(v), url: raw})
}

// routeLinks has the Markdown of the frame follow its links by the settings.
// With links left to the system it changes nothing: Markdown then follows
// them by itself, with the headings of a document too.
func (s *Shell) routeLinks(c *ui.Context, pal *palette) *palette {
	s.linkMods.Store(uint32(c.Modifiers()))
	if !s.linkRoutes() {
		return pal
	}
	md := s.routedMD[pal.md]
	if md == nil {
		if s.routedMD == nil {
			s.routedMD = map[*markdown.Options]*markdown.Options{}
		}
		// The theme is a copy so that what was made from the plain options,
		// and is kept by their theme, is made again.
		theme := *pal.md.Theme
		md = &markdown.Options{Theme: &theme, Extensions: pal.md.Extensions, LoadImage: pal.md.LoadImage,
			Code: pal.md.Code, CodeBlock: pal.md.CodeBlock, WrapCode: pal.md.WrapCode, OnLink: func(raw string) {
				if isWebPage(raw) {
					s.followLink(nil, raw)
				} else if ui.SafeToOpen(raw) {
					go func() { _ = mygo.Shell.OpenExternal(raw) }()
				}
			}}
		s.routedMD[pal.md] = md
	}
	routed := *pal
	routed.md = md
	return &routed
}

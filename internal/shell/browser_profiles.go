package shell

import (
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// webScope is a profile as the settings list it.
type webScope struct {
	scope, name string
	named       string // the label of one the user made
}

// webScopes are the profiles of this computer: the shared one, those the
// user made, and the workspaces' own that hold something.
func (s *Shell) webScopes() []webScope {
	out := []webScope{{scope: "", name: tx("共享")}}
	for _, label := range s.profileFor("").Profiles {
		out = append(out, webScope{scope: "named:" + label, name: label, named: label})
	}
	root := ""
	if s.App != nil {
		root = s.App.Layout.Root
	}
	for _, w := range s.ownWorkspaces() {
		scope := "workspace:" + w.ID
		if s.profiles[scope] != nil || browser.Saved(root, scope) {
			out = append(out, webScope{scope: scope, name: tx("工作区 · ") + w.Name})
		}
	}
	return out
}

// ownWorkspaces are this computer's, whichever device the window shows.
func (s *Shell) ownWorkspaces() []workspace.Workspace {
	if s.isRemote() && s.remote.local != nil {
		return s.remote.local.workspaces
	}
	return s.workspaces
}

// webViews are the views with browser tabs: those on screen, and this
// computer's put aside while the window shows another device.
func (s *Shell) webViews() map[string]*wsView {
	all := map[string]*wsView{}
	if loc := s.remote.local; loc != nil {
		for ws, v := range loc.views {
			all[ws] = v
		}
	}
	for ws, v := range s.views {
		all[ws] = v
	}
	return all
}

// clearSiteData deletes what the pages of scope stored: sign-ins, storage
// and caches. It waits for the UI thread.
func (s *Shell) clearSiteData(scope string) error {
	if s.clearSite != nil {
		return s.clearSite(scope)
	}
	return mygo.NewSession(browser.ProfileID(scope)).ClearData(mygo.SiteDataAll)
}

// webPagesOf are the open pages of scope. Called under s.mu.
func (s *Shell) webPagesOf(scope string) []*browserTab {
	var out []*browserTab
	for _, m := range []map[string]*browserTab{s.browsers, s.extraWeb} {
		for _, t := range m {
			if t.scope == scope {
				out = append(out, t)
			}
		}
	}
	return out
}

// clearWebProfile signs a profile out everywhere and has its sites ask for
// permissions again. Called under s.mu.
func (s *Shell) clearWebProfile(p webScope) {
	if s.browserUI.busy {
		return
	}
	s.browserUI.busy = true
	for key := range s.asleep {
		// What a sleeping page kept of its forms goes too.
		if ws, id, _ := strings.Cut(key, "|"); browserScope(ws, id) == p.scope {
			s.asleep[key].state = nil
		}
	}
	go func() {
		err := s.clearSiteData(p.scope)
		s.post(func() {
			s.browserUI.busy = false
			if err != nil {
				s.notice = tx("清除浏览器数据失败：") + describe(err)
				return
			}
			lib := s.profileFor(p.scope)
			lib.grantMu.Lock()
			granted := len(lib.Grants) > 0
			lib.Grants = nil
			lib.grantMu.Unlock()
			if granted {
				s.saveBrowser(lib)
			}
			for _, t := range s.webPagesOf(p.scope) {
				if t.view != nil {
					go t.view.Page().Reload()
				}
			}
			s.notice = fmt.Sprintf(tx("已清除「%s」的网站数据"), p.name)
		})
	}()
}

// deleteWebProfile closes the tabs of a profile the user made and deletes
// all it holds. Called under s.mu.
func (s *Shell) deleteWebProfile(p webScope) {
	if s.browserUI.busy || p.named == "" {
		return
	}
	s.browserUI.busy = true
	retired := s.closeWebScope(p.scope)
	go func() {
		for _, t := range retired {
			t.destroy()
		}
		err := s.clearSiteData(p.scope)
		s.post(func() {
			s.browserUI.busy = false
			if err == nil {
				err = s.profileFor(p.scope).store.Remove()
			}
			if err != nil {
				s.notice = tx("删除配置档失败：") + describe(err)
				return
			}
			delete(s.profiles, p.scope)
			shared := s.profileFor("")
			shared.RemoveProfile(p.named)
			s.saveBrowser(shared)
			if s.browserOpts().NewTabs == app.BrowserTabsNamed+p.named {
				s.setBrowserOpts(func(o *app.BrowserOptions) { o.NewTabs = "" })
			}
			s.notice = fmt.Sprintf(tx("已删除配置档「%s」"), p.named)
		})
	}()
}

// closeWebScope closes every tab of scope, wherever it stands, and returns
// their pages to end.
func (s *Shell) closeWebScope(scope string) []*browserTab {
	for ws, v := range s.webViews() {
		in := func(id string) bool { return browserScope(ws, id) == scope }
		side := func(st *sideState) {
			for _, t := range append([]sideTab(nil), st.tabs...) {
				if t.kind == tabBrowser && in(t.id) {
					st.closeTab(t.id)
				}
			}
		}
		side(&v.homeSide)
		for _, tk := range v.tasks {
			side(&tk.side)
		}
		if d := &v.desk; d.layout != nil {
			ids := map[string]bool{}
			d.layout.Root.Leaves(func(n *tabs.Node) {
				for _, t := range n.Tabs {
					if t.Kind == tabs.Browser && in(t.Resource) {
						ids[t.Resource] = true
					}
				}
			})
			for _, w := range d.windows {
				if w.tab.Kind == tabs.Browser && in(w.tab.Resource) {
					ids[w.tab.Resource] = true
				}
			}
			for id := range ids {
				s.closeDeskWeb(v, id)
				delete(d.returnURLs, tabs.Tab{Kind: tabs.Browser, Resource: id}.Key())
			}
		}
	}
	var retired []*browserTab
	for key, t := range s.extraWeb {
		if t.scope == scope {
			delete(s.extraWeb, key)
			t.resetTools()
			retired = append(retired, t)
		}
	}
	for key := range s.asleep {
		if ws, id, _ := strings.Cut(key, "|"); browserScope(ws, id) == scope {
			delete(s.asleep, key)
		}
	}
	return retired
}

// setSearchEngine is the engine of every profile; one can still be given
// another from the browser's menu.
func (s *Shell) setSearchEngine(name string) {
	for _, p := range s.webScopes() {
		if lib := s.profileFor(p.scope); lib.Engine != name {
			lib.Engine = name
			s.saveBrowser(lib)
		}
	}
}

// clearWebHistory deletes the visits of every profile since then, and
// reports how many there were.
func (s *Shell) clearWebHistory(since time.Time) int {
	n := 0
	for _, p := range s.webScopes() {
		lib := s.profileFor(p.scope)
		if gone := len(lib.ClearSince(since)); gone > 0 {
			n += gone
			s.saveBrowser(lib)
		}
	}
	// 撤销 in a history panel would bring back what is cleared here.
	for _, m := range []map[string]*browserTab{s.browsers, s.extraWeb} {
		for _, t := range m {
			t.removed = nil
		}
	}
	return n
}

// --- site permissions

// webRemembersGrants says that the web engine keeps each answer by itself:
// WebView2 does, and asks again only once the profile's data is cleared.
var webRemembersGrants = runtime.GOOS == "windows"

// permitSite answers a page that asks for the camera and the like, on the UI
// thread and without s.mu.
func (s *Shell) permitSite(tab *browserTab, req mygo.PermissionRequest) bool {
	message := browserPermission(req)
	if message == "" {
		return false
	}
	u, _ := url.Parse(req.Origin)
	origin := u.Scheme + "://" + u.Host
	var kinds []string
	for _, k := range req.Permissions {
		kinds = append(kinds, string(k))
	}
	p := tab.profile
	p.grantMu.Lock()
	granted := p.Granted(origin, kinds)
	p.grantMu.Unlock()
	if granted {
		return true
	}
	opts := mygo.MessageOptions{Type: mygo.MessageQuestion, Title: tx("站点权限"), Message: message,
		Detail:  tx("仅在信任该站点时允许。网页和操作此页的 Agent 都可能使用此权限。"),
		Buttons: []string{tx("拒绝"), tx("仅这次允许"), tx("始终允许")}, DefaultButton: 0, CancelButton: 0}
	if webRemembersGrants {
		opts.Buttons = []string{tx("拒绝"), tx("允许")}
	}
	answer := 0
	if s.askPermission != nil {
		answer = s.askPermission(opts)
	} else {
		opts.Parent = tab.view.Window()
		if r, err := mygo.Dialog.Message(opts); err == nil {
			answer = r.Button
		}
	}
	if answer == 2 || answer == 1 && webRemembersGrants {
		p.grantMu.Lock()
		p.Grant(origin, kinds)
		p.grantMu.Unlock()
		s.post(func() {
			if s.profiles[tab.scope] == p {
				s.saveBrowser(p)
			}
		})
	}
	return answer == 1 || answer == 2
}

// siteGrant is one permission of one site in one profile.
type siteGrant struct {
	profile      webScope
	origin, kind string
}

func (s *Shell) siteGrants() []siteGrant {
	var out []siteGrant
	for _, p := range s.webScopes() {
		lib := s.profileFor(p.scope)
		lib.grantMu.Lock()
		for _, g := range lib.Grants {
			for _, k := range g.Kinds {
				out = append(out, siteGrant{p, g.Origin, k})
			}
		}
		lib.grantMu.Unlock()
	}
	return out
}

func (s *Shell) revokeSite(g siteGrant) {
	lib := s.profileFor(g.profile.scope)
	lib.grantMu.Lock()
	lib.Revoke(g.origin, g.kind)
	lib.grantMu.Unlock()
	s.saveBrowser(lib)
}

// confirmStep is a small button that asks before it acts: pressed once it
// turns into 取消 and the step itself.
func (s *Shell) confirmStep(c *ui.Context, key, label, confirm string, usable bool) bool {
	if s.danger.waiting(key) {
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			s.danger.close()
		}
		return smallButton(c, btnDanger, confirm).Clicked() && usable && s.danger.press(key)
	}
	if smallUsableButton(c, btnSecondary, label, usable).Clicked() && usable {
		s.danger.press(key)
	}
	return false
}

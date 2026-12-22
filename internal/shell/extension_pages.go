package shell

import (
	"context"
	"encoding/json"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/editorhost"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

// A plugin's own page in the window (contributes.pages): an .html file of its
// package on a sheet of its own, with an entry in 更多页面. editorhost serves
// it as it does an editor's page, on an address of its own with no network;
// what it shows comes from the web_page contribution its sidecar registers
// under the page's id, and what it asks for goes back as onUiAction.

// extensionWeb is a plugin's page: "plugin-web:" + package + "#" + id.
const extensionWeb = "plugin-web:"

func webPageID(name, id string) string { return extensionWeb + name + "#" + id }

func pageIcon(p pkg.WebPage) *ui.SVG {
	if ic := navIcons[p.Icon]; ic != nil {
		return ic
	}
	return icPuzzle
}

// webPage is a page that was opened. It keeps running while another page is in
// front, so that going back finds it as it was left.
type webPage struct {
	from string // the installed package it was served from
	raw  string // what the sidecar gave it last
	sess *editorhost.Session
	view *mygo.WebView
	err  string
}

// webPageAt is the plugin page of the page in front.
func (s *Shell) webPageAt() (host.Installed, pkg.WebPage, bool) {
	for _, r := range s.extensionsHere() {
		for _, p := range r.Contributes.Pages {
			if s.page == webPageID(r.Name, p.ID) {
				return r, p, true
			}
		}
	}
	return host.Installed{}, pkg.WebPage{}, false
}

// webPageData is what the sidecar gives the page: the data of its web_page
// contribution of the page's id, "" for none.
func (s *Shell) webPageData(plugin, id string) string {
	ct, ok := s.contribs[plugin+"#"+id]
	if !ok || ct.Type != "web_page" {
		return ""
	}
	var body struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(ct.Raw, &body) != nil {
		return ""
	}
	return string(body.Data)
}

func (s *Shell) webPageView(c *ui.Context, pal *palette) {
	r, p, ok := s.webPageAt()
	if !ok {
		// Its plugin is gone, or takes no part in the workspace in front.
		s.openPlugins()
		return
	}
	id := s.page
	w := s.ext.pages[id]
	if w == nil && s.NewWebView != nil && r.StoreDir != "" {
		w = s.startWebPage(id, r, p)
	}
	pageHeader(c, pal, head{parents: []crumb{{label: s.packageTitle(r.Name), open: func() { s.openPluginDetail(r.Name) }}}, title: p.Title, actions: func() {
		if w != nil && (w.view != nil || w.err != "") && iconButton(c, pal, icReload, tx("重新加载"), false).Clicked() {
			s.dropWebPage(id)
		}
	}})
	switch {
	case w == nil || w.err != "":
		why := tx("这里没有可用的网页视图。")
		if w != nil {
			why = w.err
		}
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, tx("打不开这个网页"), why, nil)
		})
	case w.view == nil:
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() { ui.Spinner(c) })
	default:
		w.sess.SetDark(c.Theme().Dark)
		if raw := s.webPageData(r.Name, p.ID); raw != w.raw {
			w.raw = raw
			w.sess.Replace([]byte(raw))
		}
		ui.WebView(c, w.view).Key(id).Grow(1)
	}
}

// startWebPage serves a plugin's page and opens a web view on it, in the
// background.
func (s *Shell) startWebPage(id string, r host.Installed, p pkg.WebPage) *webPage {
	w := &webPage{from: r.StoreDir, raw: s.webPageData(r.Name, p.ID)}
	if s.ext.pages == nil {
		s.ext.pages = map[string]*webPage{}
	}
	s.ext.pages[id] = w
	cfg := editorhost.Config{Root: r.StoreDir, Entry: p.Entry, Text: true, ReadOnly: true, Dark: s.lastDark, Document: []byte(w.raw),
		Action: func(name string, payload json.RawMessage) error {
			s.mu.Lock()
			calls := s.calls()
			s.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
			defer cancel()
			return calls.UIAction(ctx, r.Name, p.ID, name, payload)
		},
		Log: func(line string) { s.post(func() { s.extensionLog(r.Name + " · " + line) }) }}
	open := s.NewWebView
	go func() {
		sess, err := editorhost.New(cfg)
		var view *mygo.WebView
		if err == nil {
			// Confined before it loads, so it is never at the address without.
			s.ext.webBases.Store(sess.Base(), true)
			view, err = open()
		}
		if err == nil && view != nil {
			page := view.Page()
			s.confineWebEdits(page)
			page.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
			page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
			err = page.LoadURL(sess.URL())
		}
		s.post(func() {
			if err == nil && s.ext.pages[id] == w {
				w.sess, w.view = sess, view
				return
			}
			if err != nil {
				w.err = describe(err)
			}
			go s.closeWebPage(sess, view)
		})
	}()
	return w
}

// closeWebPage ends a page: its web view first, so that it is confined to its
// address for as long as it runs. Not under s.mu.
func (s *Shell) closeWebPage(sess *editorhost.Session, view *mygo.WebView) {
	if view != nil && !view.IsDestroyed() {
		view.Destroy()
	}
	if sess != nil {
		s.ext.webBases.Delete(sess.Base())
		sess.Close()
	}
}

// dropWebPage forgets an opened page; shown again, it starts anew.
func (s *Shell) dropWebPage(id string) {
	if w := s.ext.pages[id]; w != nil {
		delete(s.ext.pages, id)
		go s.closeWebPage(w.sess, w.view)
	}
}

// retireWebPages ends the pages of plugins that were removed or replaced by
// another version.
func (s *Shell) retireWebPages() {
	for id, w := range s.ext.pages {
		kept := false
		for _, r := range s.plugins {
			if r.Incomplete || r.Contributes == nil || r.StoreDir != w.from {
				continue
			}
			for _, p := range r.Contributes.Pages {
				kept = kept || webPageID(r.Name, p.ID) == id
			}
		}
		if !kept {
			s.dropWebPage(id)
		}
	}
}

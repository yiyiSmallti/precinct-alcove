package shell

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
)

type deskWindow struct {
	win     *mygo.Window
	tab     tabs.Tab
	group   int
	browser *browserTab
}

func (w *deskWindow) focus() {
	if w.win != nil {
		go w.win.Focus()
	}
}

// Persist popped-out tabs docked. They must survive an application quit
// even when the main window has already stopped accepting updates.
func (d *workspaceDesk) snapshot() *tabs.Layout {
	if len(d.windows) == 0 {
		return d.layout
	}
	b, _ := json.Marshal(d.layout)
	var l tabs.Layout
	if json.Unmarshal(b, &l) != nil {
		return d.layout
	}
	for _, w := range d.windows {
		n := l.Group(w.group)
		if n == nil {
			n = l.Group(l.Focus)
		}
		l.Open(n, w.tab)
	}
	return &l
}

func (s *Shell) canDetach(v *wsView, t tabs.Tab) bool {
	// The shared agent browser and the side column's numbered pages can
	// also be in use outside the tree. Only transfer privately owned pages.
	if t.Kind == tabs.Browser {
		return s.Post != nil && strings.HasPrefix(t.Resource, "web:main-") && s.webTabOf(v.ws.ID, t.Resource) != nil
	}
	return s.Post != nil && (t.Kind == tabs.Task && t.TaskID != "" || t.Kind == tabs.Changes || t.Kind == tabs.File)
}

func (s *Shell) detachDesk(v *wsView, n *tabs.Node, t tabs.Tab) {
	d := &v.desk
	key := t.Key()
	if d.windows == nil {
		d.windows = map[string]*deskWindow{}
	}
	w := &deskWindow{tab: t, group: n.ID}
	d.windows[key] = w
	d.layout.Close(key, false)
	d.release(key)
	title := s.deskTitle(v, t) + " · Alcove"
	ws := v.ws.ID
	var original *browserTab
	if t.Kind == tabs.Browser {
		original = s.webTabOf(ws, t.Resource)
	}
	// Creating a native window may synchronously build its first frame.
	// Do it outside Shell.mu and publish the handle under the lock.
	go func() {
		win := mygo.NewWindow(mygo.WindowOptions{Title: title, Width: 900, Height: 700, MinWidth: 480, MinHeight: 360, Content: ui.View(func(c *ui.Context) { s.deskWindowView(c, v, w) })})
		win.OnClosed(func() { s.post(func() { s.returnDesk(v, w) }) })
		var page *browserTab
		if original != nil {
			// MyGo cannot reparent WebViews. Keep session bytes in memory only;
			// WebKit can include form data. WebView2 restores just the address.
			state, err := original.view.Page().SessionState()
			if err == nil {
				var child *mygo.WebView
				child, err = win.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{Session: mygo.NewSession("browser"), SessionState: state, PinchZoom: true, SwipeNavigation: true}})
				if err == nil {
					page = &browserTab{view: child}
					s.wireBrowser(ws, page)
				}
			}
			if err != nil {
				s.post(func() { s.notice = "无法移出浏览器：" + describe(err); s.returnDesk(v, w) })
				win.Close()
				return
			}
		}
		s.post(func() {
			if d.windows[key] != w {
				return
			}
			if page != nil && !win.IsDestroyed() {
				page.url = page.view.Page().URL()
				if page.url == "" {
					page.url = original.url
				}
				page.address = shownURL(page.url)
				w.browser = page
				s.extraWeb[ws+"|"+t.Resource] = page
				go original.view.Destroy()
			}
			w.win = win
			if win.IsDestroyed() {
				s.returnDesk(v, w)
			} else {
				win.Invalidate()
			}
		})
	}()
}

func (s *Shell) returnDesk(v *wsView, w *deskWindow) {
	d := &v.desk
	k := w.tab.Key()
	if d.windows[k] != w {
		return
	}
	delete(d.windows, k)
	if w.browser != nil {
		delete(s.extraWeb, v.ws.ID+"|"+w.tab.Resource)
		if web(w.browser.url) && w.browser.url != "about:blank" {
			if d.returnURLs == nil {
				d.returnURLs = map[string]string{}
			}
			d.returnURLs[k] = w.browser.url
		}
	}
	d.release(k)
	l := d.layout
	n := l.Group(w.group)
	if n == nil {
		n = l.Group(l.Focus)
	}
	if w.tab.TaskID == "" || v.tasks[w.tab.TaskID] != nil {
		l.Open(n, w.tab)
	}
	d.dirty = true
	d.flush(s, v)
}

func (s *Shell) deskWindowView(c *ui.Context, v *wsView, w *deskWindow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w.win == nil || v.desk.windows[w.tab.Key()] != w {
		return
	}
	// The normal event pump invalidates the main window. Refresh this
	// secondary view as well while its task receives runtime events.
	c.After(150 * time.Millisecond)
	pal := useTheme(c, s.settings.Appearance)
	pal.reply = &markdown.Options{Theme: pal.md.Theme, Code: s.replyBlocks(pal, nil, false)}
	ui.Column(c).Fill().Background(pal.content).Children(func() {
		ui.Row(c).Height(paneHeadH).Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, s.deskTitle(v, w.tab)).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if smallButton(c, btnSecondary, "移回主窗口").Clicked() {
				go w.win.Close()
			}
		})
		if s.views[v.ws.ID] != v || w.tab.TaskID != "" && v.tasks[w.tab.TaskID] == nil {
			ui.Text(c, "工作区或任务已不可用").FontSize(13).TextColor(pal.subtle)
			return
		}
		d := &v.desk
		if w.browser != nil {
			s.browserPanelFor(c, pal, v, w.tab.Resource, "")
			return
		}
		d.secondary = true
		defer func() { d.secondary = false }()
		s.deskContent(c, pal, v, d.layout.Group(d.layout.Focus), w.tab)
	})
}

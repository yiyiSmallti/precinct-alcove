package shell

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
)

type deskWindow struct {
	newOpenUI func() (*mygo.WebView, error)
	win       *mygo.Window
	tab       tabs.Tab
	group     int
	browser   *browserTab
	returning bool
}

func (w *deskWindow) focus() {
	if w.win != nil {
		go w.win.Focus()
	}
}

// Persist popped-out tabs docked. They must survive an application quit
// even when the main window has already stopped accepting updates.
func (d *workspaceDesk) snapshot() *tabs.Layout {
	l := d.layout.Clone()
	for _, w := range d.windows {
		n := l.Group(w.group)
		if n == nil {
			n = l.Group(l.Focus)
		}
		l.Open(n, w.tab)
	}
	return l
}

func (s *Shell) canDetach(v *wsView, t tabs.Tab) bool {
	// The shared agent browser and the side column's numbered pages can
	// also be in use outside the tree. Only transfer privately owned pages.
	if t.Kind == tabs.Browser {
		return s.MainWindow != nil && s.Post != nil && strings.HasPrefix(t.Resource, "web:main-") && s.webTabOf(v.ws.ID, t.Resource) != nil
	}
	return s.Post != nil && (t.Kind == tabs.Task && t.TaskID != "" || t.Kind == tabs.Terminal || t.Kind == tabs.Changes || t.Kind == tabs.File)
}

func (s *Shell) detachDesk(v *wsView, n *tabs.Node, t tabs.Tab) {
	if t.Kind != tabs.Browser {
		s.moveToWindow(v, n, t)
		return
	}
	original := s.webTabOf(v.ws.ID, t.Resource)
	if original == nil {
		return
	}
	go func() {
		if !confirmDeskMove(s.MainWindow, "移到新窗口") {
			return
		}
		s.post(func() {
			d := &v.desk
			if d.layout == nil || s.views[v.ws.ID] != v || s.webTabOf(v.ws.ID, t.Resource) != original {
				return
			}
			if g, i := d.layout.Find(t.Key()); g != nil {
				s.moveToWindow(v, g, g.Tabs[i])
				d.dirty = true
				d.flush(s, v)
			}
		})
	}()
}

func (s *Shell) moveToWindow(v *wsView, n *tabs.Node, t tabs.Tab) {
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
			var err error
			page, err = s.transferBrowser(ws, original, win)
			if err != nil {
				s.post(func() { s.notice = tx("无法移出浏览器：") + describe(err); s.returnDesk(v, w) })
				win.Destroy()
				return
			}
		}
		s.post(func() {
			if d.windows[key] != w {
				go win.Destroy()
				return
			}
			if page != nil && !win.IsDestroyed() {
				if page.url == "" {
					page.url = original.url
				}
				page.address = shownURL(page.url)
				w.browser = page
				// Both the system close control and the dock button take this path.
				win.OnClose(func(e *mygo.CloseEvent) {
					if s.MainWindow.IsDestroyed() || s.quitting.Load() {
						return
					}
					e.PreventDefault()
					s.post(func() { s.requestBrowserReturn(v, w) })
				})
				s.inherit(ws, page, original)
				s.extraWeb[ws+"|"+t.Resource] = page
				go original.view.Destroy()
			}
			w.newOpenUI = openUIFactory(win)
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
	s.closeDeskFrame(w)
	if w.browser != nil {
		// The workspace may have left with its device and come back since,
		// with a page of its own under this key.
		if id := v.ws.ID + "|" + w.tab.Resource; s.extraWeb[id] == w.browser {
			delete(s.extraWeb, id)
		}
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
	defer s.beginDeskFrame(w)()
	defer s.emulatorFrame()()
	defer s.flushDrafts()
	// The conversation's rows take the state themselves when they are built
	// outside a view (thread); in this one it is already held.
	s.viewing = true
	defer func() { s.viewing = false }()
	// The normal event pump invalidates the main window. Refresh this
	// secondary view as well while its task receives runtime events.
	c.After(150 * time.Millisecond)
	pal := s.extensionTheme(c)
	pal.reply = &markdown.Options{Theme: pal.md.Theme, OnLink: pal.md.OnLink, Code: s.replyBlocks(pal, nil, false)}
	ui.Column(c).Fill().Background(pal.content).Children(func() {
		ui.Row(c).Height(paneHeadH).Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, s.deskTitle(v, w.tab)).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if smallButton(c, btnSecondary, tx("移回主窗口")).Clicked() {
				go w.win.Close()
			}
		})
		if s.views[v.ws.ID] != v || w.tab.TaskID != "" && v.tasks[w.tab.TaskID] == nil {
			ui.Text(c, tx("工作区或任务已不可用")).FontSize(13).TextColor(pal.subtle)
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

// A repaint in one window says nothing about visibility in another. The
// caller holds Shell.mu through the entire frame, including the sweep.
func (s *Shell) beginDeskFrame(w *deskWindow) func() {
	s.deskFrame = w
	if f := s.vault; f != nil && f.owner == w {
		f.visible = false
	}
	return func() {
		s.releaseOpenUI()
		if f := s.vault; f != nil && f.owner == w && !f.visible {
			s.closeVault(false)
		}
		s.deskFrame = nil
	}
}

func (s *Shell) closeDeskFrame(w *deskWindow) {
	s.sweepOpenUI(w, true)
	s.closeEmulators(w)
	if f := s.vault; f != nil && f.owner == w {
		s.closeVault(false)
	}
}

package shell

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
)

// File pages cannot reuse the side column's single web view: several
// different files can be visible simultaneously. Browser pages, in contrast,
// must retain the existing browsing session and takeover controls.
type deskPage struct {
	preview *mygo.WebView
	failure string
}

func (d *workspaceDesk) release(key string) {
	if p := d.pages[key]; p != nil {
		delete(d.pages, key)
		if p.preview != nil {
			go p.preview.Destroy()
		}
	}
}

func deskFilePath(dir, rel string) (string, error) {
	if !filepath.IsLocal(rel) {
		return "", errors.New("文件不在任务目录内")
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	path, err := filepath.EvalSymlinks(filepath.Join(root, rel))
	if err != nil {
		return "", err
	}
	resolved, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(resolved) {
		return "", errors.New("文件不在任务目录内")
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("无法预览这个文件")
	}
	return path, nil
}

func (s *Shell) deskPreview(dir, rel string, dark bool, win *mygo.Window) (*mygo.WebView, error) {
	path, err := deskFilePath(dir, rel)
	if err != nil {
		return nil, err
	}
	srv, err := s.ensurePreviewServer()
	if err != nil {
		return nil, err
	}
	var view *mygo.WebView
	if win != nil {
		view, err = win.NewWebView(mygo.WebViewOptions{URL: "about:blank", Page: mygo.PageOptions{Untrusted: true, Session: mygo.NewEphemeralSession()}})
	} else if s.NewWebView != nil {
		view, err = s.NewWebView()
	}
	if err != nil {
		return nil, err
	}
	if view == nil {
		return nil, errNoBrowser
	}
	page := view.Page()
	page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	page.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
	if err = page.LoadURL(srv.URL(path, dark)); err != nil {
		view.Destroy()
		return nil, err
	}
	return view, nil
}

func (s *Shell) deskPageBody(c *ui.Context, pal *palette, v *wsView, t tabs.Tab) {
	d := &v.desk
	key := t.Key()
	p := d.pages[key]
	if p == nil {
		if d.pages == nil {
			d.pages = map[string]*deskPage{}
		}
		p = &deskPage{}
		d.pages[key] = p
		back := d.returnURLs[key]
		delete(d.returnURLs, key)
		dir, ws, dark := deskDir(v, t.TaskID), v.ws.ID, c.Theme().Dark
		var win *mygo.Window
		if w := d.windows[key]; w != nil {
			win = w.win
		}
		if t.Kind == tabs.File && s.isRemote() && !s.showsHost() {
			p.failure = "无法在这台设备上预览远程文件"
		} else {
			go func() {
				var view *mygo.WebView
				var err error
				if t.Kind == tabs.Browser {
					var b *browserTab
					b, err = s.webTab(ws, t.Resource, true)
					if b != nil && back != "" {
						err = b.view.Page().LoadURL(back)
					}
				} else {
					view, err = s.deskPreview(dir, t.Resource, dark, win)
				}
				s.post(func() {
					if d.pages[key] != p {
						if view != nil {
							go view.Destroy()
						}
						return
					}
					p.preview = view
					if err != nil {
						p.failure = describe(err)
					}
					if win != nil {
						win.Invalidate()
					}
				})
			}()
		}
	}
	if p.failure != "" {
		ui.Column(c).Grow(1).Padding(16).Gap(8).Children(func() {
			ui.Text(c, p.failure).FontSize(13).TextColor(c.Theme().TextMuted)
			if smallButton(c, btnSecondary, "重试").Clicked() {
				d.release(key)
			}
		})
		return
	}
	if t.Kind == tabs.Browser {
		s.browserPanelFor(c, pal, v, t.Resource, "")
		return
	}
	ui.Row(c).Height(paneHeadH).Padding(0, 8).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, filepath.ToSlash(t.Resource)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if iconButton(c, pal, icReload, "刷新文件", false).Clicked() {
			d.release(key)
		}
	})
	if p.preview != nil && d.pages[key] == p {
		ui.WebView(c, p.preview).Grow(1)
	} else {
		ui.Spinner(c)
	}
}

// Closing a privately owned browser must stop its background page, without
// destroying a side-column or agent browser. Reopen remembers only the URL
// in memory. Never serialize addresses, history, cookies or form data.
func (s *Shell) retireDeskBrowser(v *wsView, t tabs.Tab, remember bool) {
	if t.Kind != tabs.Browser || !strings.HasPrefix(t.Resource, "web:main-") {
		return
	}
	id := v.ws.ID + "|" + t.Resource
	b := s.extraWeb[id]
	if b == nil {
		return
	}
	delete(s.extraWeb, id)
	if remember && web(b.url) && b.url != "about:blank" {
		d := &v.desk
		if d.returnURLs == nil {
			d.returnURLs = map[string]string{}
		}
		d.returnURLs[t.Key()] = b.url
	}
	go b.view.Destroy()
}

// Called only after workspace removal succeeds, never for browser.close (an
// agent must not be able to close the user's other tabs). Invalidate the
// owners first so late preview/window callbacks cannot republish resources.
func (s *Shell) disposeDesk(ws string) {
	if v := s.views[ws]; v != nil {
		d := &v.desk
		for key := range d.pages {
			d.release(key)
		}
		for key, w := range d.windows {
			delete(d.windows, key)
			s.closeDeskFrame(w)
			if w.win != nil {
				go w.win.Destroy()
			}
		}
		d.returnURLs = nil
		d.pending = nil
	}
	for id, b := range s.extraWeb {
		if strings.HasPrefix(id, ws+"|") {
			delete(s.extraWeb, id)
			if b.view != nil {
				go b.view.Destroy()
			}
		}
	}
}

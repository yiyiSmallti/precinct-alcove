package shell

import (
	"runtime"

	"github.com/egoist/mygo"
)

func deskMovePrompt(parent *mygo.Window, action, platform string) mygo.MessageOptions {
	detail := tx("将尝试恢复浏览历史和表单。未提交的表单或在线编辑内容可能丢失，请先保存。")
	if platform == "windows" {
		detail = tx("Windows 只能恢复网址。未提交的表单和在线编辑内容会丢失，请先保存。")
	}
	return mygo.MessageOptions{Parent: parent, Type: mygo.MessageWarning, Title: tx(action),
		Message: tx("移动浏览器会重新加载网页，继续吗？"), Detail: detail,
		Buttons: []string{tx(action), tx("取消")}, DefaultButton: 1, CancelButton: 1, DestructiveButtons: []int{0}}
}

func confirmDeskMove(parent *mygo.Window, action string) bool {
	r, err := mygo.Dialog.Message(deskMovePrompt(parent, action, runtime.GOOS))
	return err == nil && r.Button == 0
}

// SessionState may contain private form values. It travels straight to the
// destination WebView, never to the workspace snapshot or the closed list.
func (s *Shell) transferBrowser(ws string, original *browserTab, target *mygo.Window) (*browserTab, error) {
	state, err := original.view.Page().SessionState()
	if err != nil {
		return nil, err
	}
	opts := browserPageOptions(original.scope, s.browserOpts())
	s.mu.Lock()
	zoom := original.zoom
	s.mu.Unlock()
	opts.URL, opts.Page.SessionState, opts.Page.ZoomFactor = "", state, float64(zoom)/100
	view, err := target.NewWebView(opts)
	if err != nil {
		return nil, err
	}
	// The profile, zoom and viewport come along. The tools do not: they
	// belong to the document, which loads anew.
	page := &browserTab{view: view, url: view.Page().URL()}
	s.mu.Lock()
	page.webTools = webTools{profile: original.profile, scope: original.scope, zoom: zoom, width: original.width, height: original.height}
	s.mu.Unlock()
	if target != s.MainWindow {
		page.window = target
	}
	s.wireBrowser(ws, page)
	return page, nil
}

func (s *Shell) requestBrowserReturn(v *wsView, w *deskWindow) {
	if v.desk.windows[w.tab.Key()] != w || w.returning || w.browser == nil {
		return
	}
	w.returning = true
	ws, source := v.ws.ID, w.browser
	go func() {
		var page *browserTab
		var err error
		if confirmDeskMove(w.win, "移回主窗口") {
			page, err = s.transferBrowser(ws, source, s.MainWindow)
		}
		s.post(func() {
			if s.finishBrowserReturn(v, w, page, err) {
				go w.win.Destroy()
				go s.MainWindow.Focus()
			}
		})
	}()
}

// Both cancellation (nil page) and restore failure leave the live page in
// its original window. Only success permits the caller to destroy the window.
func (s *Shell) finishBrowserReturn(v *wsView, w *deskWindow, page *browserTab, err error) bool {
	w.returning = false
	if v.desk.windows[w.tab.Key()] != w {
		if page != nil {
			go page.view.Destroy()
		}
		return false
	}
	if err != nil {
		s.notice = tx("无法移回浏览器：") + describe(err)
		return false
	}
	if page == nil {
		return false
	}
	if page.url == "" {
		page.url = w.browser.url
	}
	page.address = shownURL(page.url)
	s.inherit(v.ws.ID, page, w.browser)
	s.extraWeb[v.ws.ID+"|"+w.tab.Resource] = page
	w.browser = nil
	s.returnDesk(v, w)
	return true
}

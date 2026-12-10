package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// filePreviewState holds the file currently previewed in a workspace's
// right-hand pane. It uses its own WebView (Shell.previewViews) rather than
// the workspace's browser tab so previewing files never disturbs the user's
// or Agent's browsing session.
type filePreviewState struct {
	path string
	meta filepreview.FileMeta
	url  string
	dark bool
	err  string
	// plugin is set while the file is shown through a plugin's editor.
	plugin bool
	// edit is set while the file is being edited here.
	edit *fileEdit
}

func (s *Shell) ensurePreviewServer() (*filepreview.Server, error) {
	s.previewSrvMu.Lock()
	defer s.previewSrvMu.Unlock()
	if s.previewSrv != nil {
		return s.previewSrv, nil
	}
	srv, err := filepreview.New()
	if err != nil {
		return nil, err
	}
	s.previewSrv = srv
	return srv, nil
}

// ClosePreviewServer shuts down the local loopback file preview server if it
// was started.
func (s *Shell) ClosePreviewServer() {
	s.previewSrvMu.Lock()
	srv := s.previewSrv
	s.previewSrv = nil
	s.previewSrvMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// previewWebView returns the workspace's file preview WebView, creating it
// when create is true. Must be called without s.mu held.
func (s *Shell) previewWebView(ws string, create bool) (*mygo.WebView, error) {
	s.mu.Lock()
	view := s.previewViews[ws]
	known := s.find(ws) != nil
	s.mu.Unlock()
	if !known {
		if view != nil {
			s.closeFilePreview(ws)
		}
		if create {
			return nil, fmt.Errorf("no workspace %s", ws)
		}
		return nil, nil
	}
	if view != nil || !create {
		return view, nil
	}
	if s.NewWebView == nil {
		return nil, nil
	}
	v, err := s.NewWebView()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if prev := s.previewViews[ws]; prev != nil {
		s.mu.Unlock()
		v.Destroy()
		return prev, nil
	}
	if s.previewViews == nil {
		s.previewViews = map[string]*mygo.WebView{}
	}
	s.previewViews[ws] = v
	s.mu.Unlock()
	page := v.Page()
	// External links clicked inside Markdown/HTML previews open externally.
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if web(req.URL) && s.OpenPath != nil {
			go func() { _ = s.OpenPath(req.URL) }()
		}
		return nil
	})
	page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	return v, nil
}

// closeFilePreview destroys the workspace's preview WebView and clears its
// preview state.
func (s *Shell) closeFilePreview(ws string) {
	s.mu.Lock()
	view := s.previewViews[ws]
	delete(s.previewViews, ws)
	if v := s.views[ws]; v != nil {
		if st := s.sideOf(v); st != nil {
			st.filePreview = nil
		}
	}
	s.mu.Unlock()
	if view != nil {
		view.Destroy()
	}
}

// openFilePreview opens path in the workspace's right-hand file preview pane.
// Directories fall back to opening with the system default file manager.
func (s *Shell) openFilePreview(ws, path string) {
	meta := filepreview.Inspect(path)
	if meta.IsDir {
		s.openDefault(path)
		return
	}
	srv, err := s.ensurePreviewServer()
	if err != nil {
		s.openDefault(path)
		return
	}

	s.mu.Lock()
	dark := s.lastDark
	s.mu.Unlock()

	u := srv.URL(meta.Path, dark)
	s.now(func() {
		v := s.view(ws)
		if v == nil {
			return
		}
		if st := s.sideOf(v); st != nil {
			st.filePreview = &filePreviewState{
				path: meta.Path,
				meta: meta,
				url:  u,
				dark: dark,
			}
		}
		s.sideShow(v, sideFiles)
	})

	view, err := s.previewWebView(ws, true)
	if err != nil {
		s.post(func() {
			if v := s.views[ws]; v != nil && s.previewOf(v) != nil && s.previewOf(v).path == meta.Path {
				s.previewOf(v).err = describe(err)
			}
		})
		return
	}
	if view != nil {
		if err := view.Page().LoadURL(u); err != nil {
			s.post(func() {
				if v := s.views[ws]; v != nil && s.previewOf(v) != nil && s.previewOf(v).path == meta.Path {
					s.previewOf(v).err = describe(err)
				}
			})
		}
	}
}

// reloadFilePreview re-inspects the currently previewed file and reloads it
// with the requested theme.
func (s *Shell) reloadFilePreview(ws, path string, dark bool) {
	srv, err := s.ensurePreviewServer()
	if err != nil {
		return
	}
	meta := filepreview.Inspect(path)
	u := srv.URL(meta.Path, dark)
	s.now(func() {
		v := s.views[ws]
		fp := s.previewOf(v)
		if v == nil || fp == nil || fp.path != path {
			return
		}
		fp.meta = meta
		fp.url = u
		fp.dark = dark
		fp.err = ""
	})
	view, err := s.previewWebView(ws, true)
	if err != nil {
		s.post(func() {
			if v := s.views[ws]; v != nil && s.previewOf(v) != nil && s.previewOf(v).path == path {
				s.previewOf(v).err = describe(err)
			}
		})
		return
	}
	if view != nil {
		_ = view.Page().LoadURL(u)
	}
}

// filePreviewBody renders the workspace's built-in file preview in the
// right column's 文件 panel.
func (s *Shell) filePreviewBody(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	fp := s.previewOf(v)
	if fp == nil {
		return
	}
	if fp.edit != nil {
		s.fileEditBody(c, pal, v, tk)
		return
	}
	t := c.Theme()
	// Sync light/dark theme if the user switched appearance while previewing.
	if !fp.plugin && fp.dark != t.Dark && fp.err == "" {
		fp.dark = t.Dark
		wsID, path, dark := v.ws.ID, fp.path, t.Dark
		go s.reloadFilePreview(wsID, path, dark)
	}
	view := s.previewViews[v.ws.ID]
	rel := fp.path
	if r, err := filepath.Rel(v.ws.Dir, fp.path); err == nil && !strings.HasPrefix(r, "..") {
		rel = filepath.ToSlash(r)
	}

	ui.Column(c).Key("file-preview-pane").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
		r := ui.Row(c).Height(52).Shrink(0).Padding(0, 10, 0, 14).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		if c.TitleBar().Height > 0 {
			r.DragWindow()
		}
		r.Children(func() {
			ui.Icon(c, icFile).Size(15, 15).TextColor(t.TextMuted).Shrink(0)
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Text(c, fp.meta.Name).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(rel)
					if fp.meta.KindLabel != "" {
						tag(c, pal, fp.meta.KindLabel)
					}
				})
				if rel != "" && rel != fp.meta.Name {
					ui.Text(c, rel).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
				}
			})
			if iconButton(c, pal, icReload, "刷新预览", false).Clicked() {
				wsID, path, dark := v.ws.ID, fp.path, t.Dark
				go s.reloadFilePreview(wsID, path, dark)
			}
			if s.Reveal != nil && iconButton(c, pal, icFolder, "在文件夹中显示", false).Clicked() {
				path := fp.path
				go s.Reveal(path)
			}
			if s.OpenPath != nil && iconButton(c, pal, icOpen, "用默认程序打开", false).Clicked() {
				path := fp.path
				go s.openDefault(path)
			}
			if ok, _ := s.editableFile(v, tk, fp.meta); ok {
				if smallButton(c, btnSecondary, "编辑").Tooltip("在预览里编辑这个文件").Clicked() {
					s.beginEdit(v, tk)
				}
			}
			if iconButton(c, pal, icClose, "关闭预览", false).Clicked() {
				if !s.askCloseUnsaved(v) {
					if st := s.sideOf(v); st != nil {
						st.filePreview = nil
					}
				}
			}
		})

		if !fp.plugin && officeKind(fp.meta.Kind) {
			ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(pal.waiting.Alpha(0.08)).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Icon(c, icPuzzle).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, "安装或启用 Quire 插件后可以在这里直接编辑这份文档").FontSize(12).TextColor(t.TextMuted).Grow(1).SingleLine().Ellipsis("…")
				if smallButton(c, btnPrimary, "用 Quire 插件编辑").Clicked() {
					s.page, s.prefs.tab = PageSettings, tabPlugins
				}
			})
		}
		body := ui.Column(c).Grow(1).MinHeight(0)
		body.Children(func() {
			switch {
			case fp.err != "":
				ui.Column(c).Grow(1).Padding(32, 24).Gap(12).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, icAlert).Size(24, 24).TextColor(t.Danger)
					ui.Text(c, "无法加载预览："+fp.err).FontSize(13).TextColor(t.TextMuted).TextAlign(ui.Center).MaxWidth(360)
					if s.OpenPath != nil && button(c, btnPrimary, "用默认程序打开").Clicked() {
						path := fp.path
						go s.openDefault(path)
					}
				})
			case view != nil:
				ui.WebView(c, view).Grow(1)
			default:
				ui.Column(c).Grow(1).Padding(32, 24).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, icFile).Size(24, 24).TextColor(t.TextMuted)
					ui.Text(c, fp.meta.Name).FontSize(15).FontWeight(600)
					ui.Text(c, fp.meta.KindLabel+" · "+rel).FontSize(12.5).TextColor(t.TextMuted).TextAlign(ui.Center).MaxWidth(380)
					if s.OpenPath != nil && button(c, btnGhost, "用默认程序打开").Clicked() {
						path := fp.path
						go s.openDefault(path)
					}
				})
			}
		})
	})
}

// previewViewsState is the file preview's state kept on Shell.
type previewViewsState struct {
	previewViews map[string]*mygo.WebView
	previewSrvMu sync.Mutex
	previewSrv   *filepreview.Server
	lastDark     bool
}

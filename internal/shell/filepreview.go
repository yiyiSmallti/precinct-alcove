package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

// filePreviewState holds the file currently previewed in a workspace's
// right-hand pane. It uses its own WebView (Shell.previewViews) rather than
// the workspace's browser tab so previewing files never disturbs the user's
// or Agent's browsing session.
type filePreviewState struct {
	tight    bool // narrow: the bar keeps to what matters most
	drawn    bool // laid out at least once
	custom   *extensionPreview
	original bool

	path string
	meta filepreview.FileMeta
	url  string
	dark bool
	// blame is set while the preview shows each line's commit.
	blame bool
	err   string
	// plugin is set while the file is shown through a plugin's editor.
	plugin bool
	// edit is set while the file is being edited here.
	edit *fileEdit
	// pin is where a file opened from 查看改动 must stay, nil for others.
	pin *filePin
	// starting is set while a plugin's editor is starting for the file.
	starting bool
	// line is the line the file was opened at, from 1, or 0.
	line int
	// col is the column on that line, from 1 in characters, or 0.
	col int
	// opening is set while the file is being read for editing.
	opening bool
	// pdfFind is the search in a PDF.
	pdfFind *pdfFindState
	// pdfForm is the form of a PDF, nil until it has been looked for.
	pdfForm *pdfFormState
}

// end ends what the tab has running.
func (fp *filePreviewState) end() {
	if fp == nil {
		return
	}
	if fp.edit != nil {
		fp.edit.cleanup()
	}
	if fp.pdfFind != nil {
		fp.pdfFind.end()
	}
	if fp.pdfForm != nil {
		fp.pdfForm.end()
	}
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
	s.serveLinkPreviews(srv)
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
	editing := s.confineWebEdits(page)
	// External links clicked inside Markdown/HTML previews open externally.
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if !editing() && isWebPage(req.URL) && s.linkRoutes() {
			s.post(func() { s.followLink(nil, req.URL) })
		} else if !editing() && web(req.URL) && s.OpenPath != nil {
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
		for _, tk := range v.tasks {
			for _, fp := range tk.side.previews {
				fp.end()
			}
			tk.side.previews = nil
		}
		for _, fp := range v.homeSide.previews {
			fp.end()
		}
		v.homeSide.previews = nil
	}
	s.mu.Unlock()
	if view != nil {
		view.Destroy()
	}
}

// openFilePreview opens path in the workspace's right-hand file preview pane,
// at a line from 1 unless it is 0.
// Directories fall back to opening with the system default file manager.
func (s *Shell) openFilePreview(ws, path string, pin *filePin, line int) {
	if pin != nil {
		if _, err := pin.stat(); err != nil {
			s.post(func() { s.notice = fmt.Sprintf(tx("无法打开文件：%s"), describe(err)) })
			return
		}
	}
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
	blame := s.blameByDefault(meta.Kind)
	u := s.previewPage(srv, meta.Path, dark, blame) + filepreview.LineFragment(line)
	s.mu.Unlock()

	editing := false
	s.now(func() {
		v := s.view(ws)
		if v == nil {
			return
		}
		st := s.sideOf(v)
		if st != nil {
			if editing = st.keepEdit(meta.Path); editing {
				st.preview(fileTabID(meta.Path)).edit.goTo(line)
				return
			}
			tab := sideTab{kind: tabFile, id: fileTabID(meta.Path), path: meta.Path}
			st.tab(tab)
			st.ensurePreviews()
			st.previews[tab.id].end()
			st.previews[tab.id] = &filePreviewState{
				path:  meta.Path,
				meta:  meta,
				url:   u,
				dark:  dark,
				blame: blame,
				pin:   pin,
				line:  line,
			}
		}
	})
	if editing {
		return
	}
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
	s.mu.Lock()
	var pin *filePin
	if fp := s.previewOf(s.views[ws]); fp != nil && fp.path == path {
		pin = fp.pin
	}
	s.mu.Unlock()
	if pin != nil {
		if _, err := pin.stat(); err != nil {
			s.now(func() {
				if fp := s.previewOf(s.views[ws]); fp != nil && fp.pin == pin {
					fp.err = describe(err)
				}
			})
			return
		}
	}
	meta := filepreview.Inspect(path)
	var u string
	s.now(func() {
		v := s.views[ws]
		fp := s.previewOf(v)
		if v == nil || fp == nil || fp.path != path || fp.plugin || fp.edit != nil {
			return
		}
		u = s.previewPage(srv, meta.Path, dark, fp.blame)
		fp.meta = meta
		fp.custom = nil
		fp.url = u
		fp.dark = dark
		fp.err = ""
	})
	if u == "" {
		return // the view is another file's by now
	}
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

// tightPreviewW is the width under which the bar of a preview drops the
// file's name and kind.
const tightPreviewW float32 = 340

// filePreviewBody renders the workspace's built-in file preview in the
// right column's 文件 panel.
func (s *Shell) filePreviewBody(c *ui.Context, pal *palette, v *wsView, tk *taskView, fp *filePreviewState) {
	if fp == nil {
		return
	}
	if fp.edit != nil {
		s.fileEditBody(c, pal, v, tk)
		return
	}
	t := c.Theme()
	// Sync light/dark theme if the user switched appearance while previewing.
	if !fp.plugin && !fp.starting && fp.dark != t.Dark && fp.err == "" {
		fp.dark = t.Dark
		wsID, path, dark := v.ws.ID, fp.path, t.Dark
		go s.reloadFilePreview(wsID, path, dark)
	}
	view := s.previewViews[v.ws.ID]
	// One preview WebView per workspace: a switch of task reloads it with the
	// task's own file, so task B never shows task A's preview.
	if view != nil && fp.url != "" && !fp.starting {
		s.previewLoad(v.ws.ID, fp.url)
	}
	rel := fp.path
	if r, err := filepath.Rel(v.ws.Dir, fp.path); err == nil && !strings.HasPrefix(r, "..") {
		rel = filepath.ToSlash(r)
	}

	pane := ui.Column(c).Key("file-preview-pane").Grow(1).MinHeight(0).Background(pal.content)
	if w := pane.Bounds().W; w == 0 && !fp.drawn {
		fp.drawn = true
		c.After(0) // its width is known once it has been laid out
	} else if w > 0 && fp.tight != (w < tightPreviewW) {
		fp.tight = !fp.tight
		c.After(0) // what was built before this is of the old width
	}
	pane.Children(func() {
		r := ui.Row(c).Height(paneHeadH).Shrink(0).Padding(0, 8, 0, 12).Gap(4).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		if fp.tight {
			r.Padding(0, 4).Gap(2)
		}
		if c.TitleBar().Height > 0 {
			r.DragWindow()
		}
		r.Children(func() {
			// Beside the tree there is only room for what is done to the
			// file; its tab says which one it is.
			ui.Row(c).Gap(4).Grow(1).Shrink(1).Basis(0).MinWidth(0).Clip().AlignItems(ui.Center).Children(func() {
				if fp.tight {
					return
				}
				ui.Icon(c, pal.fileIcon(fp.path)).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, fp.meta.Name).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(rel)
				if fp.meta.KindLabel != "" {
					tag(c, pal, fp.meta.KindLabel)
				}
			})
			if fp.meta.Kind == filepreview.KindPDF {
				pdfOpen := fp.pdfFind != nil && fp.pdfFind.open
				if iconButton(c, pal, icSearch, withKey(tx("在 PDF 中查找"), "F"), pdfOpen).Clicked() {
					fp.togglePDFFind()
				}
			}
			if iconButton(c, pal, icReload, tx("刷新预览"), false).Clicked() {
				wsID, path, dark := v.ws.ID, fp.path, t.Dark
				go s.reloadFilePreview(wsID, path, dark)
			}
			// The tree's own menu has these too.
			iconButton(c, pal, icFolder, tx("用…打开"), false).PopoverMenuButton(func(m *ui.Menu) { s.previewOpenMenu(m, fp) })
			if s.OpenPath != nil && iconButton(c, pal, icOpen, tx("用默认程序打开"), false).Clicked() {
				path := fp.path
				go s.openDefault(path)
			}
			s.toggleExtensionPreview(c, v, fp)
			if fp.starting {
				// The plugin's editor is about to take this tab.
			} else if ok, why := s.editableFile(v, tk, fp.meta); ok {
				if smallButton(c, btnSecondary, s.extensionText("edit", tx("编辑"))).Tooltip(tx("在预览里编辑这个文件")).Clicked() {
					s.beginEdit(v, tk)
				}
			} else if why != "" {
				ui.Text(c, tx("只读")).FontSize(11.5).TextColor(pal.subtle).Shrink(0).Tooltip(why)
			}
			s.webEditorButton(c, v, tk, fp)
			if iconButton(c, pal, icClose, tx("关闭预览"), false).Clicked() {
				if st := s.sideOf(v); st != nil && st.front() != nil {
					s.closeFileTab(v, st, st.front().id)
				}
			}
		})

		if !fp.plugin && !fp.starting && officeKind(fp.meta.Kind) {
			s.officeBar(c, pal, v)
		}
		if !fp.plugin && !fp.starting && fp.meta.Kind == filepreview.KindPDF {
			s.pdfFindBar(c, pal, v, fp)
			s.pdfFormBar(c, pal, v, fp)
		}
		if s.extensionPreviewEditor(v, fp) == nil {
			s.blameBar(c, pal, v, fp)
		}
		body := ui.Column(c).Grow(1).MinHeight(0)
		body.Children(func() {
			switch {
			case fp.starting:
				ui.Column(c).Key("preview-starting").Grow(1).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Spinner(c).Size(18, 18)
					ui.Text(c, tx("正在启动预览")).FontSize(13).TextColor(t.TextMuted)
					ui.Text(c, fp.meta.Name).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MaxWidthPercent(80)
				})
			case fp.err != "":
				ui.Column(c).Grow(1).Padding(32, 24).Gap(12).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, icAlert).Size(24, 24).TextColor(t.Danger)
					ui.Text(c, tx("无法加载预览：")+fp.err).FontSize(13).TextColor(t.TextMuted).TextAlign(ui.Center).MaxWidth(360)
					if s.OpenPath != nil && button(c, btnPrimary, tx("用默认程序打开")).Clicked() {
						path := fp.path
						go s.openDefault(path)
					}
				})
			case s.extensionPreviewBody(c, pal, v, fp):
			case view != nil:
				ui.WebView(c, view).Grow(1)
			default:
				ui.Column(c).Grow(1).Padding(32, 24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, icFile).Size(24, 24).TextColor(t.TextMuted)
					heading(c, fp.meta.Name, headingCard)
					ui.Text(c, fp.meta.KindLabel+" · "+rel).FontSize(12.5).TextColor(t.TextMuted).TextAlign(ui.Center).MaxWidth(380)
					if s.OpenPath != nil && button(c, btnGhost, tx("用默认程序打开")).Clicked() {
						path := fp.path
						go s.openDefault(path)
					}
				})
			}
		})
	})
}

// officeBar is the line over an Office file that no plugin edits here: the
// way to Quire, in the plugin market, to install it or to enable it.
func (s *Shell) officeBar(c *ui.Context, pal *palette, v *wsView) {
	t := c.Theme()
	label := tx("用 Quire 插件编辑")
	note := tx("安装 Quire 插件后可以在这里直接编辑这份文档")
	if rec, ok := s.installed("@precinct/quire"); ok && !rec.Incomplete && !quEnabled(rec, v.ws.OwnerName()) {
		label = tx("启用 Quire 插件")
		note = tx("Quire 插件已停用，启用后可以在这里直接编辑这份文档")
	}
	ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(pal.waitFill).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Icon(c, icPuzzle).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, note).FontSize(12).TextColor(t.TextMuted).Grow(1).SingleLine().Ellipsis("…")
		if smallButton(c, btnPrimary, label).Clicked() {
			s.page = pagePlugin + "@precinct/quire"
		}
	})
}

// previewViewsState is the file preview's state kept on Shell.
type previewViewsState struct {
	previewViews map[string]*mygo.WebView
	previewSrvMu sync.Mutex
	previewSrv   *filepreview.Server
	lastDark     bool
	// formatDraft is the formatter's command being typed in the settings.
	formatDraft *string
	// loaded is the address each workspace's preview WebView shows, so a
	// switch of task reloads the shared view with the task's own file.
	loaded map[string]string
}

// quEnabled reports whether an installed plugin is enabled for owner: its
// targets include it, or it is the owner's own plugin.
func quEnabled(rec host.Installed, owner string) bool {
	if rec.Incomplete {
		return false
	}
	for _, t := range rec.Targets {
		if t == owner {
			return true
		}
	}
	return rec.Name == owner
}

// markLoaded notes that the workspace's preview WebView is being pointed at
// url by its caller, so the frame does not load it again. Under mu.
func (s *Shell) markLoaded(ws, url string) {
	if s.loaded == nil {
		s.loaded = map[string]string{}
	}
	s.loaded[ws] = url
}

// previewLoad points the workspace's preview WebView at url, once. UI
// thread only: a page's methods wait for it, so another goroutine holding
// mu would deadlock with the frame.
func (s *Shell) previewLoad(ws, url string) {
	if s.loaded == nil {
		s.loaded = map[string]string{}
	}
	if s.loaded[ws] == url {
		return
	}
	if view := s.previewViews[ws]; view != nil && url != "" {
		_ = view.Page().LoadURL(url)
	}
	s.loaded[ws] = url
}

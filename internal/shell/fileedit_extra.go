package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/lsp"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// navResultsMax is how many places a search of the code lists.
const navResultsMax = 500

// editExtras is what an edit has beside its text: the outline and the
// searches of the code, this file's own layout options, and the Markdown,
// CSV and notebook views.
type editExtras struct {
	// Set from the status bar, over the settings.
	wrapOverridden   bool
	indentOverridden bool

	statusNote string
	statusTime time.Time

	outlineOpen bool
	outlineBusy bool
	outlineAt   uint64 // the version outlineSyms is of, plus one
	outlineSyms []editorx.Symbol
	outlineList ui.ListState

	// What the project's language server adds (fileedit_lsp.go).
	lang            navTarget
	outlineByServer bool
	outlineAsking   bool
	hoverCancel     func()
	hoverMD         *markdown.Options
	overText        bool // the pointer was over the text in the last frame

	nav     navResults
	navList ui.ListState

	formatting bool

	mdSplit bool
	mdView  *mdPreview
	mdLive  *mdLive

	csvEdit *csvEditState
	nbEdit  *notebookEditState

	editPlus
}

// navResults is a search for a name in the workspace.
type navResults struct {
	open  bool
	busy  bool
	title string
	note  string
	// install is the command that gets the server a search would rather
	// have asked.
	install string
	items   []navResultItem
	cancel  func()
}

type navResultItem struct {
	File    string
	Line    int
	Col     int
	Label   string
	Preview string
}

func (s *Shell) initEditExtras(v *wsView, fp *filePreviewState, e *fileEdit, l editLoad) {
	e.buf.SetLineEnding(editorx.ResolveLineEnding(l.text, s.ownSettings().Editor.EffectiveEndOfLine(), runtime.GOOS == "windows"))
	e.savedEOL = e.buf.LineEnding()
	s.applyEditorPrefs(e)

	e.st.RenderFindBar = func(c *ui.Context, bar ui.Element, f *editor.FindBar) {
		renderEditorFindBar(c, s.palFor(c), bar, f, e.tight || e.outlineOpen || e.mdSplit)
	}
	e.st.RenderGoToLine = func(c *ui.Context, bar ui.Element, g *editor.GoToLineBar) {
		renderEditorGoToLine(c, s.palFor(c), bar, g)
	}
	e.st.OnDefinition = func(offset int) { s.lookUp(v, fp, offset, false) }
	e.st.OnHover = func(r editor.HoverRequest) { s.navHover(fp, e, r) }
	s.findNav(v, fp, e)
	e.st.ContextMenu = func(m *ui.Menu) {
		m.Separator()
		if m.Item(tx("跳到定义")).Chosen() {
			s.lookUp(v, fp, e.st.Cursor(), false)
		}
		if m.Item(tx("查找引用")).Chosen() {
			s.lookUp(v, fp, e.st.Cursor(), true)
		}
		if e.lang.ready() && m.Item(tx("查看说明")).Chosen() {
			e.st.Run(editor.ShowHover)
		}
		if m.Item(tx("转到行…")).Chosen() {
			e.st.Run(editor.GoToLine)
		}
		if m.Item(tx("格式化文档")).Chosen() {
			s.formatEdit(v, fp)
		}
	}
	// After ⌘K the editor waits for the key of a chord (⌘K ⌘1 folds),
	// which is not a heading's.
	afterK := false
	e.st.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputKeyDown {
			return false
		}
		chord := afterK
		afterK = ev.Mods == ui.Cmd && ev.Key == ui.KeyK
		switch {
		case ev.Mods == ui.Shift|ui.Alt && ev.Key == ui.KeyF:
			s.formatEdit(v, fp)
		case ev.Mods == ui.Cmd|ui.Shift && ev.Key == ui.KeyO:
			e.outlineOpen = !e.outlineOpen
		case ev.Mods == ui.Shift && ev.Key == ui.KeyF12:
			s.lookUp(v, fp, e.st.Cursor(), true)
		case fp.meta.Kind == filepreview.KindMarkdown && !chord:
			return markdownKey(e.buf, e.st, ev)
		default:
			return false
		}
		return true
	}

	switch fp.meta.Kind {
	case filepreview.KindMarkdown:
		e.mdSplit = s.ownSettings().Editor.MarkdownSplit
		e.mdLive = &mdLive{on: s.ownSettings().Editor.MarkdownLive}
	case filepreview.KindCSV:
		e.csvEdit = newCSVEdit(fp.path, e.buf)
	case filepreview.KindNotebook:
		e.nbEdit = newNotebookEdit(l.nb, l.err, e.buf)
	}
	s.initEditPlus(v, fp, e)
}

func (s *Shell) palFor(c *ui.Context) *palette {
	ap, _ := s.extensionAppearance()
	return &lookFor(ap, c.Theme().Dark).pal
}

func (e *fileEdit) setStatus(msg string) {
	e.statusNote, e.statusTime = msg, time.Now()
}

// formatEdit formats the text with the local tool for its kind.
func (s *Shell) formatEdit(v *wsView, fp *filePreviewState) {
	e := fp.edit
	if e == nil || e.formatting {
		return
	}
	e.formatting = true
	at := e.buf.Version()
	req := editorx.FormatRequest{File: fp.path, Root: e.root, Text: e.buf.String(), Command: s.ownSettings().ProjectEditor(v.ws.ID).FormatCommand}
	var out editorx.FormatResult
	var err error
	s.aside(func() {
		ctx, cancel := context.WithTimeout(context.Background(), formatTimeout)
		defer cancel()
		out, err = editorx.Format(ctx, req)
	}, func() {
		e.formatting = false
		switch {
		case err != nil:
			e.setStatus(tx("没有格式化：") + editorx.FirstLine(err.Error()))
		case out.Tool == "":
			e.setStatus(tx("本机没有能格式化这类文件的工具"))
		case e.buf.Version() != at:
			e.setStatus(tx("格式化时内容有改动，没有套用，请再试一次"))
		case out.Text == req.Text:
			e.setStatus(fmt.Sprintf(tx("格式已经整齐（%s）"), out.Tool))
		default:
			applyText(e.buf, out.Text)
			e.setStatus(fmt.Sprintf(tx("已用 %s 格式化"), out.Tool))
		}
	})
}

// lookUp searches for the name at offset: where it is defined, or all its
// uses. The project's language server is asked first, the workspace's files
// are read for the name when it cannot tell.
func (s *Shell) lookUp(v *wsView, fp *filePreviewState, offset int, uses bool) {
	e := fp.edit
	if e == nil {
		return
	}
	text := e.buf.String()
	word, _, _ := editorx.WordAt(text, offset)
	if word == "" {
		e.setStatus(tx("先把光标放在一个名字上"))
		return
	}
	if e.nav.cancel != nil {
		e.nav.cancel()
	}
	kind := tx("定义")
	if uses {
		kind = tx("引用")
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.nav = navResults{open: true, busy: true, title: fmt.Sprintf(tx("%s：%s"), kind, word), cancel: cancel}
	search := navSearch{
		look: s.navLook(v, e, fp.path), servers: s.languageServers(), docs: s.navDocs(fp.path, e),
		text: text, offset: offset, word: word, uses: uses,
	}
	var found navFound
	s.aside(func() { found = search.run(ctx) }, func() {
		stopped := ctx.Err() != nil
		cancel()
		if stopped || e.closed {
			return
		}
		n := &e.nav
		n.busy, n.cancel = false, nil
		e.lang = found.target
		s.askServer(e, found.target, func() {
			if s.previewOf(v) == fp && !e.closed && e.buf.Version() == search.docs[0].Version {
				s.lookUp(v, fp, offset, uses)
			}
		})
		if !uses && found.byServer && len(found.References) == 1 {
			if d := found.References[0]; s.previewOf(v) == fp {
				n.open = false
				s.navOpen(v, e, d.File, d.Line, d.Col)
				return
			}
		}
		if !uses && len(found.Symbols) == 1 {
			// Only where the user still is: a search can take a while.
			if d := found.Symbols[0]; s.previewOf(v) == fp {
				n.open = false
				s.openEditAt(v, d.File, d.Line, d.Col)
				return
			}
		}
		for _, d := range found.Symbols {
			label := tx(d.KindLabel()) + " " + d.Name
			if d.Detail != "" {
				label += "（" + d.Detail + "）"
			}
			n.items = append(n.items, navResultItem{d.File, d.Line, d.Col, label, fmt.Sprintf("%s:%d", relDisplay(e.root, d.File), d.Line)})
		}
		for _, r := range found.References {
			n.items = append(n.items, navResultItem{r.File, r.Line, r.Col, fmt.Sprintf("%s:%d", relDisplay(e.root, r.File), r.Line), r.Preview})
		}
		n.title = fmt.Sprintf(tx("%s：%s（%d）"), kind, word, len(n.items))
		if len(n.items) == 0 {
			n.note = fmt.Sprintf(tx("没有找到「%s」的%s"), word, kind)
		}
		if found.Partial {
			if n.note == "" {
				n.note = tx("文件或结果太多")
			}
			n.note += tx("，只查了一部分")
		}
		st, _ := s.languageServers().State(found.target.Target)
		if why := found.byName(st == lsp.Indexing); why != "" && len(n.items) > 0 {
			if n.note != "" {
				why += "；" + n.note
			}
			n.note = why
		}
		if found.target.Server != nil && found.target.Bin == "" {
			n.install = found.target.Server.Install()
		}
	})
}

// openEditAt opens path in the editor with the caret at line and col, both
// from 1. A file being edited keeps its changes; one that cannot be edited
// opens in the preview.
func (s *Shell) openEditAt(v *wsView, path string, line, col int) {
	path = filepath.Clean(path)
	pos := editor.Pos{Line: max(0, line-1), Col: max(0, col-1)}
	st := s.sideOf(v)
	if st.keepEdit(path) {
		e := st.preview(fileTabID(path)).edit
		e.st.GoTo(pos)
		e.autofocus = true
		return
	}
	var meta filepreview.FileMeta
	s.aside(func() { meta = filepreview.Inspect(path) }, func() {
		if s.sideOf(v) != st || st.keepEdit(meta.Path) {
			return // gone elsewhere, or opened meanwhile
		}
		tk := v.tasks[v.current]
		if ok, _ := s.editableFile(v, tk, meta); !ok {
			s.notice = fmt.Sprintf(tx("这个文件不能编辑，内容在第 %d 行"), line)
			s.openPathAt(v.ws.ID, path, line)
			return
		}
		tab := sideTab{kind: tabFile, id: fileTabID(meta.Path), path: meta.Path}
		st.tab(tab)
		st.ensurePreviews()
		fp := st.previews[tab.id]
		if fp == nil {
			fp = &filePreviewState{path: meta.Path, meta: meta, dark: !s.lastDark, blame: s.blameByDefault(meta.Kind)}
			st.previews[tab.id] = fp
		}
		s.beginEditAt(v, tk, fp, &pos)
	})
}

// editorToolsRow renders compact editor action buttons (find/replace, goto
// line, outline, definition, references, format) for code/text/Markdown modes.
func (s *Shell) editorToolsRow(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	ui.Row(c).Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		if e.tight {
			s.editorToolsMenus(c, v, fp, e)
			return
		}
		if smallButton(c, btnGhost, tx("查找")).Tooltip(withKey(tx("查找"), "F")).Clicked() {
			e.st.Run(editor.Find)
		}
		if smallButton(c, btnGhost, tx("替换")).Tooltip(tx("查找并替换")).Clicked() {
			e.st.Run(editor.FindReplace)
		}
		if smallButton(c, btnGhost, tx("转到行")).Tooltip(tx("转到行")).Clicked() {
			e.st.Run(editor.GoToLine)
		}
		outlineLvl := btnGhost
		if e.outlineOpen {
			outlineLvl = btnSecondary
		}
		if smallButton(c, outlineLvl, tx("大纲")).Tooltip(tx("查看当前文件符号与标题大纲")).Clicked() {
			e.outlineOpen = !e.outlineOpen
		}
		if smallButton(c, btnGhost, tx("定义")).Tooltip(tx("跳到光标处名字的定义（F12）")).Clicked() {
			s.lookUp(v, fp, e.st.Cursor(), false)
		}
		if smallButton(c, btnGhost, tx("引用")).Tooltip(tx("查找光标处名字的所有引用（Shift+F12）")).Clicked() {
			s.lookUp(v, fp, e.st.Cursor(), true)
		}
		if smallButton(c, btnGhost, tx("格式化")).Tooltip(tx("使用本机格式化工具整理代码")).Clicked() {
			s.formatEdit(v, fp)
		}
		if fp.meta.Kind == filepreview.KindMarkdown {
			splitLvl := btnGhost
			if e.mdSplit {
				splitLvl = btnSecondary
			}
			if smallButton(c, splitLvl, tx("并排预览")).Tooltip(tx("左右并排实时预览 Markdown")).Clicked() {
				e.mdSplit, e.autofocus = !e.mdSplit, true
			}
			s.notesButton(c, v, fp, e)
		}
		ui.Spacer(c)
		if smallIconButton(c, pal, icGear, tx("编辑器设置")).Clicked() {
			s.openEditorSettings()
		}
	})
}

// editorToolsMenus is the tools of a narrow panel: what is used most, and
// menus with the rest.
func (s *Shell) editorToolsMenus(c *ui.Context, v *wsView, fp *filePreviewState, e *fileEdit) {
	if smallButton(c, btnGhost, tx("查找")).Tooltip(withKey(tx("查找"), "F")).Clicked() {
		e.st.Run(editor.Find)
	}
	level := btnGhost
	if e.outlineOpen {
		level = btnSecondary
	}
	if smallButton(c, level, tx("大纲")).Clicked() {
		e.outlineOpen = !e.outlineOpen
	}
	if fp.meta.Kind == filepreview.KindMarkdown {
		smallButton(c, btnGhost, tx("格式")).PopoverMenuButton(func(m *ui.Menu) {
			for _, item := range mdToolbarItems {
				if m.Item(item.tooltip).Chosen() {
					applyMarkdownToolbarAction(e, item.action)
				}
			}
		})
	}
	smallButton(c, btnGhost, tx("工具")).PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(tx("查找并替换")).Chosen() {
			e.st.Run(editor.FindReplace)
		}
		if m.Item(tx("转到行…")).Chosen() {
			e.st.Run(editor.GoToLine)
		}
		if m.Item(tx("跳到定义")).Chosen() {
			s.lookUp(v, fp, e.st.Cursor(), false)
		}
		if m.Item(tx("查找引用")).Chosen() {
			s.lookUp(v, fp, e.st.Cursor(), true)
		}
		if m.Item(tx("格式化文档")).Chosen() {
			s.formatEdit(v, fp)
		}
		if e.lang.Server != nil {
			m.Separator()
			s.navMenu(m, v, fp, e)
		}
		m.Separator()
		if fp.meta.Kind == filepreview.KindMarkdown && m.Item(tx("实时预览")).Checked(e.mdSplit).Chosen() {
			e.mdSplit, e.autofocus = !e.mdSplit, true
		}
		s.notesMenu(m, v, fp, e)
		if m.Item(tx("自动换行")).Checked(e.st.SoftWrap).Chosen() {
			e.wrapOverridden, e.autofocus = true, true
			e.st.SoftWrap = !e.st.SoftWrap
		}
		if m.Item(tx("编辑器设置…")).Chosen() {
			s.openEditorSettings()
		}
	})
}

// editorOutlineSidebar renders the file symbol/heading outline panel.
func (s *Shell) editorOutlineSidebar(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	if !e.outlineOpen {
		return
	}
	s.readOutline(fp, e)
	t := c.Theme()
	side := ui.Column(c).Key("editor-outline").Shrink(0).MinHeight(0).Background(pal.card).BorderColor(pal.hairline)
	if e.tight {
		side.Height(160).BorderWidth(1, 0, 0, 0)
	} else {
		side.Width(220).BorderWidth(0, 0, 0, 1)
	}
	side.Children(func() {
		ui.Row(c).Padding(8, 12).Gap(4).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, fmt.Sprintf(tx("大纲（%d）"), len(e.outlineSyms))).FontSize(12).FontWeight(600).Grow(1).MinWidth(0)
			if smallIconButton(c, pal, icClose, tx("关闭大纲")).Clicked() {
				e.outlineOpen = false
			}
		})
		if len(e.outlineSyms) == 0 {
			ui.Text(c, tx("当前文件没有可识别的符号")).FontSize(12).TextColor(t.TextMuted).Padding(12)
			return
		}
		ui.List(c, &e.outlineList, len(e.outlineSyms), func(i int) {
			sym := e.outlineSyms[i]
			indent := float32(min(max(sym.Level-1, 0), 4) * 8)
			row := ui.Row(c).Padding(4, 8, 4, 8+indent).Gap(4).AlignItems(ui.Center).
				Radius(radM).Cursor(ui.CursorPointer).Focusable()
			if row.Hovered() {
				row.Background(pal.hover)
			}
			row.Children(func() {
				ui.Text(c, tx(sym.KindLabel())).FontSize(10.5).TextColor(pal.subtle).Shrink(0)
				label := sym.Name
				if sym.Detail != "" {
					label = sym.Detail + "." + sym.Name
				}
				ui.Text(c, label).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				ui.Text(c, fmt.Sprintf("%d", sym.Line)).FontSize(11).TextColor(pal.subtle).Shrink(0)
			})
			if row.Clicked() {
				s.openEditAt(v, fp.path, sym.Line, sym.Col)
			}
		}).Grow(1).MinHeight(0).Padding(4)
	})
}

// editorNavResultsPanel lists what a search of the code found, under the
// editor.
func (s *Shell) editorNavResultsPanel(c *ui.Context, pal *palette, v *wsView, e *fileEdit) {
	n := &e.nav
	if !n.open {
		return
	}
	t := c.Theme()
	ui.Column(c).Key("editor-nav-results").Height(180).Shrink(0).
		Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(4, 12).Gap(8).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, n.title).FontSize(12).FontWeight(600).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if n.busy {
				ui.Spinner(c).Size(12, 12)
			}
			if smallIconButton(c, pal, icClose, tx("关闭结果")).Clicked() {
				if n.cancel != nil {
					n.cancel()
				}
				e.nav = navResults{}
			}
		})
		if n.note != "" {
			ui.Text(c, n.note).FontSize(12).TextColor(t.TextMuted).Padding(4, 12)
		}
		if n.install != "" {
			ui.Row(c).Padding(0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx("在终端安装：")).FontSize(12).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, n.install).FontSize(12).Font(pal.mono).Selectable().SingleLine().Ellipsis("…").MinWidth(0)
				if smallButton(c, btnGhost, tx("复制命令")).Clicked() {
					s.copyText(n.install)
				}
			})
		}
		ui.List(c, &e.navList, len(n.items), func(i int) {
			item := n.items[i]
			row := ui.Row(c).Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(radM).Cursor(ui.CursorPointer).Focusable()
			if row.Hovered() {
				row.Background(pal.hover)
			}
			row.Children(func() {
				ui.Text(c, item.Label).FontSize(12).FontWeight(600).TextColor(pal.link).Shrink(0)
				ui.Text(c, item.Preview).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
			if row.Clicked() {
				s.navOpen(v, e, item.File, item.Line, item.Col)
			}
		}).Grow(1).MinHeight(0).Padding(4, 8)
	})
}

// editorStatusBar renders the bottom status strip with cursor position,
// indentation, line ending, word wrap toggles, and auto-save status.
func (s *Shell) editorStatusBar(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	t := c.Theme()
	pos := e.st.CursorPos()
	eolLabel := "LF"
	if e.buf.LineEnding() == "\r\n" {
		eolLabel = "CRLF"
	}
	wrapLabel := tx("不换行")
	if e.st.SoftWrap {
		wrapLabel = tx("自动换行")
	}

	if e.tight && s.hasEditNote(e) {
		ui.Row(c).Height(28).Shrink(0).Padding(0, 12).AlignItems(ui.Center).
			Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() { s.editNote(c, pal, e) })
	}
	ui.Row(c).Key("editor-status-bar").Height(28).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		// Cursor position button -> Go to line.
		posBtn := ui.Row(c).Key("status-pos").AlignSelf(ui.Stretch).AlignItems(ui.Center).Padding(0, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().Tooltip(tx("点击转到指定行"))
		if posBtn.Hovered() {
			posBtn.Background(pal.hover)
		}
		posBtn.Children(func() {
			ui.Text(c, fmt.Sprintf(tx("行 %d, 列 %d"), pos.Line+1, pos.Col+1)).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
		})
		if posBtn.Clicked() {
			e.st.Run(editor.GoToLine)
		}

		// Indentation toggle.
		indBtn := ui.Row(c).Key("status-indent").AlignSelf(ui.Stretch).AlignItems(ui.Center).Padding(0, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().Tooltip(tx("点击切换缩进（空格 / 制表符）"))
		if indBtn.Hovered() {
			indBtn.Background(pal.hover)
		}
		indBtn.Children(func() {
			ui.Text(c, editorIndentLabel(e.st)).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
		})
		if indBtn.Clicked() {
			e.indentOverridden = true
			if e.st.Indent == editor.IndentTabs {
				e.st.Indent = editor.IndentSpaces
				if e.st.TabSize == 0 {
					e.st.TabSize = 2
				}
			} else if e.st.Indent == editor.IndentSpaces && e.st.TabSize == 2 {
				e.st.TabSize = 4
			} else {
				e.st.Indent = editor.IndentTabs
				e.st.TabSize = 4
			}
		}

		// Line ending toggle.
		eolBtn := ui.Row(c).Key("status-eol").AlignSelf(ui.Stretch).AlignItems(ui.Center).Padding(0, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().Tooltip(tx("点击切换行尾符（LF / CRLF）"))
		if eolBtn.Hovered() {
			eolBtn.Background(pal.hover)
		}
		eolBtn.Children(func() {
			ui.Text(c, eolLabel).FontSize(11.5).TextColor(t.TextMuted)
		})
		if eolBtn.Clicked() {
			if e.buf.LineEnding() == "\r\n" {
				e.buf.SetLineEnding("\n")
			} else {
				e.buf.SetLineEnding("\r\n")
			}
		}

		if e.tight {
			return
		}
		// Soft wrap toggle.
		wrapBtn := ui.Row(c).Key("status-wrap").AlignSelf(ui.Stretch).AlignItems(ui.Center).Padding(0, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().Tooltip(tx("点击切换自动换行"))
		if wrapBtn.Hovered() {
			wrapBtn.Background(pal.hover)
		}
		wrapBtn.Children(func() {
			ui.Text(c, wrapLabel).FontSize(11.5).TextColor(t.TextMuted)
		})
		if wrapBtn.Clicked() {
			e.wrapOverridden, e.autofocus = true, true
			e.st.SoftWrap = !e.st.SoftWrap
		}
		s.navStatus(c, pal, v, fp, e)

		ui.Spacer(c)

		s.editNote(c, pal, e)
	})
}

func (s *Shell) hasEditNote(e *fileEdit) bool {
	return e.saving || s.ownSettings().Editor.AutoSave || e.statusNote != "" && time.Since(e.statusTime) < editNoteFor
}

// editNoteFor is how long what was just done stays said.
const editNoteFor = 6 * time.Second

// editNote is the end of an edit's bottom bar: what was just done, or that
// 自动保存 is on.
func (s *Shell) editNote(c *ui.Context, pal *palette, e *fileEdit) {
	switch {
	case e.saving:
		ui.Text(c, tx("正在保存…")).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
	case s.ownSettings().Editor.AutoSave && e.conflict:
		ui.Text(c, tx("自动保存已暂停")).FontSize(11.5).TextColor(pal.waiting).Shrink(0)
	case e.statusNote != "" && time.Since(e.statusTime) < editNoteFor:
		ui.Text(c, e.statusNote).FontSize(11.5).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(e.statusNote)
	case s.ownSettings().Editor.AutoSave:
		ui.Text(c, tx("自动保存已开")).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
	}
}

// renderEditorFindBar builds a Chinese find-and-replace toolbar styled with
// Alcove's palette.
func renderEditorFindBar(c *ui.Context, pal *palette, bar ui.Element, f *editor.FindBar, tight bool) {
	t := c.Theme()
	// Short lines rather than a long one: the column is narrow, and tight with
	// the outline or the preview beside the text.
	field := float32(160)
	if tight {
		field = 88
	}
	floatSurface(c, pal, bar).Padding(8).Gap(4).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			f.QueryInput(
				textField(c, pal, f.Query(), btnS, true).Width(field).Placeholder(tx("查找…")).Label(tx("查找")),
			)
			count, cur := f.Matches()
			status, col := "", t.TextMuted
			switch {
			case *f.Query() == "":
			case f.Err() != nil:
				status, col = tx("正则无效"), t.Danger
			case count == 0:
				status = tx("无结果")
			default:
				status = fmt.Sprintf("%d/%d", cur+1, count)
			}
			ui.Text(c, status).FontSize(11.5).TextColor(col).Grow(1).MinWidth(56).Padding(0, 4)
			if smallIconButton(c, pal, icClose, tx("关闭查找")).Clicked() {
				f.Close()
			}
		})
		option := func(on *bool, label, tip string) {
			level := btnGhost
			if *on {
				level = btnSecondary
			}
			if smallButton(c, level, label).Tooltip(tip).Clicked() {
				*on = !*on
			}
		}
		move := func() {
			if smallButton(c, btnGhost, tx("上一个")).Clicked() {
				f.Previous()
			}
			if smallButton(c, btnGhost, tx("下一个")).Clicked() {
				f.Next()
			}
		}
		if tight {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(move)
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if !tight {
				move()
				ui.Spacer(c)
			}
			option(f.CaseSensitive(), "Aa", tx("区分大小写"))
			option(f.WholeWord(), tx("全词"), tx("全词匹配"))
			option(f.Regexp(), tx("正则"), tx("使用正则表达式"))
		})
		if !f.CanReplace() {
			return
		}
		if !f.Replacing() {
			if smallButton(c, btnGhost, tx("替换为…")).Clicked() {
				f.SetReplacing(true)
			}
			return
		}
		with := func() {
			f.ReplacementInput(
				textField(c, pal, f.Replacement(), btnS, true).Width(128).Placeholder(tx("替换为…")),
			)
		}
		if tight {
			with()
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if !tight {
				with()
			}
			if smallButton(c, btnSecondary, tx("替换")).Tooltip(tx("替换这一处")).Clicked() {
				f.Replace()
			}
			if smallButton(c, btnSecondary, tx("全部替换")).Clicked() {
				f.ReplaceAll()
			}
		})
	})
}

// renderEditorGoToLine builds a Chinese go-to-line bar styled with Alcove's palette.
func renderEditorGoToLine(c *ui.Context, pal *palette, bar ui.Element, g *editor.GoToLineBar) {
	t := c.Theme()
	floatSurface(c, pal, bar).Padding(8).Gap(4).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			g.Input(
				textField(c, pal, g.Text(), btnS, true).Width(64).Placeholder(fmt.Sprintf("1–%d", g.LineCount())),
			)
			if smallButton(c, btnPrimary, tx("跳转")).Clicked() {
				g.Go()
			}
			if smallIconButton(c, pal, icClose, tx("关闭转到行")).Clicked() {
				g.Close()
			}
		})
		if *g.Text() == "" {
			ui.Text(c, tx("行号，或 行:列")).FontSize(11.5).TextColor(t.TextMuted)
		}
		if pos, ok := g.Target(); ok {
			ui.Text(c, fmt.Sprintf(tx("将跳到第 %d 行第 %d 列"), pos.Line+1, pos.Col+1)).FontSize(11.5).TextColor(t.TextMuted)
		}
	})
}

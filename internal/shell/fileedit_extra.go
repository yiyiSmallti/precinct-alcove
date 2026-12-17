package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// editExtras holds additional editor features attached to fileEdit:
// auto-save, format-on-save, outline/definition/references navigation,
// per-file indentation/wrap overrides, Markdown split preview, CSV table mode,
// and Jupyter notebook editing/execution.
type editExtras struct {
	// Per-file overrides toggled from the status bar.
	wrapOverridden   bool
	indentOverridden bool

	// Auto-save tracking.
	autoSaveTimer   *time.Timer
	autoSaveVersion uint64
	statusNote      string
	statusTime      time.Time

	// Outline panel state.
	outlineOpen    bool
	outlineVersion uint64
	outlineSyms    []editorx.Symbol

	// Definition / Reference search results panel.
	navTitle  string
	navOpen   bool
	navItems  []navResultItem
	navStatus string

	// Markdown split preview toggle.
	mdSplit bool

	// CSV table editor state (allocated for KindCSV).
	csvEdit *csvEditState

	// Jupyter notebook editor state (allocated for KindNotebook).
	nbEdit *notebookEditState
}

type navResultItem struct {
	File    string
	Line    int
	Col     int
	Label   string
	Preview string
}

// initEditExtras configures all enhanced editor hooks on a newly created fileEdit.
func (s *Shell) initEditExtras(v *wsView, fp *filePreviewState, e *fileEdit, rawData string) {
	// Apply EndOfLine preference when file has no line breaks yet.
	eol := editorx.ResolveLineEnding(rawData, s.settings.Editor.EffectiveEndOfLine(), runtime.GOOS == "windows")
	e.buf.SetLineEnding(eol)

	s.applyEditorPrefs(e)

	e.st.RenderFindBar = func(c *ui.Context, bar ui.Element, f *editor.FindBar) {
		renderEditorFindBar(c, s.palFor(c), bar, f)
	}
	e.st.RenderGoToLine = func(c *ui.Context, bar ui.Element, g *editor.GoToLineBar) {
		renderEditorGoToLine(c, s.palFor(c), bar, g)
	}
	e.st.OnDefinition = func(offset int) {
		s.gotoDefinitionAt(v, fp, offset)
	}
	e.st.ContextMenu = func(m *ui.Menu) {
		m.Separator()
		if m.Item("跳到定义").Chosen() {
			s.gotoDefinitionAt(v, fp, e.st.Cursor())
		}
		if m.Item("查找引用").Chosen() {
			s.findReferencesAt(v, fp, e.st.Cursor())
		}
		if m.Item("文档大纲").Chosen() {
			e.outlineOpen = !e.outlineOpen
			e.outlineVersion = 0
		}
		if m.Item("转到行…").Chosen() {
			e.st.Run(editor.GoToLine)
		}
		if m.Item("格式化文档").Chosen() {
			s.formatEditBuffer(v, fp, true)
		}
	}

	e.st.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputKeyDown {
			return false
		}
		if ev.Mods == ui.Cmd && ev.Key == ui.KeyS {
			s.saveEditMode(v, false, false)
			return true
		}
		if ev.Mods == ui.Cmd && ev.Key == ui.KeyF {
			e.st.Run(editor.Find)
			return true
		}
		if (ev.Mods == ui.Cmd|ui.Alt && ev.Key == ui.KeyF) || (ev.Mods == ui.Cmd && ev.Key == ui.KeyH) {
			e.st.Run(editor.FindReplace)
			return true
		}
		if ev.Mods == ui.Cmd && ev.Key == ui.KeyG {
			e.st.Run(editor.GoToLine)
			return true
		}
		if ev.Mods == ui.Shift|ui.Alt && ev.Key == ui.KeyF {
			s.formatEditBuffer(v, fp, true)
			return true
		}
		if ev.Mods == ui.Cmd|ui.Shift && ev.Key == ui.KeyO {
			e.outlineOpen = !e.outlineOpen
			e.outlineVersion = 0
			return true
		}
		if ev.Mods == 0 && ev.Key == ui.KeyF12 {
			s.gotoDefinitionAt(v, fp, e.st.Cursor())
			return true
		}
		return false
	}

	if fp.meta.Kind == filepreview.KindMarkdown {
		e.mdSplit = s.settings.Editor.MarkdownSplit
	}
	if fp.meta.Kind == filepreview.KindCSV {
		e.csvEdit = newCSVEditState(fp.path, rawData)
	}
	if fp.meta.Kind == filepreview.KindNotebook {
		e.nbEdit = newNotebookEditState(v.ws.Dir, fp.path, rawData)
	}
}

func (s *Shell) palFor(c *ui.Context) *palette {
	return &lookFor(s.settings.Appearance, c.Theme().Dark).pal
}

// cleanup releases any timers or subprocesses owned by fileEdit.
func (e *fileEdit) cleanup() {
	if e == nil {
		return
	}
	if e.autoSaveTimer != nil {
		e.autoSaveTimer.Stop()
		e.autoSaveTimer = nil
	}
	if e.nbEdit != nil {
		e.nbEdit.close()
	}
}

// stopAutoSave cancels a pending auto-save timer.
func (e *fileEdit) stopAutoSave() {
	if e != nil && e.autoSaveTimer != nil {
		e.autoSaveTimer.Stop()
		e.autoSaveTimer = nil
	}
}

// scheduleAutoSaveIfNeeded arms or resets the debounced auto-save timer when
// auto-save is enabled and the buffer has unsaved edits.
func (s *Shell) scheduleAutoSaveIfNeeded(v *wsView, fp *filePreviewState, e *fileEdit) {
	if e == nil || !s.settings.Editor.AutoSave {
		e.stopAutoSave()
		return
	}
	if !e.buf.Modified() || e.conflict {
		e.stopAutoSave()
		e.autoSaveVersion = e.buf.Version()
		return
	}
	ver := e.buf.Version()
	if e.autoSaveTimer != nil && e.autoSaveVersion == ver {
		return
	}
	e.stopAutoSave()
	e.autoSaveVersion = ver
	delay := s.settings.Editor.EffectiveAutoSaveDelay()
	wsID := v.ws.ID
	path := fp.path
	e.autoSaveTimer = time.AfterFunc(delay, func() {
		s.post(func() {
			curV := s.view(wsID)
			if curV == nil {
				return
			}
			curFP := s.previewOf(curV)
			if curFP == nil || curFP.path != path || curFP.edit != e {
				return
			}
			if !s.settings.Editor.AutoSave || e.conflict || !e.buf.Modified() {
				return
			}
			s.saveEditMode(curV, true, false)
		})
	})
}

// saveEditMode saves the active editor buffer with optional format-on-save and
// final-newline transforms. When autoSave is true, Markdown single-pane edit
// stays open rather than leaving for the rendered preview.
func (s *Shell) saveEditMode(v *wsView, autoSave, overwrite bool) {
	fp := s.previewOf(v)
	if fp == nil || fp.edit == nil {
		return
	}
	e := fp.edit
	e.stopAutoSave()

	// Sync structured editors (CSV / Notebook) into the buffer before saving.
	if e.csvEdit != nil && e.csvEdit.tableMode {
		e.csvEdit.commitActiveCell(e.buf)
	}
	if e.nbEdit != nil && !e.nbEdit.sourceMode {
		e.nbEdit.syncToBuffer(e.buf)
	}

	if !overwrite {
		if st, err := os.Stat(fp.path); err == nil && st.ModTime().After(e.mtime) {
			e.conflict = true
			return
		}
	}

	// Format on save (for text/code/markdown/json files; skip CSV table & Notebook structured JSON).
	if s.settings.Editor.FormatOnSave && fp.meta.Kind != filepreview.KindCSV && fp.meta.Kind != filepreview.KindNotebook {
		s.formatEditBuffer(v, fp, false)
	}

	// Insert final newline if configured.
	if s.settings.Editor.InsertFinalNewline && fp.meta.Kind != filepreview.KindCSV {
		cur := e.buf.String()
		next := editorx.ApplyFinalNewline(cur, "\n")
		if next != cur {
			e.buf.Edit(editor.Edit{Start: len(cur), End: len(cur), Text: next[len(cur):]})
		}
	}

	if err := writeAtomic(fp.path, e.buf); err != nil {
		s.notice = "保存失败：" + describe(err)
		return
	}
	e.buf.MarkSaved()
	e.autoSaveVersion = e.buf.Version()
	if st, err := os.Stat(fp.path); err == nil {
		e.mtime = st.ModTime()
	}
	e.conflict = false
	if autoSave {
		e.setStatus("已自动保存")
	} else {
		e.setStatus("已保存")
	}
	if !autoSave && !e.mdSplit {
		s.afterSaved(v, fp)
	}
}

func (e *fileEdit) setStatus(msg string) {
	e.statusNote = msg
	e.statusTime = time.Now()
}

// formatEditBuffer runs the configured or auto-detected local formatter on the
// buffer, updating the buffer in place while keeping cursor position nearby.
func (s *Shell) formatEditBuffer(v *wsView, fp *filePreviewState, announce bool) {
	if fp == nil || fp.edit == nil {
		return
	}
	e := fp.edit
	src := e.buf.String()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	formatted, tool, changed, err := editorx.FormatCode(ctx, fp.path, v.ws.Dir, src, s.settings.Editor.FormatCommand)
	if err != nil {
		msg := "格式化失败（保留原文）：" + editorx.FormatToolSummary(tool, err)
		e.setStatus(msg)
		if announce {
			s.notice = msg
		}
		return
	}
	if tool == "" {
		if announce {
			e.setStatus("当前文件类型无可用格式化工具")
		}
		return
	}
	if !changed {
		if announce {
			e.setStatus("格式已规范（" + tool + "）")
		}
		return
	}
	pos := e.st.CursorPos()
	e.buf.Edit(editor.Edit{Start: 0, End: e.buf.Len(), Text: formatted})
	if pos.Line >= e.buf.LineCount() {
		pos.Line = max(0, e.buf.LineCount()-1)
	}
	e.st.GoTo(pos)
	e.setStatus("已使用 " + tool + " 格式化")
}

// gotoDefinitionAt looks up symbol definitions at byte offset in fp.edit.buf.
func (s *Shell) gotoDefinitionAt(v *wsView, fp *filePreviewState, offset int) {
	if fp == nil || fp.edit == nil {
		return
	}
	e := fp.edit
	text := e.buf.String()
	word, _, _ := editorx.WordAt(text, offset)
	if word == "" {
		e.setStatus("请将光标放在符号名称上")
		return
	}
	defs := editorx.FindDefinitions(v.ws.Dir, fp.path, text, word)
	if len(defs) == 0 {
		e.navTitle = "定义：" + word
		e.navItems = nil
		e.navStatus = "未找到「" + word + "」的定义"
		e.navOpen = true
		return
	}
	if len(defs) == 1 {
		s.jumpToLocation(v, fp, defs[0].File, defs[0].Line, defs[0].Col)
		e.navOpen = false
		return
	}
	items := make([]navResultItem, 0, len(defs))
	for _, d := range defs {
		rel := relDisplay(v.ws.Dir, d.File)
		label := d.KindLabel() + " " + d.Name
		if d.Detail != "" {
			label += " (" + d.Detail + ")"
		}
		items = append(items, navResultItem{
			File:    d.File,
			Line:    d.Line,
			Col:     d.Col,
			Label:   label,
			Preview: fmt.Sprintf("%s:%d", rel, d.Line),
		})
	}
	e.navTitle = fmt.Sprintf("定义：%s（%d）", word, len(items))
	e.navItems = items
	e.navStatus = ""
	e.navOpen = true
}

// findReferencesAt finds whole-word references to the identifier at offset.
func (s *Shell) findReferencesAt(v *wsView, fp *filePreviewState, offset int) {
	if fp == nil || fp.edit == nil {
		return
	}
	e := fp.edit
	text := e.buf.String()
	word, _, _ := editorx.WordAt(text, offset)
	if word == "" {
		e.setStatus("请将光标放在符号名称上")
		return
	}
	refs := editorx.FindReferences(v.ws.Dir, fp.path, text, word, 200)
	items := make([]navResultItem, 0, len(refs))
	for _, r := range refs {
		rel := relDisplay(v.ws.Dir, r.File)
		items = append(items, navResultItem{
			File:    r.File,
			Line:    r.Line,
			Col:     r.Col,
			Label:   fmt.Sprintf("%s:%d", rel, r.Line),
			Preview: r.Preview,
		})
	}
	e.navTitle = fmt.Sprintf("引用：%s（%d）", word, len(items))
	e.navItems = items
	if len(items) == 0 {
		e.navStatus = "未找到「" + word + "」的引用"
	} else {
		e.navStatus = ""
	}
	e.navOpen = true
}

// jumpToLocation moves the caret to (line, col) in targetPath (opening the
// target file in the editor if it differs from the current file).
func (s *Shell) jumpToLocation(v *wsView, fp *filePreviewState, targetPath string, line, col int) {
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	cleanTarget := filepath.Clean(targetPath)
	if fp != nil && fp.edit != nil && filepath.Clean(fp.path) == cleanTarget {
		p := editor.Pos{Line: line - 1, Col: col - 1}
		fp.edit.st.GoTo(p)
		fp.edit.st.ScrollTo(line - 1)
		fp.edit.autofocus = true
		return
	}
	// Open the target file in the editor directly (honoring unsaved prompt).
	if s.askUnsaved(v, cleanTarget) {
		return
	}
	s.openEditAtLine(v, cleanTarget, line, col)
}

// openEditAtLine opens path directly in edit mode at (line, col).
func (s *Shell) openEditAtLine(v *wsView, path string, line, col int) {
	meta := filepreview.Inspect(path)
	if meta.Err != "" || meta.IsDir {
		return
	}
	tk := v.tasks[v.current]
	if ok, why := s.editableFile(v, tk, meta); !ok {
		if why != "" {
			s.notice = why
		}
		return
	}
	st := s.sideOf(v)
	if st == nil {
		return
	}
	tab := sideTab{kind: tabFile, id: fileTabID(meta.Path), path: meta.Path}
	st.tab(tab)
	st.ensurePreviews()
	fp := &filePreviewState{path: meta.Path, meta: meta, dark: s.lastDark}
	st.previews[tab.id] = fp
	s.beginEdit(v, tk)
	if fp.edit != nil && fp.edit.st != nil {
		p := editor.Pos{Line: max(0, line-1), Col: max(0, col-1)}
		fp.edit.st.GoTo(p)
		fp.edit.st.ScrollTo(max(0, line-1))
	}
}

func relDisplay(wsDir, path string) string {
	if wsDir != "" {
		if r, err := filepath.Rel(wsDir, path); err == nil && !filepath.IsAbs(r) && !strings.HasPrefix(r, "..") {
			return filepath.ToSlash(r)
		}
	}
	return filepath.Base(path)
}

// editorToolsRow renders compact editor action buttons (find/replace, goto
// line, outline, definition, references, format) for code/text/Markdown modes.
func (s *Shell) editorToolsRow(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	ui.Row(c).Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		if smallButton(c, btnGhost, "查找").Tooltip(withKey("查找", "F")).Clicked() {
			e.st.Run(editor.Find)
		}
		if smallButton(c, btnGhost, "替换").Tooltip("查找并替换").Clicked() {
			e.st.Run(editor.FindReplace)
		}
		if smallButton(c, btnGhost, "转到行").Tooltip(withKey("转到行", "G")).Clicked() {
			e.st.Run(editor.GoToLine)
		}
		outlineLvl := btnGhost
		if e.outlineOpen {
			outlineLvl = btnSecondary
		}
		if smallButton(c, outlineLvl, "大纲").Tooltip("查看当前文件符号与标题大纲").Clicked() {
			e.outlineOpen = !e.outlineOpen
			e.outlineVersion = 0
		}
		if smallButton(c, btnGhost, "定义").Tooltip("跳到光标处符号定义（F12）").Clicked() {
			s.gotoDefinitionAt(v, fp, e.st.Cursor())
		}
		if smallButton(c, btnGhost, "引用").Tooltip("查找光标处符号的所有引用").Clicked() {
			s.findReferencesAt(v, fp, e.st.Cursor())
		}
		if smallButton(c, btnGhost, "格式化").Tooltip("使用本机格式化工具整理代码").Clicked() {
			s.formatEditBuffer(v, fp, true)
		}
		if fp.meta.Kind == filepreview.KindMarkdown {
			splitLvl := btnGhost
			if e.mdSplit {
				splitLvl = btnSecondary
			}
			if smallButton(c, splitLvl, "并排预览").Tooltip("左右并排实时预览 Markdown").Clicked() {
				e.mdSplit = !e.mdSplit
			}
		}
		ui.Spacer(c)
		if smallIconButton(c, pal, icGear, "编辑器设置").Clicked() {
			s.openEditorSettings()
		}
	})
}

// editorOutlineSidebar renders the file symbol/heading outline panel.
func (s *Shell) editorOutlineSidebar(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	if !e.outlineOpen {
		return
	}
	ver := e.buf.Version()
	if e.outlineVersion != ver {
		e.outlineSyms = editorx.Outline(fp.path, e.buf.String())
		e.outlineVersion = ver
	}
	t := c.Theme()
	ui.Column(c).Key("editor-outline").Width(220).Shrink(0).MinHeight(0).
		Background(pal.card).BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(8, 12).Gap(4).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, fmt.Sprintf("大纲（%d）", len(e.outlineSyms))).FontSize(12).FontWeight(600).Grow(1).MinWidth(0)
			if smallIconButton(c, pal, icClose, "关闭大纲").Clicked() {
				e.outlineOpen = false
			}
		})
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(4).Gap(2).Children(func() {
				if len(e.outlineSyms) == 0 {
					ui.Text(c, "当前文件没有可识别的符号").FontSize(12).TextColor(t.TextMuted).Padding(8)
					return
				}
				for i, sym := range e.outlineSyms {
					key := fmt.Sprintf("outline:%d:%d", sym.Line, i)
					indent := float32(min(max(sym.Level-1, 0), 4) * 8)
					row := ui.Row(c).Key(key).Padding(4, 8, 4, 8+indent).Gap(4).AlignItems(ui.Center).
						Radius(radM).Cursor(ui.CursorPointer).Focusable()
					if row.Hovered() {
						row.Background(pal.hover)
					}
					row.Children(func() {
						ui.Text(c, sym.KindLabel()).FontSize(10.5).TextColor(pal.subtle).Shrink(0)
						label := sym.Name
						if sym.Detail != "" {
							label = sym.Detail + "." + sym.Name
						}
						ui.Text(c, label).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						ui.Text(c, fmt.Sprintf("%d", sym.Line)).FontSize(11).TextColor(pal.subtle).Shrink(0)
					})
					if row.Clicked() {
						s.jumpToLocation(v, fp, sym.File, sym.Line, sym.Col)
					}
				}
			})
		})
	})
}

// editorNavResultsPanel renders definition or reference lookup results at the
// bottom of the editor pane.
func (s *Shell) editorNavResultsPanel(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	if !e.navOpen {
		return
	}
	t := c.Theme()
	ui.Column(c).Key("editor-nav-results").Height(180).Shrink(0).
		Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(4, 12).Gap(8).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, e.navTitle).FontSize(12).FontWeight(600).Grow(1).SingleLine().Ellipsis("…")
			if smallIconButton(c, pal, icClose, "关闭结果").Clicked() {
				e.navOpen = false
			}
		})
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(4, 8).Gap(2).Children(func() {
				if e.navStatus != "" {
					ui.Text(c, e.navStatus).FontSize(12).TextColor(t.TextMuted).Padding(8)
					return
				}
				for i, item := range e.navItems {
					row := ui.Row(c).Key(fmt.Sprintf("nav:%d:%s:%d", i, item.File, item.Line)).
						Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(radM).Cursor(ui.CursorPointer).Focusable()
					if row.Hovered() {
						row.Background(pal.hover)
					}
					row.Children(func() {
						ui.Text(c, item.Label).FontSize(12).FontWeight(600).TextColor(pal.link).Shrink(0)
						ui.Text(c, item.Preview).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					if row.Clicked() {
						s.jumpToLocation(v, fp, item.File, item.Line, item.Col)
					}
				}
			})
		})
	})
}

// editorStatusBar renders the bottom status strip with cursor position,
// indentation, line ending, word wrap toggles, and auto-save status.
func (s *Shell) editorStatusBar(c *ui.Context, pal *palette, e *fileEdit) {
	t := c.Theme()
	pos := e.st.CursorPos()
	eolLabel := "LF"
	if e.buf.LineEnding() == "\r\n" {
		eolLabel = "CRLF"
	}
	wrapLabel := "不换行"
	if e.st.SoftWrap {
		wrapLabel = "自动换行"
	}

	ui.Row(c).Key("editor-status-bar").Height(28).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		// Cursor position button -> Go to line.
		posBtn := ui.Row(c).Key("status-pos").Padding(2, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().Tooltip("点击转到指定行")
		if posBtn.Hovered() {
			posBtn.Background(pal.hover)
		}
		posBtn.Children(func() {
			ui.Text(c, fmt.Sprintf("行 %d, 列 %d", pos.Line+1, pos.Col+1)).FontSize(11.5).TextColor(t.TextMuted)
		})
		if posBtn.Clicked() {
			e.st.Run(editor.GoToLine)
		}

		// Indentation toggle.
		indBtn := ui.Row(c).Key("status-indent").Padding(2, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().Tooltip("点击切换缩进（空格 / 制表符）")
		if indBtn.Hovered() {
			indBtn.Background(pal.hover)
		}
		indBtn.Children(func() {
			ui.Text(c, editorIndentLabel(e.st)).FontSize(11.5).TextColor(t.TextMuted)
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
		eolBtn := ui.Row(c).Key("status-eol").Padding(2, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().Tooltip("点击切换行尾符（LF / CRLF）")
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

		// Soft wrap toggle.
		wrapBtn := ui.Row(c).Key("status-wrap").Padding(2, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().Tooltip("点击切换自动换行")
		if wrapBtn.Hovered() {
			wrapBtn.Background(pal.hover)
		}
		wrapBtn.Children(func() {
			ui.Text(c, wrapLabel).FontSize(11.5).TextColor(t.TextMuted)
		})
		if wrapBtn.Clicked() {
			e.wrapOverridden = true
			e.st.SoftWrap = !e.st.SoftWrap
		}

		ui.Spacer(c)

		if e.statusNote != "" && time.Since(e.statusTime) < 6*time.Second {
			ui.Text(c, e.statusNote).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		} else if s.settings.Editor.AutoSave {
			ui.Text(c, "自动保存已开").FontSize(11.5).TextColor(pal.subtle).Shrink(0)
		}
	})
}

// renderEditorFindBar builds a Chinese find-and-replace toolbar styled with
// Alcove's palette.
func renderEditorFindBar(c *ui.Context, pal *palette, bar ui.Element, f *editor.FindBar) {
	t := c.Theme()
	floatSurface(c, pal, bar).Padding(8).Gap(4).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			f.QueryInput(
				textField(c, pal, f.Query(), btnS, true).Width(180).Placeholder("查找…"),
			)
			count, cur := f.Matches()
			status := ""
			if *f.Query() != "" {
				if f.Err() != nil {
					status = "正则无效"
				} else if count == 0 {
					status = "无结果"
				} else {
					status = fmt.Sprintf("%d/%d", cur, count)
				}
			}
			if status != "" {
				col := t.TextMuted
				if f.Err() != nil {
					col = t.Danger
				}
				ui.Text(c, status).FontSize(11.5).TextColor(col).Shrink(0)
			}
			caseLvl := btnGhost
			if *f.CaseSensitive() {
				caseLvl = btnSecondary
			}
			if smallButton(c, caseLvl, "Aa").Tooltip("区分大小写").Clicked() {
				*f.CaseSensitive() = !*f.CaseSensitive()
			}
			wordLvl := btnGhost
			if *f.WholeWord() {
				wordLvl = btnSecondary
			}
			if smallButton(c, wordLvl, "全词").Tooltip("全词匹配").Clicked() {
				*f.WholeWord() = !*f.WholeWord()
			}
			reLvl := btnGhost
			if *f.Regexp() {
				reLvl = btnSecondary
			}
			if smallButton(c, reLvl, "正则").Tooltip("使用正则表达式").Clicked() {
				*f.Regexp() = !*f.Regexp()
			}
			if smallButton(c, btnGhost, "上一个").Clicked() {
				f.Previous()
			}
			if smallButton(c, btnGhost, "下一个").Clicked() {
				f.Next()
			}
			if f.CanReplace() {
				repLvl := btnGhost
				if f.Replacing() {
					repLvl = btnSecondary
				}
				if smallButton(c, repLvl, "替换").Clicked() {
					f.SetReplacing(!f.Replacing())
				}
			}
			if smallIconButton(c, pal, icClose, "关闭查找").Clicked() {
				f.Close()
			}
		})
		if f.Replacing() && f.CanReplace() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				f.ReplacementInput(
					textField(c, pal, f.Replacement(), btnS, true).Width(180).Placeholder("替换为…"),
				)
				if smallButton(c, btnSecondary, "替换").Clicked() {
					f.Replace()
				}
				if smallButton(c, btnSecondary, "全部替换").Clicked() {
					f.ReplaceAll()
				}
			})
		}
	})
}

// renderEditorGoToLine builds a Chinese go-to-line bar styled with Alcove's palette.
func renderEditorGoToLine(c *ui.Context, pal *palette, bar ui.Element, g *editor.GoToLineBar) {
	t := c.Theme()
	floatSurface(c, pal, bar).Padding(8).Gap(4).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "转到行").FontSize(12).FontWeight(600).Shrink(0)
			g.Input(
				textField(c, pal, g.Text(), btnS, true).Width(140).Placeholder(fmt.Sprintf("1–%d（可写 行:列）", g.LineCount())),
			)
			if smallButton(c, btnPrimary, "跳转").Clicked() {
				g.Go()
			}
			if smallIconButton(c, pal, icClose, "关闭").Clicked() {
				g.Close()
			}
		})
		if pos, ok := g.Target(); ok {
			ui.Text(c, fmt.Sprintf("将跳到第 %d 行第 %d 列", pos.Line+1, pos.Col+1)).FontSize(11.5).TextColor(t.TextMuted)
		}
	})
}

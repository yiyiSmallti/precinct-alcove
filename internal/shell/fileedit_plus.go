package shell

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// editPlus is what the text editor has on top of the text: the small view of
// the whole file, spelling, a JSON file's schema and the notes on Markdown.
type editPlus struct {
	mini   miniMap
	spell  editSpell
	schema editSchema
	notes  editNotes
}

// editorPlusRows are the settings of these, as the search of the settings
// finds them.
func editorPlusRows() []struct{ label, words string } {
	return []struct{ label, words string }{
		{tx("代码缩略图"), "编辑器 缩略图 小地图 minimap"},
		{tx("拼写检查"), "编辑器 聊天 拼写 错词 词典 spell check spelling"},
		{tx("链接预览"), "编辑器 聊天 链接 网页 标题 悬停 link preview hover"},
	}
}

func (s *Shell) editorPlusSettings(c *ui.Context, pal *palette, ed app.EditorSettings) {
	onOff := func(label, hint string, at *bool) {
		prefRow(c, pal, label, hint, func() {
			if toggle(c, at).Label(label).Changed() {
				s.saveEditorSettings(ed)
			}
		})
	}
	onOff(tx("代码缩略图"), tx("在编辑区右侧显示整个文件的缩略图，点击或拖动可以快速跳转"), &ed.Minimap)
	onOff(tx("拼写检查"), tx("标出 Markdown 文件和聊天输入框里拼错的英文单词，使用系统自带的词典"), &ed.SpellCheck)
	onOff(tx("链接预览"), tx("鼠标停在网页链接上时显示它的标题和简介，需要访问那个网页"), &ed.LinkPreviews)
}

// prefsChanged drops what a setting turned off left on the text.
func (p *editPlus) prefsChanged(st *editor.State, ed app.EditorSettings) {
	if !ed.SpellCheck && p.spell.shown {
		p.spell = editSpell{}
		setDiagnosticsOf(st, spellSource(), st.Buffer.Version(), nil)
	}
	if !ed.Minimap {
		p.mini = miniMap{}
	}
}

// initEditPlus adds these to a new edit, after its own menu and keys are set.
func (s *Shell) initEditPlus(v *wsView, fp *filePreviewState, e *fileEdit) {
	if e.st == nil {
		return
	}
	rest := e.st.ContextMenu
	e.st.ContextMenu = func(m *ui.Menu) {
		s.spellMenu(m, e)
		if fp.meta.Kind == filepreview.KindMarkdown {
			s.noteMenu(m, e)
		}
		if rest != nil {
			rest(m)
		}
	}
	s.initSchema(fp, e)
	s.loadNotes(v, fp, e)
}

// editPlusFrame keeps these up with the text, before the editor is built.
func (s *Shell) editPlusFrame(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	s.spellEdit(c, fp, e)
	s.schemaFrame(c, pal, v, fp, e)
	s.notesFrame(c, pal, fp, e)
}

// setDiagnosticsOf replaces the marks source made on the text with ds, found
// in the text at version, and leaves the others'.
func setDiagnosticsOf(st *editor.State, source string, version uint64, ds []editor.Diagnostic) {
	// The others' are where the text is now.
	others := slices.DeleteFunc(slices.Clone(st.Diagnostics()), func(d editor.Diagnostic) bool { return d.Source == source })
	st.SetDiagnostics(version, ds)
	if len(others) > 0 {
		all := append(slices.Clone(st.Diagnostics()), others...)
		st.SetDiagnostics(st.Buffer.Version(), all)
	}
}

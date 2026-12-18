package shell

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

// Markdown 的「所见即所得」：和 Obsidian 的实时预览一样，正在编辑的那一块
// 显示源码，其它块按渲染后的样子显示，点一下哪块就编辑哪块。块是原文里的
// 一段字节（editorx.LiveBlocks），编辑只替换那一段，所以没动过的地方保存时
// 一个字节也不变。任务的勾选框直接点，只改 [ ] 里那一个字符。

// mdLive is a Markdown edit's live view.
type mdLive struct {
	on bool
	// src is the text blocks were cut from, at version at-1 of the edit's
	// buffer; while a block is being edited the others keep their place
	// in it, those after it shifted by what the edit added.
	src       string
	at        uint64
	blocks    []editorx.LiveBlock
	refs      string
	list      ui.ListState
	opts      *markdown.Options
	act       *mdLiveBlock
	focusBody bool
	// hit is set when a link or a check box took a click, which then does
	// not also open the block it is in.
	hit bool
}

// mdLiveBlock is the block being edited, in an editor of its own whose text
// goes into the file's buffer as it changes.
type mdLiveBlock struct {
	idx   int // its index in blocks; len(blocks) for a new one at the end
	start int // where it is in the file's buffer
	n     int // its length there
	n0    int // its length as it was cut
	// lead goes before a new block's text, to keep it apart from the one
	// above; nothing is written while the new block is empty.
	lead   string
	buf    *editor.Buffer
	st     *editor.State
	synced uint64 // buf's version last copied
	mainAt uint64 // the file buffer's version after that copy
	focus  bool
}

func (e *fileEdit) liveOn() bool { return e.mdLive != nil && e.mdLive.on }

// setMarkdownLive switches between the live view and the source.
func (e *fileEdit) setMarkdownLive(on bool) {
	if e.mdLive == nil {
		e.mdLive = &mdLive{}
	}
	e.leaveLive()
	e.mdLive.on, e.mdLive.at = on, 0
	e.autofocus = !on
}

// syncLive copies what was typed in the block being edited into the file's
// buffer. Anything else that changed the buffer (a reload, formatting)
// ends the block's edit, whose text was already copied.
func (e *fileEdit) syncLive() {
	ml := e.mdLive
	if ml == nil || ml.act == nil {
		return
	}
	a := ml.act
	if e.buf.Version() != a.mainAt {
		ml.act, ml.at = nil, 0
		return
	}
	if a.buf.Version() == a.synced {
		return
	}
	want := ""
	if t := a.buf.String(); t != "" {
		want = a.lead + t
	}
	old := e.buf.Slice(a.start, a.start+a.n)
	if from, to, put := editorx.Delta(old, want); from != to || put != "" {
		e.buf.Edit(editor.Edit{Start: a.start + from, End: a.start + to, Text: put})
	}
	a.n, a.synced, a.mainAt = len(want), a.buf.Version(), e.buf.Version()
}

// leaveLive ends the block's edit, what it typed kept.
func (e *fileEdit) leaveLive() {
	if e.mdLive == nil || e.mdLive.act == nil {
		return
	}
	e.syncLive()
	e.mdLive.act, e.mdLive.at = nil, 0
}

// refreshLive cuts the text into blocks again when it changed and no block
// is being edited.
func (e *fileEdit) refreshLive() {
	ml := e.mdLive
	e.syncLive()
	if ml.act != nil || ml.at == e.buf.Version()+1 {
		return
	}
	ml.src = e.buf.String()
	ml.at = e.buf.Version() + 1
	ml.blocks = editorx.LiveBlocks(ml.src)
	ml.refs = editorx.LiveReferences(ml.src)
}

// shift is where block i is in the file's buffer now: those after the block
// being edited moved by what was typed in it.
func (ml *mdLive) shift(i int) int {
	if a := ml.act; a != nil && i > a.idx {
		return a.n - a.n0
	}
	return 0
}

// newBlockLead is what goes before a block added at the end of text.
func newBlockLead(text string) string {
	switch {
	case strings.TrimSpace(text) == "", strings.HasSuffix(text, "\n\n"):
		return ""
	case strings.HasSuffix(text, "\n"):
		return "\n"
	}
	return "\n\n"
}

// posOf is where block i starts in the file's buffer now.
func (ml *mdLive) posOf(i int) int {
	if i >= len(ml.blocks) {
		return -1
	}
	return ml.blocks[i].Start + ml.shift(i)
}

// editLiveBlock starts editing the block at pos in the file's buffer, or a
// new one at the end when pos is negative, the caret at caret within it,
// or at its end when caret is negative. The text is cut again first: what
// was typed in the block edited until now may have made it two blocks, or
// joined it to the next.
func (s *Shell) editLiveBlock(e *fileEdit, pos, caret int) {
	e.leaveLive()
	e.refreshLive()
	ml := e.mdLive
	i := len(ml.blocks)
	if pos >= 0 {
		i = editorx.LiveBlockAt(ml.blocks, pos)
	}
	a := &mdLiveBlock{idx: i, focus: true}
	text := ""
	if i < len(ml.blocks) {
		b := ml.blocks[i]
		a.start, a.n, a.n0 = b.Start, b.End-b.Start, b.End-b.Start
		text = ml.src[b.Start:b.End]
	} else {
		a.start = len(ml.src)
		a.lead = newBlockLead(ml.src)
	}
	a.buf = editor.NewBuffer(text)
	a.buf.SetLanguage(e.buf.Language())
	a.st = &editor.State{Buffer: a.buf, FitContent: true, NoScrollPastEnd: true, SoftWrap: true,
		LineNumbers: editor.LineNumbersOff, NoActiveLine: true, NoFolding: true}
	a.st.RenderFindBar, a.st.RenderGoToLine = e.st.RenderFindBar, e.st.RenderGoToLine
	a.st.OnInput = func(ev ui.InputEvent) bool { return s.liveKey(e, a, ev) }
	if caret < 0 || caret > len(text) {
		caret = len(text)
	}
	a.st.Select(caret, caret)
	a.synced, a.mainAt = a.buf.Version(), e.buf.Version()
	ml.act = a
	ml.list.ScrollIntoView(a.idx)
}

// liveKey moves between blocks at their edges, leaves with Escape, and
// formats with the keys of Markdown editors.
func (s *Shell) liveKey(e *fileEdit, a *mdLiveBlock, ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyDown {
		return false
	}
	ml := e.mdLive
	e.syncLive()
	if ml == nil || ml.act != a {
		return false
	}
	sel := a.st.Selection()
	empty := sel.Start() == sel.End()
	at := a.st.CursorPos()
	last := a.buf.LineCount() - 1
	switch {
	case ev.Mods == 0 && ev.Key == ui.KeyEscape:
		e.leaveLive()
		ml.focusBody = true // ⌘S and ⌘Z still go to the file
		return true
	case ev.Mods == 0 && empty && (ev.Key == ui.KeyUp && at.Line == 0 || ev.Key == ui.KeyLeft && sel.Head == 0):
		if a.idx > 0 {
			s.editLiveBlock(e, ml.posOf(a.idx-1), -1)
			return true
		}
	case ev.Mods == 0 && empty && (ev.Key == ui.KeyDown && at.Line == last || ev.Key == ui.KeyRight && sel.Head == a.buf.Len()):
		if a.idx >= len(ml.blocks) || a.buf.Len() == 0 {
			return false // a new block, or one emptied, has none after it to go to
		}
		s.editLiveBlock(e, ml.posOf(a.idx+1), 0)
		return true
	}
	return markdownKey(a.buf, a.st, ev)
}

// markdownKey formats with ⌘B, ⌘I, ⌥⌘K (a link) and ⌥⌘0–⌥⌘6 (a
// paragraph, headings, as Google Docs): ⌘K, ⌘1 and ⌘2 are the window's.
func markdownKey(buf *editor.Buffer, st *editor.State, ev ui.InputEvent) bool {
	switch {
	case ev.Mods == ui.Cmd && ev.Key == ui.KeyB:
		applyMarkdownTo(buf, st, editorx.MDBold)
	case ev.Mods == ui.Cmd && ev.Key == ui.KeyI:
		applyMarkdownTo(buf, st, editorx.MDItalic)
	case ev.Mods == ui.Cmd|ui.Alt && (ev.Key == ui.KeyK || ev.PhysicalKey == ui.KeyK):
		applyMarkdownTo(buf, st, editorx.MDLink)
	case ev.Mods == ui.Cmd|ui.Alt:
		k := ev.Key
		if k < ui.Key0 || k > ui.Key6 {
			k = ev.PhysicalKey // ⌥ makes another character of a digit
		}
		if k < ui.Key0 || k > ui.Key6 {
			return false
		}
		applyMarkdownTo(buf, st, editorx.HeadingAction(int(k-ui.Key0)))
	default:
		return false
	}
	return true
}

// applyMarkdownTo applies a formatting action to an editor's selection. A
// caret stays where it was in its line, rather than the line being chosen.
func applyMarkdownTo(buf *editor.Buffer, st *editor.State, action editorx.MarkdownAction) {
	sel := st.Selection()
	text := buf.String()
	next, start, end := editorx.ApplyMarkdownFormat(text, sel.Start(), sel.End(), action)
	if sel.Start() == sel.End() && (start != end && isHeading(action) || action == editorx.MDParagraph) {
		// A heading's level: the caret keeps its place in its words.
		lineEnd := len(next)
		if i := strings.IndexByte(next[start:], '\n'); i >= 0 {
			lineEnd = start + i
		}
		p := min(max(sel.Head+len(next)-len(text), start), lineEnd)
		start, end = p, p
	}
	applyText(buf, next)
	st.Select(start, end)
}

func isHeading(a editorx.MarkdownAction) bool {
	for l := 1; l <= 6; l++ {
		if a == editorx.HeadingAction(l) {
			return true
		}
	}
	return false
}

// markdownModeBar switches a Markdown edit between its source and the live
// view.
func (s *Shell) markdownModeBar(c *ui.Context, pal *palette, e *fileEdit) {
	if e.mdLive == nil {
		e.mdLive = &mdLive{}
	}
	ui.Row(c).Key("md-mode-bar").Shrink(0).Padding(4, 12).Gap(8).AlignItems(ui.Center).
		Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		mode := 0
		if e.mdLive.on {
			mode = 1
		}
		if segmentPick(c, pal, "md-mode", tx("Markdown 编辑模式"), &mode, tx("源码"), tx("所见即所得")) {
			e.setMarkdownLive(mode == 1)
		}
		if !e.mdLive.on {
			return
		}
		if e.tight {
			smallButton(c, btnGhost, tx("格式")).PopoverMenuButton(func(m *ui.Menu) {
				for _, item := range mdToolbarItems {
					if m.Item(item.tooltip).Chosen() {
						applyMarkdownToolbarAction(e, item.action)
					}
				}
			})
			return
		}
		ui.Text(c, tx("点一块即可编辑，Esc 收起")).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	})
}

// markdownLiveBody is the live view: the blocks rendered, the one being
// edited as its source.
func (s *Shell) markdownLiveBody(c *ui.Context, pal *palette, fp *filePreviewState, e *fileEdit) {
	ml := e.mdLive
	if e.buf.Len() > maxLiveMarkdown {
		ui.Text(c, tx("文件较大，所见即所得只用于 256 KiB 以内的文件；请用源码模式编辑")).FontSize(12).TextColor(c.Theme().TextMuted).Padding(16, 20)
		return
	}
	e.refreshLive()
	if ml.opts == nil {
		ml.opts = s.markdownOptions(pal, e.root, filepath.Dir(fp.path))
		// A click in a block edits it: its text is not chosen as a
		// preview's is.
		ml.opts.ShareSelection = true
		follow := ml.opts.OnLink
		ml.opts.OnLink = func(u string) {
			ml.hit = true
			follow(u)
		}
	}
	ml.opts.Theme = &markdown.Theme{Link: pal.link, CodeBlockBorder: pal.edge}
	if a := ml.act; a != nil {
		a.st.Font, a.st.Theme = e.st.Font, e.st.Theme
	}
	rows := len(ml.blocks)
	if ml.act != nil && ml.act.idx == len(ml.blocks) {
		rows++
	}
	body := ui.Column(c).Key("md-live").Grow(1).MinHeight(0).Background(pal.content)
	if ml.act == nil && body.FocusWithin() {
		if body.Shortcut(ui.Cmd, ui.KeyZ) {
			e.buf.Undo()
		} else if body.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ) {
			e.buf.Redo()
		}
	}
	if ml.focusBody {
		body.Focus()
		ml.focusBody = false
	}
	body.Focusable().Children(func() {
		ui.List(c, &ml.list, rows+1, func(i int) {
			switch {
			case i == rows:
				s.liveEnd(c, pal, e, rows == 0)
			case ml.act != nil && i == ml.act.idx:
				s.liveEditor(c, pal, e)
			case i < len(ml.blocks):
				s.liveBlock(c, pal, e, i)
			}
		}).ItemKey(func(i int) any {
			if ml.act != nil && i == ml.act.idx {
				return "edit"
			}
			return i
		}).Grow(1).MinHeight(0).Padding(16, 24).Gap(8)
	})
}

// liveEditor is the block being edited.
func (s *Shell) liveEditor(c *ui.Context, pal *palette, e *fileEdit) {
	a := e.mdLive.act
	ui.Column(c).Key("md-live-edit").Padding(4, 8).Radius(radM).Background(pal.card).Border(1, pal.edge).Children(func() {
		el := editor.View(c, a.st)
		if a.focus {
			el.Focus()
			a.focus = false
		}
	})
}

// liveBlock is block i rendered: a click edits it, the caret on the line
// clicked.
func (s *Shell) liveBlock(c *ui.Context, pal *palette, e *fileEdit, i int) {
	ml := e.mdLive
	b := ml.blocks[i]
	text := ml.src[b.Start:b.End]
	box := ui.Column(c).Key("md-live-block").Padding(4, 8).Radius(radM).Cursor(ui.CursorText)
	if box.Hovered() {
		box.Background(pal.hover.Alpha(0.5))
	}
	ml.hit = false
	box.Children(func() {
		switch b.Kind {
		case editorx.LiveRaw:
			ui.Text(c, text).Font(pal.mono).FontSize(12.5).TextColor(c.Theme().TextMuted)
		case editorx.LiveTask:
			ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
				on := b.Checked
				if ui.Checkbox(c, &on, "").Label(tx("勾选任务")).Margin(2, 0, 0, 0).Changed() {
					ml.hit = true
					s.toggleLiveTask(e, i)
				}
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					markdown.View(c, withRefs(editorx.LiveTaskText(ml.src, b), ml.refs), ml.opts)
				})
			})
		default:
			markdown.View(c, withRefs(text, ml.refs), ml.opts)
		}
	})
	if box.Clicked() && !ml.hit {
		caret := -1
		if _, y, ok := box.PointerPosition(); ok {
			caret = caretAtLine(text, y/max(box.Bounds().H, 1))
		}
		s.editLiveBlock(e, ml.posOf(i), caret)
	}
	ml.hit = false
}

// liveEnd is the room under the last block: a click there writes a new
// block at the end.
func (s *Shell) liveEnd(c *ui.Context, pal *palette, e *fileEdit, empty bool) {
	end := ui.Column(c).Key("md-live-end").Height(120).Padding(4, 8).Cursor(ui.CursorText)
	end.Children(func() {
		if empty {
			ui.Text(c, tx("空白文档，点这里开始写")).FontSize(13).TextColor(pal.subtle)
		}
	})
	if end.Clicked() {
		s.editLiveBlock(e, -1, 0)
	}
}

// toggleLiveTask checks or unchecks the task of block i in the file.
func (s *Shell) toggleLiveTask(e *fileEdit, i int) {
	ml := e.mdLive
	b := ml.blocks[i]
	d := ml.shift(i)
	e.leaveLive()
	b.Start, b.End, b.Box, b.Body = b.Start+d, b.End+d, b.Box+d, b.Body+d
	text := e.buf.String()
	if b.Box >= len(text) || text[b.Box] != ' ' && text[b.Box] != 'x' && text[b.Box] != 'X' {
		return
	}
	if from, to, put := editorx.ToggleTask(text, b); put != "" {
		e.buf.Edit(editor.Edit{Start: from, End: to, Text: put})
	}
}

// withRefs adds the text's link reference definitions to a block shown
// alone that may use them.
func withRefs(text, refs string) string {
	if refs == "" || !strings.Contains(text, "]") {
		return text
	}
	return text + "\n\n" + refs
}

// caretAtLine is the end of the line of text at fraction y of its height.
func caretAtLine(text string, y float32) int {
	lines := strings.Count(text, "\n") + 1
	n := min(max(int(y*float32(lines)), 0), lines-1)
	p := 0
	for range n {
		p += strings.IndexByte(text[p:], '\n') + 1
	}
	if i := strings.IndexByte(text[p:], '\n'); i >= 0 {
		return p + i
	}
	return len(text)
}

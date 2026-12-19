package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// editNotes is the notes on a Markdown file being edited: what the user says
// of its passages, kept beside the file and sent to the task's agent when
// asked. They are never written into the file.
type editNotes struct {
	on     bool
	key    string
	list   []review.Note
	placed uint64 // the version they are placed in, plus one
	shown  bool   // passages are marked on the text
	open   bool
	err    string
	// The note being written, on this passage.
	writing    bool
	start, end int
	version    uint64
	quote      string
	draft      string
}

func (s *Shell) noteStore() review.Store {
	return review.Store{Dir: filepath.Join(s.App.Layout.Root, "file-notes")}
}

func (s *Shell) loadNotes(_ *wsView, fp *filePreviewState, e *fileEdit) {
	n := &e.notes
	if n.on = fp.meta.Kind == filepreview.KindMarkdown && s.App != nil; !n.on {
		return
	}
	n.key = "file:" + fp.path
	list, err := s.noteStore().Notes(n.key)
	if err != nil {
		n.err = tx("读不出批注：") + describe(err)
	}
	n.list = list
}

func (s *Shell) saveNotes(e *fileEdit) {
	n := &e.notes
	n.err = ""
	if err := s.noteStore().SaveNotes(n.key, n.list); err != nil {
		n.err = tx("批注没有保存：") + describe(err)
	}
	n.placed = 0 // marked again
}

// notesFrame keeps the marks of the notes on their passages.
func (s *Shell) notesFrame(c *ui.Context, pal *palette, _ *filePreviewState, e *fileEdit) {
	n := &e.notes
	if !n.on || len(n.list) == 0 && !n.shown {
		return
	}
	at := e.buf.Version() + 1
	if n.placed == at {
		return
	}
	n.placed = at
	text := e.buf.String()
	e.st.TextBackgrounds = e.st.TextBackgrounds[:0:0]
	for i := range n.list {
		n.list[i] = n.list[i].Place(text)
		if x := n.list[i]; !x.Lost {
			e.st.TextBackgrounds = append(e.st.TextBackgrounds, editor.TextBackground{Start: x.Start, End: x.End, Color: c.Theme().Accent.Alpha(0.16)})
		}
	}
	n.shown = len(n.list) > 0
}

// startNote opens a note on the selected passage.
func (e *fileEdit) startNote() {
	sel := e.st.Selection()
	from, to := sel.Start(), sel.End()
	quote := e.buf.Snapshot().Slice(from, to)
	if trimmed := strings.TrimRight(quote, "\r\n"); trimmed != quote {
		quote, to = trimmed, from+len(trimmed)
	}
	n := &e.notes
	if strings.TrimSpace(quote) == "" {
		e.setStatus(tx("先选中要批注的文字"))
		return
	}
	if len(quote) > review.MaxNoteQuote {
		e.setStatus(tx("选中的文字太长，请分段批注"))
		return
	}
	n.open, n.writing, n.draft = true, true, ""
	n.start, n.end, n.version, n.quote = from, to, e.buf.Version(), quote
}

func (e *fileEdit) addNote() {
	n := &e.notes
	text := e.buf.String()
	note := review.Note{ID: newID()[:12], Quote: n.quote, Start: n.start, End: n.end}
	if e.buf.Version() == n.version {
		note = review.NewNote(note.ID, text, n.start, n.end, n.draft, time.Now().UTC())
	} else {
		note = note.Place(text)
		note.Text, note.At = strings.TrimSpace(n.draft), time.Now().UTC()
	}
	n.list = append(n.list, note)
	n.writing, n.draft = false, ""
}

// noteMenu offers a note on the selection in the editor's menu.
func (s *Shell) noteMenu(m *ui.Menu, e *fileEdit) {
	if !e.notes.on || e.st.SelectedText() == "" {
		return
	}
	m.Separator()
	if m.Item(tx("添加批注…")).Chosen() {
		e.startNote()
	}
}

// notesButton opens the notes from the tools of a Markdown file.
func (s *Shell) notesButton(c *ui.Context, _ *wsView, _ *filePreviewState, e *fileEdit) {
	n := &e.notes
	if !n.on {
		return
	}
	level, label := btnGhost, tx("批注")
	if n.open {
		level = btnSecondary
	}
	if len(n.list) > 0 {
		label = fmt.Sprintf(tx("批注（%d）"), len(n.list))
	}
	if smallButton(c, level, label).Key("editor-notes-button").Tooltip(tx("给选中的文字写批注，可以一起发给 agent")).Clicked() {
		n.open = !n.open
		if n.open && e.st.SelectedText() != "" {
			e.startNote()
		}
	}
}

// notesMenu is notesButton in the menu of a narrow panel.
func (s *Shell) notesMenu(m *ui.Menu, _ *wsView, _ *filePreviewState, e *fileEdit) {
	n := &e.notes
	if n.on && m.Item(tx("批注")).Checked(n.open).Chosen() {
		n.open = !n.open
		if n.open && e.st.SelectedText() != "" {
			e.startNote()
		}
	}
}

// notesPanel lists the notes under the editor.
func (s *Shell) notesPanel(c *ui.Context, pal *palette, v *wsView, tk *taskView, fp *filePreviewState, e *fileEdit) {
	n := &e.notes
	if !n.on || !n.open {
		return
	}
	t := c.Theme()
	unsent := 0
	for _, x := range n.list {
		if !x.Sent() {
			unsent++
		}
	}
	ui.Column(c).Key("editor-notes").Height(240).Shrink(0).
		Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Shrink(0).Padding(4, 12).Gap(8).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, tx("批注")).FontSize(12).FontWeight(600).Grow(1).MinWidth(0)
			if !n.writing && smallButton(c, btnGhost, tx("批注选中的文字")).Clicked() {
				e.startNote()
			}
			send, tip := fmt.Sprintf(tx("发给 agent（%d）"), unsent), tx("把没发过的批注作为一条消息发到当前任务")
			if tk == nil {
				send, tip = fmt.Sprintf(tx("放进新任务（%d）"), unsent), tx("把没发过的批注放进新任务的输入框")
			}
			if smallUsableButton(c, btnPrimary, send, unsent > 0).Key("notes-send").Tooltip(tip).Clicked() && unsent > 0 {
				s.sendNotes(v, tk, fp, e)
			}
			if smallIconButton(c, pal, icClose, tx("关闭批注")).Clicked() {
				n.open = false
			}
		})
		if n.err != "" {
			ui.Text(c, n.err).FontSize(12).TextColor(t.Danger).Padding(4, 12).Selectable()
		}
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(8, 12).Gap(8).Children(func() {
				if n.writing {
					s.noteBox(c, pal, e)
				}
				if len(n.list) == 0 && !n.writing {
					ui.Text(c, tx("选中一段文字，写下要怎么改。批注不会写进文件。")).FontSize(12).TextColor(t.TextMuted)
				}
				for i := range n.list {
					if s.noteRow(c, pal, e, i) {
						break
					}
				}
			})
		})
	})
}

func (s *Shell) noteBox(c *ui.Context, pal *palette, e *fileEdit) {
	n := &e.notes
	cardBox(c, pal, cardPlain).Key("note-box").Gap(4).Padding(8).Children(func() {
		ui.Text(c, singleLinePreview(n.quote)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		areaField(c, pal, &n.draft, btnM, true).Placeholder(tx("要怎么改这段文字")).Label(tx("批注内容")).Lines(2, 6).AutoFocus()
		ui.Row(c).Gap(4).Children(func() {
			ui.Spacer(c)
			if smallButton(c, btnSecondary, tx("取消")).Clicked() {
				n.writing, n.draft, e.autofocus = false, "", true
			}
			usable := strings.TrimSpace(n.draft) != ""
			if smallUsableButton(c, btnPrimary, tx("添加批注"), usable).Clicked() && usable {
				e.addNote()
				s.saveNotes(e)
			}
		})
	})
}

// noteRow is a note in the list. It reports whether the list changed.
func (s *Shell) noteRow(c *ui.Context, pal *palette, e *fileEdit, i int) (changed bool) {
	n := &e.notes
	x := n.list[i]
	t := c.Theme()
	ui.Row(c).Key("note:" + x.ID).Gap(8).AlignItems(ui.Start).Wrap().Children(func() {
		at := ui.Column(c).Grow(1).MinWidth(96).Padding(4).Gap(2).Radius(radM).Cursor(ui.CursorPointer).Focusable().Label(tx("转到批注的文字"))
		if at.Hovered() {
			at.Background(pal.hover)
		}
		at.Children(func() {
			ui.Text(c, fmt.Sprintf(tx("第 %d 行"), x.Line)+" · "+singleLinePreview(x.Quote)).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
			ui.Text(c, x.Text).FontSize(12.5)
		})
		if at.Clicked() {
			if x.Lost {
				e.st.GoTo(editor.Pos{Line: min(x.Line, e.buf.LineCount()) - 1})
			} else {
				e.st.Select(x.Start, x.End)
			}
			e.autofocus = true
		}
		if x.Lost {
			tag(c, pal, tx("原文已改动"))
		}
		if x.Sent() {
			tag(c, pal, tx("已发出"))
		}
		label := tx("删除")
		if s.danger.waiting("note:" + x.ID) {
			label = tx("确认删除")
		}
		if removalButton(c, label).Key("del:"+x.ID).Clicked() && s.danger.press("note:"+x.ID) {
			n.list = slices.Delete(slices.Clone(n.list), i, i+1)
			s.saveNotes(e)
			changed = true
		}
	})
	return changed
}

// sendNotes sends the notes not sent yet to the task's agent as one message,
// once the file holds what they speak of. Without a task they go into the new
// one's box, for the user to send.
func (s *Shell) sendNotes(v *wsView, tk *taskView, fp *filePreviewState, e *fileEdit) {
	if e.dirty() {
		s.saveFile(v, fp, saveAsk{auto: true, then: func() { s.sendNotes(v, tk, fp, e) }})
		return
	}
	n := &e.notes
	text := e.buf.String()
	for i := range n.list {
		n.list[i] = n.list[i].Place(text)
	}
	msg := review.NotesMessage(relDisplay(e.root, fp.path), n.list)
	if msg == "" {
		return
	}
	if tk == nil {
		setDraft(&v.draft, joinDraft(v.draft, msg))
	} else if err := s.sendToTask(v, tk, msg); err != nil {
		n.err = tx("没发出去：") + describe(err)
		return
	}
	now := time.Now().UTC()
	for i := range n.list {
		if !n.list[i].Sent() {
			n.list[i].SentAt = now
		}
	}
	s.saveNotes(e)
	if tk == nil {
		e.setStatus(tx("批注已放进新任务的输入框"))
	} else {
		e.setStatus(tx("批注已发给 agent"))
	}
}

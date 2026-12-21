package shell

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type chatLine struct {
	id, text string
	me       bool
}

func taskLines(t *taskView) []chatLine {
	var lines []chatLine
	for _, e := range displayEntries(t) {
		switch e.Kind {
		case events.User:
			if planConfirm(e) || e.WorkRound > 1 {
				continue
			}
			text, files := splitAttachments(e.Text)
			mine := e.From == "" // a plugin's brief is searchable, never one of the user's prompts
			if d, ok := dispatchFor(t, e); ok {
				text, mine = d.requirement(), false
			}
			if text == "" && (len(files) > 0 || len(e.Images) > 0) {
				text = tx("（附件）")
			}
			lines = append(lines, chatLine{e.Key, text, mine})
		case events.Assistant:
			text, _ := workMarker(e.Text)
			lines = append(lines, chatLine{e.Key, openUIMessage(text, e.Streaming), false})
		}
	}
	return lines
}

func botLines(conv bots.Conversation) []chatLine {
	lines := make([]chatLine, 0, len(conv.Messages))
	for i, m := range conv.Messages {
		lines = append(lines, chatLine{botLineID(m, i), m.Text, m.From == "me"})
	}
	return lines
}

func botLineID(m bots.Message, i int) string {
	if m.ID != "" {
		return m.ID
	}
	return fmt.Sprintf("row-%d", i)
}

type chatReader struct {
	finding, outline, focus, reveal bool
	query, filter, last, target     string
	pos                             int
	selection, quote                string
	indexed                         []chatLine
	matches                         []chatHit
	anchor                          ui.Rect
}

type chatHit struct {
	id, text string
	offset   int
}

func chatHits(lines []chatLine, q string) []chatHit {
	if strings.TrimSpace(q) == "" {
		return nil
	}
	q = strings.ToLower(q)
	var hits []chatHit
	for _, line := range lines {
		rest := strings.ToLower(line.text)
		offset := 0
		for {
			i := strings.Index(rest, q)
			if i < 0 {
				break
			}
			offset += utf8.RuneCountInString(rest[:i])
			hits = append(hits, chatHit{line.id, line.text, offset})
			offset += utf8.RuneCountInString(q)
			rest = rest[i+len(q):]
		}
	}
	return hits
}

func (r *chatReader) jump(id string) { r.target, r.reveal = id, true }
func (r *chatReader) openFind(q string) {
	r.finding, r.outline, r.focus, r.query, r.last, r.pos = true, false, true, q, "", 0
}

func (r *chatReader) buttons(c *ui.Context, pal *palette) {
	if iconButton(c, pal, icOutline, tx("消息目录"), r.outline).Key("hdr-outline").Clicked() {
		r.outline, r.finding = !r.outline, false
		r.filter, r.target = "", ""
	}
	if iconButton(c, pal, icSearch, tx("在对话中查找"), r.finding).Key("hdr-find").Tooltip(withKey(tx("在对话中查找"), "F")).Clicked() {
		r.openFind(r.query)
	}
}

func (r *chatReader) menuItems(m *ui.Menu) {
	if m.Item(tx("消息目录")).Chosen() {
		r.outline, r.finding = !r.outline, false
		r.filter, r.target = "", ""
	}
	if m.Item(tx("在对话中查找")).Chosen() {
		r.openFind(r.query)
	}
}

// readerKeys reports whether ⌘F and Escape are for tk's conversation: in a
// split only the group in front takes them, and a PDF open beside the
// conversation has its own search unless the user is typing in the box.
func (s *Shell) readerKeys(v *wsView, tk *taskView) bool {
	d := &v.desk
	if d.layout != nil && !d.secondary {
		if t := d.selected(); t != nil && (t.TaskID != tk.meta.ID || t.Kind == tabs.File) {
			return false
		}
	}
	if !tk.side.folded && !tk.chat.editor.focused && !tk.chat.reader.finding {
		if fp := s.previewOf(v); fp != nil && (fp.meta.Kind == filepreview.KindPDF || fp.edit != nil) {
			return false
		}
	}
	return true
}

func (r *chatReader) bar(c *ui.Context, pal *palette, keys bool, lines func() []chatLine) {
	r.selection = ""
	if keys && c.Shortcut(ui.Cmd, ui.KeyF) {
		r.openFind(r.query)
	}
	if !r.finding {
		r.indexed, r.matches = nil, nil
	}
	if !r.finding && !r.outline {
		return
	}
	if keys && c.Shortcut(0, ui.KeyEscape) {
		r.finding, r.outline, r.target = false, false, ""
		return
	}
	ui.Column(c).Key("chat-navigation").Padding(4, 16).Gap(4).Children(func() {
		if r.outline {
			r.directory(c, pal, lines())
			return
		}
		var hits []chatHit
		ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
			in := bareField(c, &r.query, 13).Label(tx("查找对话")).Placeholder(tx("在对话中查找")).Grow(1).MinWidth(0)
			if r.focus {
				in.Focus().SetTextSelection(0, utf8.RuneCountInString(r.query))
				r.focus = false
			}
			change := r.last != r.query
			body := lines()
			if change || !slices.Equal(body, r.indexed) {
				r.indexed = body
				r.matches = chatHits(body, r.query)
			}
			hits = r.matches
			if change {
				r.pos, r.last = 0, r.query
			}
			n := len(hits)
			r.pos = min(r.pos, max(0, n-1))
			count := 0
			if n > 0 {
				count = r.pos + 1
			}
			ui.Text(c, fmt.Sprintf("%d/%d", count, n)).FontSize(12).TextColor(pal.subtle).SingleLine()
			prev := smallButton(c, btnGhost, tx("上一个")).Disabled(n == 0).Clicked() || in.Shortcut(ui.Shift, ui.KeyEnter)
			next := smallButton(c, btnGhost, tx("下一个")).Disabled(n == 0).Clicked() || in.Submitted()
			if iconButton(c, pal, icClose, tx("关闭查找"), false).Clicked() {
				r.finding, r.target = false, ""
				hits = nil
				return
			}
			if n == 0 {
				r.target = ""
				return
			}
			if prev {
				r.pos = (r.pos + n - 1) % n
			} else if next {
				r.pos = (r.pos + 1) % n
			}
			if prev || next || change || r.target != hits[r.pos].id {
				r.jump(hits[r.pos].id)
			}
		})
		if len(hits) > 0 {
			h := hits[r.pos]
			text := []rune(h.text)
			i, j := h.offset, h.offset+utf8.RuneCountInString(r.query)
			ui.RichText(c, ui.Span{Text: string(text[max(0, i-12):i]), Size: 12.5}, ui.Span{Text: string(text[i:j]), Size: 12.5, Color: c.Theme().Accent, Weight: 600}, ui.Span{Text: string(text[j:min(len(text), j+45)]), Size: 12.5}).SingleLine().Ellipsis("…")
		}
	})
}

func (r *chatReader) directory(c *ui.Context, pal *palette, lines []chatLine) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx("消息目录")).FontSize(13).FontWeight(600)
		bareField(c, &r.filter, 13).Label(tx("筛选消息目录")).Placeholder(tx("筛选提问")).MinWidth(0).Grow(1)
		if iconButton(c, pal, icClose, tx("关闭目录"), false).Clicked() {
			r.outline = false
		}
	})
	var prompts []chatLine
	for _, l := range lines {
		if l.me && strings.Contains(strings.ToLower(l.text), strings.ToLower(r.filter)) {
			prompts = append(prompts, l)
		}
	}
	if len(prompts) == 0 {
		ui.Text(c, tx("没有匹配的提问")).FontSize(12).TextColor(pal.subtle)
		return
	}
	ui.Row(c).Gap(4).Children(func() {
		n := min(len(prompts), 20)
		for i := 0; i < n; i++ {
			p := prompts[i*(len(prompts)-1)/max(n-1, 1)]
			tick := reach(ui.ButtonBase(c).Key(p.id), 12).Grow(1).MinWidth(0).Justify(ui.Center).Tooltip(clipRunes(p.text, 140)).Label(tx("跳到 ") + clipRunes(p.text, 30))
			color := pal.subtle
			if tick.Hovered() || r.target == p.id {
				color = c.Theme().Accent
			}
			tick.Children(func() { ui.Box(c).Height(2).Radius(radS).Background(color) })
			if tick.Clicked() {
				r.jump(p.id)
			}
		}
	})
	ui.Column(c).MaxHeight(148).Children(func() {
		ui.Scroll(c).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				for i, l := range prompts {
					row := ui.Row(c).Key(l.id).Padding(4, 8).Gap(8).Radius(radM).Cursor(ui.CursorPointer).Focusable().Label(tx("定位 ") + clipRunes(l.text, 36))
					if row.Hovered() || r.target == l.id {
						row.Background(pal.hover)
					}
					row.Children(func() {
						ui.Text(c, fmt.Sprint(i+1)).FontSize(12).TextColor(pal.subtle)
						ui.Text(c, singleLinePreview(l.text)).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).FontSize(13)
					})
					if row.Clicked() {
						r.jump(l.id)
						r.outline = false
					}
				}
			})
		})
	})
}

func (r *chatReader) mark(c *ui.Context, row ui.Element, id string) ui.Element {
	if id != "" && r.target == id {
		if _, ok := r.activeHit(id); ok {
			return row
		}
		row.Background(c.Theme().Accent.Alpha(0.1))
		if r.reveal {
			row.ScrollIntoView()
			r.reveal = false
		}
	}
	return row
}

func selectedProse(parts []ui.SelectedText) string {
	var lines []string
	for _, p := range parts {
		text := []rune(p.Text)
		if p.Start >= 0 && p.End <= len(text) && p.End > p.Start {
			lines = append(lines, string(text[p.Start:p.End]))
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func (r *chatReader) capture(e ui.Element) {
	if parts := e.SelectedTexts(); len(parts) > 0 {
		r.selection = selectedProse(parts)
	}
}

func quoteDraft(draft, text string) string {
	if draft != "" {
		draft = strings.TrimRight(draft, "\n") + "\n\n"
	}
	return draft + "> " + strings.ReplaceAll(text, "\n", "\n> ") + "\n\n"
}

func (r *chatReader) quoteBar(c *ui.Context, pal *palette, input *string) {
	if r.selection != "" {
		r.quote = r.selection
	}
	if r.quote == "" {
		return
	}
	ui.Row(c).Key("quote-selection").Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, singleLinePreview(r.quote)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		b := smallButton(c, btnSecondary, tx("引用到回复"))
		if b.Clicked() {
			setDraft(input, quoteDraft(*input, r.quote))
			r.quote = ""
		}
		if r.selection == "" && !b.Hovered() && !b.Pressed() {
			r.quote = ""
		}
	})
}

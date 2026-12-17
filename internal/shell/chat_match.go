package shell

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func (r *chatReader) activeHit(id string) (chatHit, bool) {
	if !r.finding || id == "" || r.target != id || r.pos >= len(r.matches) {
		return chatHit{}, false
	}
	h := r.matches[r.pos]
	return h, h.id == id
}

// Source offsets are runes; MyGo shapes the displayed text with UTF-16
// caret positions. Reveal a small box at the wrapped line, not the whole
// paragraph (which may span many screens).
func (r *chatReader) highlight(c *ui.Context, text string, start int) {
	rs := []rune(text)
	end := start + utf8.RuneCountInString(r.query)
	if start < 0 || end > len(rs) {
		ui.Text(c, text).Selectable()
		return
	}
	spans := []ui.Span{
		{Text: string(rs[:start]), Size: 14},
		{Text: string(rs[start:end]), Size: 14, Background: c.Theme().Accent.Alpha(0.32), Weight: 600},
		{Text: string(rs[end:]), Size: 14},
	}
	box := ui.Column(c).Selectable()
	r.capture(box)
	box.Children(func() {
		body := ui.RichText(c, spans...).FontSize(14).LineHeight(1.5).Selectable()
		if r.reveal {
			w := body.LayoutBounds().W
			if w <= 0 {
				c.After(0)
				return
			}
			offset := 0
			for _, ch := range rs[:start] {
				offset += utf16.RuneLen(ch)
			}
			layout := ui.ShapeRichText(spans, ui.Font{Size: 14, LineHeight: 1.5}, w)
			r.anchor = layout.Caret(offset)
		}
		// MyGo can rebuild after consuming the button click, before
		// doing layout. The reveal request survives by element ID, so
		// the same anchor must also exist on the final build pass.
		anchor := ui.Box(c).Key("chat-match").Absolute().Top(max(0, r.anchor.Y-32)).Width(1).Height(r.anchor.H + 64)
		if r.reveal {
			anchor.ScrollIntoView()
			r.reveal = false
		}
	})
}

func (r *chatReader) showHit(c *ui.Context, id string) bool {
	h, ok := r.activeHit(id)
	if ok {
		r.highlight(c, h.text, h.offset)
	}
	return ok
}

// runeByte is the byte offset of rune n. Counting in place keeps it right
// for text with invalid UTF-8, where re-encoding the runes would not.
func runeByte(text string, n int) int {
	for i := range text {
		if n == 0 {
			return i
		}
		n--
	}
	return len(text)
}

// Keep surrounding Markdown (including interactive blocks) intact. For
// the active source block use selectable spans, so even a hit inside a
// fence, link destination or a single long paragraph has a visible range.
func (r *chatReader) markdownHit(c *ui.Context, id string, md *markdown.Options) bool {
	h, ok := r.activeHit(id)
	if !ok {
		return false
	}
	at := runeByte(h.text, h.offset)
	to := at + runeByte(h.text[at:], utf8.RuneCountInString(r.query))
	if strings.Contains(r.query, "\n") || strings.TrimSpace(r.query) != r.query {
		r.highlight(c, h.text, h.offset)
		return true
	}
	opts := &markdown.Options{Theme: md.Theme, Extensions: md.Extensions, OnLink: md.OnLink, LoadImage: md.LoadImage, Code: md.Code, CodeBlock: md.CodeBlock, WrapCode: md.WrapCode}
	opts.Block = func(c *ui.Context, doc *parser.Document, i int) bool {
		if md.Block != nil && md.Block(c, doc, i) {
			return true
		}
		b := doc.Block(i)
		if b.Start > at || b.End < to {
			return false
		}
		if b.Kind == parser.List || b.Kind == parser.Quote {
			for j := i + 1; j < b.Next; j++ {
				child := doc.Block(j)
				if child.Next == j+1 && child.Start <= at && child.End >= to {
					return false
				}
			}
		}
		r.highlight(c, h.text[b.Start:b.End], utf8.RuneCountInString(h.text[b.Start:at]))
		return true
	}
	r.capture(markdown.View(c, h.text, opts))
	return true
}

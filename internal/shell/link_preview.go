package shell

import (
	"context"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/publicweb"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

const (
	// linkRest is how long the pointer rests on a link before its page is
	// asked: passing over one asks nothing.
	linkRest  = 500 * time.Millisecond
	linkCardW = 320
)

// linkCards is the card of the link under the pointer. Nothing is read
// unless the setting is on and the pointer rests on a link to a public page.
type linkCards struct {
	read func(ctx context.Context, raw string) (publicweb.Preview, error) // nil for the web, set in tests

	page  bool    // the pointer is on the page, not on a menu or a dialog over it
	found bool    // a link is under the pointer in this frame
	dest  string  // its address
	rect  ui.Rect // the line of it the pointer is on, in the window
	since time.Time
	look  *linkLook
}

type linkLook struct {
	busy bool
	p    publicweb.Preview
	err  error
}

func (s *Shell) linkRead(ctx context.Context, raw string) (publicweb.Preview, error) {
	if s.writing.links.read != nil {
		return s.writing.links.read(ctx, raw)
	}
	return s.webPages().Get(ctx, raw)
}

// linkPage notes whether the pointer is on the page rather than on something
// that covers it.
func (s *Shell) linkPage(page ui.Element) ui.Element {
	lk := &s.writing.links
	lk.found = false
	lk.page = s.ownSettings().Editor.LinkPreviews && page.Hovered()
	return page
}

// linkHookFor watches the links of the Markdown that o draws, nil while the
// setting is off.
func (s *Shell) linkHookFor(o *markdown.Options) func(*ui.Context, *parser.Document, int) bool {
	if !s.ownSettings().Editor.LinkPreviews {
		return nil
	}
	theme := o.Theme
	return func(c *ui.Context, d *parser.Document, i int) bool {
		if s.writing.links.page {
			s.watchLinks(c, theme, d, i)
		}
		return false // Markdown draws the block
	}
}

// watchLinks finds the link of block i that is under the pointer.
func (s *Shell) watchLinks(c *ui.Context, theme *markdown.Theme, d *parser.Document, i int) {
	if k := d.Block(i).Kind; k != parser.Paragraph && k != parser.Heading {
		return
	}
	links := false
	for _, in := range d.Inlines(i) {
		links = links || in.Kind == parser.Link && !in.Pending
	}
	if !links {
		return
	}
	probe := ui.Box(c).Key("links").Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough()
	x, y, over := probe.PointerPosition()
	box := probe.Bounds()
	if !over || box.W <= 0 {
		return
	}
	lk := &s.writing.links
	for _, l := range linkRects(c, theme, d, i, box.W, box.H) {
		if x < l.rect.X || y < l.rect.Y || x >= l.rect.X+l.rect.W || y >= l.rect.Y+l.rect.H {
			continue
		}
		dest, ok := s.webPages().Previewable(l.dest)
		if !ok {
			return
		}
		if lk.dest != dest {
			lk.dest, lk.since, lk.look = dest, c.Now(), nil
		}
		lk.found = true
		lk.rect = ui.Rect{X: box.X + l.rect.X, Y: box.Y + l.rect.Y, W: l.rect.W, H: l.rect.H}
		return
	}
}

type linkRect struct {
	dest string
	rect ui.Rect
}

// linkRects is where the links of block i are in a box w wide: the Markdown
// view does not tell, so its text is laid out again as it does. A block with
// what this does not lay out, or that comes out of another height than it
// shows with, has none: better no card than one of the wrong link.
func linkRects(c *ui.Context, theme *markdown.Theme, d *parser.Document, i int, w, h float32) []linkRect {
	th := markdown.DefaultTheme(c.Theme())
	if theme != nil {
		th = linkTheme(*theme, th)
	}
	b := d.Block(i)
	base := ui.Span{Font: th.Font, Size: th.FontSize}
	if b.Kind == parser.Heading {
		hd := th.Headings[b.Level-1]
		base.Size, base.Weight = th.FontSize*hd.Size, hd.Weight
		if hd.Rule {
			h -= 1 + th.FontSize*0.3
		}
	}
	lay := linkLayout{th: th, in: d.Inlines(i)}
	if !lay.walk(0, len(lay.in), base, "") {
		return nil
	}
	l := ui.ShapeRichTextWith(lay.spans, ui.Font{Family: th.Font, Size: th.FontSize, LineHeight: th.LineHeight},
		ui.TextShape{Width: w, Direction: c.Direction()})
	if _, high := l.Size(); high-h > 2 || h-high > 2 {
		return nil
	}
	var out []linkRect
	for _, m := range lay.links {
		for _, r := range l.SelectionRects(m.at) {
			out = append(out, linkRect{m.dest, r})
		}
	}
	return out
}

// linkTheme is th with what sets the size of text, where it is left out,
// taken from def.
func linkTheme(th markdown.Theme, def *markdown.Theme) *markdown.Theme {
	num := func(v *float32, d float32) {
		if *v == 0 {
			*v = d
		}
	}
	num(&th.FontSize, def.FontSize)
	num(&th.LineHeight, def.LineHeight)
	num(&th.CodeSize, def.CodeSize)
	if th.Font == "" {
		th.Font = def.Font
	}
	if th.CodeFont == "" {
		th.CodeFont = def.CodeFont
	}
	if th.StrongWeight == 0 {
		th.StrongWeight = def.StrongWeight
	}
	for i := range th.Headings {
		num(&th.Headings[i].Size, def.Headings[i].Size)
		if th.Headings[i].Weight == 0 {
			th.Headings[i].Weight = def.Headings[i].Weight
		}
	}
	return &th
}

// linkLayout gathers a block's text as the Markdown view styles it.
type linkLayout struct {
	th    *markdown.Theme
	in    []parser.Inline
	spans []ui.Span
	units int // of UTF-16, so far
	links []struct {
		dest string
		at   ui.TextInputRange
	}
}

func (l *linkLayout) add(text string, sp ui.Span, link string) {
	if text == "" {
		return
	}
	if link != "" {
		sp.Weight = max(sp.Weight, l.th.LinkWeight)
	}
	sp.Text = text
	l.spans = append(l.spans, sp)
	l.units += len(utf16.Encode([]rune(text)))
}

// walk reports whether it knew everything there is.
func (l *linkLayout) walk(from, to int, sp ui.Span, link string) bool {
	for k := from; k < to; k = l.in[k].Next {
		n := &l.in[k]
		next, dest := sp, link
		switch n.Kind {
		case parser.Text:
			l.add(n.Text, sp, link)
			continue
		case parser.SoftBreak:
			l.add(" ", sp, link)
			continue
		case parser.LineBreak:
			l.add("\n", sp, link)
			continue
		case parser.Code:
			next.Font = l.th.CodeFont
			next.Size = sp.Size * l.th.CodeSize
			l.add(n.Text, next, link)
			continue
		case parser.Emphasis:
			next.Italic = true
		case parser.Strong:
			next.Weight = l.th.StrongWeight
		case parser.Strikethrough:
		case parser.Link:
			if link != "" {
				break
			}
			dest = n.Dest
			if dest == "" {
				dest = "#"
			}
			at := l.units
			if !l.walk(k+1, n.Next, sp, dest) {
				return false
			}
			if !n.Pending {
				l.links = append(l.links, struct {
					dest string
					at   ui.TextInputRange
				}{dest, ui.TextInputRange{Start: at, End: l.units}})
			}
			continue
		case parser.Image:
			alt := parser.PlainText(l.in[k+1 : n.Next])
			if alt == "" {
				alt = "image"
			}
			l.add("["+alt+"]", sp, link)
			continue
		default:
			return false // HTML, math, a footnote
		}
		if !l.walk(k+1, n.Next, next, dest) {
			return false
		}
	}
	return true
}

// linkCard shows what the page says of itself whose link the pointer rests
// on. The pointer goes through the card.
func (s *Shell) linkCard(c *ui.Context, pal *palette) {
	lk := &s.writing.links
	lk.page = false // a window of its own draws after this one
	if !lk.found {
		lk.dest, lk.look = "", nil
		return
	}
	if wait := linkRest - c.Now().Sub(lk.since); wait > 0 {
		c.After(wait)
		return
	}
	if lk.look == nil {
		look := &linkLook{busy: true}
		lk.look = look
		dest := lk.dest
		var p publicweb.Preview
		var err error
		s.aside(func() { p, err = s.linkRead(context.Background(), dest) }, func() { look.busy, look.p, look.err = false, p, err })
	}
	look, t := lk.look, c.Theme()
	width, height := c.Size()
	ui.Overlay(c, func() {
		card := floatSurface(c, pal, ui.Column(c).Key("link-card").Absolute()).Width(linkCardW).Padding(12).Gap(4).PassThrough()
		card.Left(max(8, min(lk.rect.X, width-linkCardW-8)))
		if high := max(card.LayoutBounds().H, 80); lk.rect.Y+lk.rect.H+8+high <= height {
			card.Top(lk.rect.Y + lk.rect.H + 8)
		} else {
			// Above the address that shows over the link.
			card.Bottom(height - lk.rect.Y + 40)
		}
		card.Children(func() {
			switch {
			case look.busy:
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).Size(12, 12)
					ui.Text(c, tx("正在读取网页…")).FontSize(12).TextColor(t.TextMuted)
				})
			case look.err != nil:
				ui.Text(c, tx("没有读到这个网页的介绍")).FontSize(12).TextColor(t.TextMuted)
			default:
				ui.Text(c, look.p.Title).FontSize(13).FontWeight(600).MaxLines(2).Ellipsis("…")
				if look.p.Description != "" {
					ui.Text(c, look.p.Description).FontSize(12).TextColor(t.TextMuted).LineHeight(1.45).MaxLines(4).Ellipsis("…")
				}
			}
			host := look.p.Host
			if host == "" {
				host = publicweb.HostOf(lk.dest)
			}
			ui.Text(c, host).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
	})
}

// serveLinkPreviews has the rendered Markdown of a file show the same cards.
func (s *Shell) serveLinkPreviews(srv *filepreview.Server) {
	srv.SetLinkPreviews(filepreview.LinkPreviews{
		On: func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.ownSettings().Editor.LinkPreviews
		},
		Read: func(ctx context.Context, raw string) (filepreview.LinkPreview, error) {
			dest, ok := s.webPages().Previewable(raw)
			if !ok {
				return filepreview.LinkPreview{}, publicweb.ErrNotPublic
			}
			p, err := s.linkRead(ctx, dest)
			return filepreview.LinkPreview{Title: p.Title, Description: p.Description, Host: p.Host}, err
		},
	})
}

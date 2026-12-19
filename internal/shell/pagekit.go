package shell

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// The pieces a page is laid out with, after the site's own pages: a section
// is its name in the serif at the left and its rows at the right, apart from
// the next by a hairline rather than by a box; the views of a page are words
// with a line under the one in front; a filter of a list is a pill.

// splitLabelW is the column a page's section names stand in, and splitMin
// the narrowest section that still has room for it beside the rows.
const (
	splitLabelW float32 = 136
	splitMin    float32 = 620
)

// splitSection is one section of a page that lists things: its name (and
// how many there are, when n is not negative) at the left, body's rows at
// the right. Where the page is narrow the name stands over the rows.
func splitSection(c *ui.Context, pal *palette, key, title string, n int, body func()) ui.Element {
	sec := ui.Column(c).Key("split:"+key).Padding(12, 0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	name := func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).MinHeight(pal.boardRowH).Children(func() {
			heading(c, title, headingCard).Shrink(1).MinWidth(0)
			if n >= 0 {
				ui.Text(c, fmt.Sprint(n)).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
			}
		})
	}
	if w := sec.LayoutBounds().W; w > 0 && w < splitMin {
		sec.Children(func() {
			name()
			ui.Column(c).Children(body)
		})
		return sec
	}
	sec.Children(func() {
		ui.Row(c).Gap(20).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Width(splitLabelW).Shrink(0).Children(name)
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(body)
		})
	})
	return sec
}

// lineRow is a row of a section: a hairline over every row but the first, a
// faint ground under the pointer. A row that opens something takes the
// pointer itself (Cursor, Focusable, Label) and is clicked as a whole.
func lineRow(c *ui.Context, pal *palette, key any, first bool) ui.Element {
	r := ui.Row(c).Key(key).MinHeight(pal.boardRowH).Padding(4, 8).Gap(12).AlignItems(ui.Center).Transition(fade)
	if !first {
		r.BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline)
	}
	if r.Hovered() {
		r.Background(pal.hover)
	}
	return r
}

// viewTabs are the views of a page as words, a line in the accent under the
// one shown. It reports a change of *cur.
func viewTabs(c *ui.Context, pal *palette, key string, cur *int, labels ...string) bool {
	changed := false
	ui.Row(c).Key(key).Gap(24).AlignItems(ui.Stretch).Shrink(0).FocusGroup(ui.Horizontal).Children(func() {
		for i, l := range labels {
			if viewTab(c, pal, fmt.Sprint(key, ":", i), l, *cur == i) && *cur != i {
				*cur, changed = i, true
			}
		}
	})
	return changed
}

// viewTab is one of viewTabs, for a page whose views are not a plain index.
func viewTab(c *ui.Context, pal *palette, key any, label string, sel bool) bool {
	t := c.Theme()
	b := ui.Column(c).Key(key).Height(34).Justify(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	ink := t.TextMuted
	var to float32
	switch {
	case sel:
		ink, to = pal.link, 1
	case b.Hovered():
		ink = t.Text
	}
	on := b.Animate("line", to, 180*time.Millisecond)
	b.Children(func() {
		ui.Text(c, label).Font(displayFont).FontSize(14).FontWeight(600).TextColor(ink).SingleLine()
	})
	b.Draw(func(p *ui.Painter, r ui.Rect) {
		if on > 0 {
			w := r.W * on
			p.Fill(ui.Rect{X: r.X + (r.W-w)/2, Y: r.Y + r.H - 2, W: w, H: 2}, pal.link, 1)
		}
	})
	return b.Clicked()
}

// filterPill is a choice of what a list shows: an outline at rest, filled
// with the main button's color when it is the one chosen.
func filterPill(c *ui.Context, pal *palette, key any, label string, sel bool) bool {
	t := c.Theme()
	// design-value: 胶囊: 半径是高度的一半
	b := ui.Row(c).Key(key).Height(28).Padding(0, 12).Radius(14).AlignItems(ui.Center).Shrink(0).
		Border(1, t.Border).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	ink := t.Text
	switch {
	case sel:
		f := accentFill(t)
		b.Background(f.bg).Border(1, f.bg).Checked(true)
		ink = f.fg
	case b.Hovered():
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(ink).SingleLine()
	})
	return b.Clicked()
}

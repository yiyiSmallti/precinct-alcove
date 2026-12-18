package shell

import "github.com/egoist/mygo/ui"

// What the pages of a list and a detail (成果, Issue, 历史) share: the list's
// column at the left, the facts of a detail, and the words standing in for
// an empty list.

// listPaneW is the list's column beside an open detail, and detailLabelW the
// column the names of a detail's facts stand in.
const (
	listPaneW    float32 = 320
	detailLabelW float32 = 80
)

// detailRow is a fact of a detail: its name at the left, its content right
// after it, a hairline over every row but the first. A fact that may take
// several lines keeps its name by the first of them.
func detailRow(c *ui.Context, pal *palette, name string, first bool, content func()) ui.Element {
	r := ui.Row(c).Key("fact:"+name).MinHeight(36).Padding(4, 0).Gap(16).AlignItems(ui.Start)
	if !first {
		r.BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline)
	}
	r.Children(func() {
		ui.Row(c).Width(detailLabelW).Height(28).Shrink(0).AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(12.5).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Grow(1).Basis(0).MinWidth(0).Padding(2, 0).Gap(4).Wrap().AlignItems(ui.Center).Children(content)
	})
	return r
}

// detailText is a detailRow's content when it is words on one line, as tall
// as a chip so that it stands level with the name.
func detailText(c *ui.Context, text string) ui.Element {
	return ui.Text(c, text).FontSize(12.5).LineHeight(1.6).Padding(2, 0).FontFeatures("tnum").SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Selectable()
}

// pillMenuLook is a filterPill that opens something to choose from: the same
// outline, with a chevron after its words, filled while it narrows the list.
// The caller attaches what it opens.
func pillMenuLook(c *ui.Context, pal *palette, key any, label, text string, on bool) ui.Element {
	t := c.Theme()
	// design-value: 胶囊: 半径是高度的一半
	b := ui.Row(c).Key(key).Height(28).Padding(0, 8, 0, 12).Gap(4).Radius(14).AlignItems(ui.Center).Shrink(0).
		Border(1, t.Border).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	ink, mark := t.Text, t.TextMuted
	switch {
	case on:
		f := accentFill(t)
		b.Background(f.bg).Border(1, f.bg).Checked(true)
		ink, mark = f.fg, f.fg
	case b.Hovered():
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, text).FontSize(12.5).FontWeight(500).TextColor(ink).SingleLine().Ellipsis("…").MaxWidth(160)
		ui.Icon(c, icChevron).Size(12, 12).TextColor(mark).Shrink(0)
	})
	return b
}

// emptyWords stands in the middle of a page or a list with nothing to show:
// its title, a line, and the button that fills it. No picture.
func emptyWords(c *ui.Context, title, body string, action func()) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Padding(48, 24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		openingTitle(c, title).TextAlign(ui.Center)
		if body != "" {
			openingBody(c, body).MaxWidth(400).TextAlign(ui.Center)
		}
		if action != nil {
			ui.Row(c).Padding(4, 0, 0).Children(action)
		}
	})
}

package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// The pages that are a list beside one of its items (技能, MCP) are laid out
// by these pieces alone, so that what is learned on one holds on the other:
// the search over the list, the chosen row, what stands in for an empty list,
// and the detail's name, actions and facts each have one place.

// The list's width beside its detail, and in a window under narrowWin, where
// the detail would otherwise be left with less room than its own list.
const (
	listW       float32 = 304
	listNarrowW float32 = 280
)

// sideList is the left column of such a page.
type sideList struct {
	query   *string
	search  string // the search field's name
	filters func() // pills under the search, if any

	err     string
	loading string // said while the list is read for the first time, else ""
	empty   string // what there is none of, with nothing searched for
	hint    string // under it: what the items are
	n       int    // how many rows there are to show
	rows    func()
}

func (l sideList) view(c *ui.Context, pal *palette) {
	t := c.Theme()
	w := listW
	if narrowForm(c) {
		w = listNarrowW
	}
	ui.Column(c).Width(w).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Shrink(0).Padding(12, 12, 8).Gap(8).Children(func() {
			ui.SearchField(c, l.query).Label(l.search).Placeholder(l.search)
			if l.filters != nil {
				ui.Row(c).Gap(4).Wrap().FocusGroup(ui.Horizontal).Children(l.filters)
			}
		})
		switch {
		case l.err != "":
			ui.Column(c).Padding(4, 12).Children(func() { errorNote(c, l.err) })
		case l.loading != "":
			ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c)
				ui.Text(c, l.loading).FontSize(12.5).TextColor(t.TextMuted)
			})
		case l.n == 0:
			ui.Column(c).Padding(20, 16).Gap(4).Children(func() {
				title := l.empty
				if q := strings.TrimSpace(*l.query); q != "" {
					title = tx("没有找到「") + q + tx("」")
				}
				heading(c, title, headingCard)
				ui.Text(c, l.hint).FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
			})
		default:
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Padding(0, 8, 12).Gap(1).Children(l.rows)
			})
		}
	})
}

// sideItem is a row of a sideList: what leads it, its name with its marks, a
// line about it, and what ends it. The whole row is the click.
type sideItem struct {
	key, name, line string
	lead            func()
	marks           func()
	end             func()
}

func (it sideItem) view(c *ui.Context, pal *palette, sel bool) bool {
	r := ui.Row(c).Key(it.key).Height(48).Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(radL).
		Cursor(ui.CursorPointer).Focusable().Label(it.name).Transition(fade)
	if sel {
		r.Background(pal.selected)
	} else if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(func() {
		if it.lead != nil {
			ui.Row(c).Width(14).Shrink(0).Justify(ui.Center).Children(it.lead)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, it.name).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if it.marks != nil {
					it.marks()
				}
			})
			if it.line != "" {
				ui.Text(c, it.line).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			}
		})
		if it.end != nil {
			it.end()
		}
	})
	return r.Clicked()
}

// detailHead is the top of the right column: the item's name in the serif
// with its state, and its actions at the right end, or under the name where
// the column is too narrow for both. about, if any, goes below.
func detailHead(c *ui.Context, pal *palette, name string, off bool, actions, about func()) {
	ui.Column(c).Shrink(0).Gap(8).Padding(20, 24, 12).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Basis(160).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				heading(c, name, headingDetail).Shrink(1).MinWidth(0).Selectable()
				if off {
					tag(c, pal, tx("已停用"))
				}
			})
			ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(actions)
		})
		if about != nil {
			about()
		}
	})
}

// infoRow is one fact of a detail: its name at the left, what it is at the
// right, a hairline under it.
func infoRow(c *ui.Context, pal *palette, label string, value func()) ui.Element {
	r := ui.Row(c).Padding(pal.rowPadV, 0).Gap(16).AlignItems(ui.Start).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	r.Children(func() {
		ui.Text(c, label).FontSize(13).TextColor(c.Theme().TextMuted).Width(formLabelW).Shrink(0)
		ui.Row(c).Grow(1).Basis(0).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(value)
	})
	return r
}

// infoText is an infoRow's value as text, in the code font when it is a
// command, an address or a path.
func infoText(c *ui.Context, pal *palette, text string, mono bool) ui.Element {
	e := ui.Text(c, text).FontSize(13).Selectable().Grow(1).Basis(0).MinWidth(0)
	if mono {
		e.Font(pal.mono).FontSize(12)
	}
	return e
}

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

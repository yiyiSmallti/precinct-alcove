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

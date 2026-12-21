package shell

import "github.com/egoist/mygo/ui"

// One pane docks at the right of a page, whatever it holds: the column of a
// task or a project (its files, browser, changes, terminals), the task's
// overview, the project's overview and a bot's settings. Each is the same
// thing: a column the page's height under its title bar, a hairline on its
// left that drags its width, a head paneHeadH tall that names what it shows
// (its title, or a labelled tab for each of the things it holds where it
// holds several) with its actions and a close at the right, and a body that
// scrolls with the pane's padding and paneInset under its last row.
//
// The rules of its width are one: sidePanelW at rest, dragged up to
// sideColMax, never leaving the page less than sideConv beside it; a pane
// that reads in two columns (a pull request's diff) may set its own room,
// wider and leaving the page less (paneRoom). A window
// with no room for both opens it over the page, hung under the title bar's
// switch that asked for it, at the same width. The page's column centers
// within the room beside the docked pane so its margins stay balanced.

const (
	paneHeadH float32 = 40
	paneInset float32 = 24
	// paneTabH is a tab's height in the head.
	paneTabH float32 = 28
	// pageBodyW is the width a page's column takes with its gutters and the
	// sheet's border: the room a docked pane leaves the page before the
	// page's column gives up its own width.
	pageBodyW = colW + 2*cardGutter + 2
)

// paneTab is one of the things a pane holds, labelled in its head.
type paneTab struct {
	configure       func(ui.Element)
	key, label, tip string
	icon            *ui.SVG
	// on is set while it shows in the pane.
	on bool
	// loose is set while another file may take its place: its name leans.
	loose bool
	pick  func()
	// close shuts it, with closeLabel; nil for one that does not close.
	close      func()
	closeLabel string
	// after follows the label: a count, the dot of unsaved changes.
	after func()
}

// paneSpec is a pane's head: its title (with one tab, the tab's), its
// actions and its close.
type paneSpec struct {
	title      string
	icon       *ui.SVG
	tabs       []paneTab
	actions    func()
	closeLabel string
	close      func()
}

// paneHead is the head of a pane: the title or the tabs, the actions, the
// close, over the hairline that parts it from the body.
func paneHead(c *ui.Context, pal *palette, p paneSpec) {
	ui.Row(c).Key("pane-head").Height(paneHeadH).Shrink(0).Padding(0, 8).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		switch {
		case len(p.tabs) > 1:
			ui.ScrollHorizontal(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Height(paneHeadH).AlignItems(ui.Center).Children(func() {
					segmentTrack(c, pal, "pane-tabs", func() {
						for _, tb := range p.tabs {
							paneTabCell(c, pal, tb, false)
						}
					})
				})
			})
		case len(p.tabs) == 1:
			paneTabCell(c, pal, p.tabs[0], true)
			ui.Spacer(c)
		default:
			paneTabCell(c, pal, paneTab{key: "title", label: p.title, icon: p.icon}, true)
			ui.Spacer(c)
		}
		if p.actions != nil {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(p.actions)
		}
		if p.close != nil && iconButton(c, pal, icClose, p.closeLabel, false).Shrink(0).Clicked() {
			p.close()
		}
	})
}

// paneTabCell is one tab of a pane's head, a segment of the window's one
// segmented control, or, alone, its title: the same left edge either way,
// so a pane that gains a second tab does not move its first.
func paneTabCell(c *ui.Context, pal *palette, tb paneTab, alone bool) {
	if alone {
		ui.Row(c).Key("pane-tab:"+tb.key).Height(paneTabH).Gap(8).Padding(0, 8).AlignItems(ui.Center).
			Shrink(1).MinWidth(0).Children(func() {
			if tb.icon != nil {
				ui.Icon(c, tb.icon).Size(14, 14).TextColor(c.Theme().TextMuted).Shrink(0)
			}
			heading(c, tb.label, 13).SingleLine().Ellipsis("…").MaxWidth(180).Shrink(1).MinWidth(0)
			if tb.after != nil {
				tb.after()
			}
		})
		return
	}
	tip := tb.tip
	if tip == "" {
		tip = tb.label
	}
	tab := segmentCell(c, pal, "pane-tab:"+tb.key, tb.label, tb.on).Tooltip(tip).Shrink(1).MinWidth(0)
	if tb.configure != nil {
		tb.configure(tab)
	}
	if tb.close != nil {
		tab.Padding(0, 2, 0, 8)
	}
	closed := false
	tab.Children(func() {
		if tb.icon != nil {
			segmentIcon(c, tb.icon, tb.on)
		}
		name := segmentText(c, tb.label, tb.on).Ellipsis("…").MaxWidth(180).Shrink(1).MinWidth(0)
		if tb.loose {
			name.Italic()
		}
		if tb.after != nil {
			tb.after()
		}
		if tb.close != nil && smallIconButton(c, pal, icClose, tb.closeLabel).Shrink(0).Clicked() {
			closed = true
		}
	})
	switch {
	case closed:
		tb.close()
	case tab.Clicked() && tb.pick != nil:
		tb.pick()
	}
}

// paneBody is a pane's scrolling body: the pane's padding at its sides,
// paneInset under its last row so that row scrolls clear of the edge, and
// gap between the rows.
func paneBody(c *ui.Context, key string, gap float32, body func()) {
	ui.Scroll(c).Key(key).Grow(1).Children(func() {
		ui.Column(c).Padding(12, 16, paneInset).Gap(gap).Children(body)
	})
}

// paneOwn is a pane's own width: the one it was dragged to, else sidePanelW.
func paneOwn(w float32) float32 {
	if w == 0 {
		return sidePanelW
	}
	return w
}

// paneWide reports whether the sheet has room for a pane at rest beside the
// page's full column: a pane that shows by itself shows only there.
func (s *Shell) paneWide(c *ui.Context) bool {
	return s.sheetW(c) >= pageBodyW+sidePanelW+sideEdgeW
}

// chatGutter is the horizontal padding around a conversation column:
// cardGutter normally, tightened to 16 DIPs in narrow sheets so prose and
// banners wrap less.
func (s *Shell) chatGutter(c *ui.Context) float32 {
	if s.sheetW(c) < 640 {
		return 16
	}
	return cardGutter
}

// paneRoom bounds a docked pane's width: the least room it leaves the page
// beside it, and the widest a drag takes it.
type paneRoom struct{ conv, most float32 }

// paneRest is the room of every pane but the few that set their own.
var paneRest = paneRoom{conv: sideConv, most: sideColMax}

// paneDock lays the page's body with the pane docked at its right, own wide
// within the rules; a drag on the hairline between them sets *width.
func (s *Shell) paneDock(c *ui.Context, pal *palette, key string, width *float32, own float32, body, pane func()) {
	s.paneDockIn(c, pal, key, width, own, paneRest, body, pane)
}

// paneDockIn is paneDock within room.
func (s *Shell) paneDockIn(c *ui.Context, pal *palette, key string, width *float32, own float32, room paneRoom, body, pane func()) {
	col := max(sidePanelW, min(own, s.sheetW(c)-sideEdgeW-room.conv))
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(body)
		edge := ui.Box(c).Key(key + "-edge").Width(sideEdgeW).Shrink(0).Cursor(ui.CursorResizeEW)
		if edge.Hovered() || edge.Dragging() {
			edge.Background(pal.hairline)
		}
		if dx, _, ok := edge.Dragged(); ok {
			*width = max(sidePanelW, min(room.most, col-dx))
		}
		ui.Column(c).Key(key).Width(col).Shrink(0).MinHeight(0).Background(pal.content).
			BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(pane)
	})
}

// paneFloat is the pane over the page where the window has no room for it
// beside the page: hung under anchor, its switch in the title bar, the
// page's height, own wide within the window. A press outside it or Escape
// sets *open false.
func paneFloat(c *ui.Context, pal *palette, key string, anchor ui.Element, open *bool, own float32, pane func()) {
	w, h := c.Size()
	pw := max(sidePanelW, min(own, w-24))
	ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(anchor, ui.AnchorBottomRight, ui.AnchorTopRight).
			Margin(4, 0, 0, 0).Width(pw).Height(max(320, h-64-4-12)).Clip())
		ui.Column(c).Key(key).Grow(1).MinHeight(0).Children(pane)
	})
}

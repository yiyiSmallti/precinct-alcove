package shell

import (
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
)

// Small pieces shared by the window's panes.

// The window's frame: the gutters between the sidebar and the sheet over
// the window's ground, the sidebar's width and the sheet's radius.
const (
	gutter = 8
	sideW  = 256
	sheetR = 14
)

// The window's columns. colW is the one column a page reads in: the words,
// the work they did, the cards that ask something and the composer all
// start on its left edge and end on its right one, centered in the page.
// A block that brings its own width sits off that line, so the widths of a
// centered column are this token and no other (designlint reports the
// literals). wideW is the ceiling of a page that is not read down a column
// but fills the sheet with tables.
const (
	colW  float32 = 760
	wideW float32 = 1440
)

// fade eases a control's colors between rest, hover and chosen.
var fade = ui.ElementTransition{Duration: 140 * time.Millisecond, Colors: true}

// sheet lays a page on paper: opaque, rounded, edged by a hairline and
// lifted off the window's ground by a soft shadow. The edge is a card's: in
// the dark the paper sits a small step over the ground, and a divider's
// hairline left the sheet's edge to the shadow alone.
func sheet(pal *palette, e ui.Element) ui.Element {
	e.Background(pal.content).Radius(sheetR).Clip().Border(1, pal.edge)
	return castShadow(e, pal, shadowRest)
}

// listRow is a clickable row of a side list, highlighted when chosen or
// under the pointer; it reports a click.
func listRow(c *ui.Context, pal *palette, key, label string, sel bool, fn func()) bool {
	r := ui.Row(c).Key(key).Height(pal.rowH).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(fn)
	return r.Clicked()
}

// hintRow is a listRow whose page has a shortcut (⌘ and key): the
// tooltip says it.
func hintRow(c *ui.Context, pal *palette, key, label, shortcut string, sel bool, fn func()) bool {
	r := ui.Row(c).Key(key).Height(pal.rowH).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(shortcut).Transition(fade)
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(fn)
	return r.Clicked()
}

// navRow is a list row with an icon and a label.
func navRow(c *ui.Context, pal *palette, key string, ic *ui.SVG, label string, sel bool) bool {
	t := c.Theme()
	return listRow(c, pal, key, label, sel, func() {
		ui.Icon(c, ic).Size(15, 15).TextColor(t.TextMuted)
		ui.Text(c, label).FontSize(13).SingleLine().Grow(1).MinWidth(0)
	})
}

// toggle is a switch as ui.Switch draws it, but with its knob in the color
// that reads on the accent: ui.Switch's knob is always white, lost on a
// white track (the ink accent in the dark).
func toggle(c *ui.Context, on *bool) ui.Element {
	t := c.Theme()
	sw := ui.SwitchBase(c, on).Size(t.Space(9), t.Space(5)).Radius(t.Space(2.5))
	var to float32
	if *on {
		to = 1
	}
	pos := sw.Animate("knob", to, 140*time.Millisecond)
	sw.Background(t.Border.Mix(t.Text, 0.15).Mix(t.Accent, pos))
	sw.Draw(func(p *ui.Painter, r ui.Rect) {
		in := t.Space(0.5)
		d := r.H - 2*in
		knob := ui.Rect{X: r.X + in + pos*(r.W-r.H), Y: r.Y + in, W: d, H: d}
		p.Shadow(knob, d/2, 0, 1, 3, 0, black.Alpha(0.25))
		p.Fill(knob, white.Mix(t.AccentText, pos), d/2)
	})
	return sw
}

// glow is the light an accent casts under what it fills. The ink casts
// none: white light under a white button in the dark reads as a smudge,
// so it lays a plain shadow instead.
func glow(c *ui.Context, pal *palette, a float32) ui.Color {
	if pal.inkAccent {
		return black.Alpha(a * 0.6)
	}
	return c.Theme().Accent.Alpha(a)
}

// iconButton is a quiet square button showing an icon.
func iconButton(c *ui.Context, pal *palette, ic *ui.SVG, label string, on bool) ui.Element {
	t := c.Theme()
	b := ui.Row(c).Size(30, 30).AlignItems(ui.Center).Justify(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(label).Transition(fade)
	col := t.TextMuted
	switch {
	case on:
		b.Background(pal.selected)
		col = t.Text
	case b.Hovered():
		b.Background(pal.hover)
		col = t.Text
	}
	b.Children(func() { ui.Icon(c, ic).Size(16, 16).TextColor(col) })
	return b
}

// smallIconButton is a 22-DIP icon button beside a section's title.
func smallIconButton(c *ui.Context, pal *palette, ic *ui.SVG, label string) ui.Element {
	t := c.Theme()
	b := ui.Row(c).Size(22, 22).AlignItems(ui.Center).Justify(ui.Center).Radius(6).Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(label).Transition(fade)
	col := t.TextMuted
	if b.Hovered() {
		b.Background(pal.hover)
		col = t.Text
	}
	b.Children(func() { ui.Icon(c, ic).Size(14, 14).TextColor(col) })
	return b
}

// roundButton is the composer's circular send or stop button.
func roundButton(c *ui.Context, pal *palette, ic *ui.SVG, label string, ink, disabled bool) bool {
	t := c.Theme()
	bg, fg := pal.hover, t.Text
	if ink {
		bg, fg = accentFill(t).bg, accentFill(t).fg
		if disabled {
			// Off until there is something to send: an outline with its
			// arrow in the muted ink, lighter than any control beside it,
			// never a grey disc that outweighs them.
			bg, fg = ui.Color{}, t.TextMuted
		}
	}
	// design-value: 圆形按钮: 半径是边长的一半
	b := ui.Row(c).Size(32, 32).Radius(16).AlignItems(ui.Center).Justify(ui.Center).Label(label).Tooltip(label).Transition(fade)
	if ink && disabled {
		b.Border(1, pal.edge)
	}
	if !disabled {
		b.Cursor(ui.CursorPointer).Focusable()
		if ink {
			b.Shadow(0, 4, 12, -2, glow(c, pal, 0.45))
		}
		if b.Hovered() {
			if ink {
				bg = accentFill(t).hover
			} else {
				bg = pal.selected
			}
		}
	}
	b.Background(bg).Children(func() { ui.Icon(c, ic).Size(15, 15).TextColor(fg) })
	return !disabled && b.Clicked()
}

// dot is a small round status mark.
func dot(c *ui.Context, color ui.Color) {
	// design-value: 圆点: 半径是边长的一半
	ui.Box(c).Size(7, 7).Radius(3.5).Background(color).Shrink(0)
}

// sectionLabel is the small title over a group of a side list.
func sectionLabel(c *ui.Context, title string) {
	ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(c.Theme().TextMuted).Padding(12, 8, 4)
}

// sectionHead is a side list's group title with an action at its end; it
// reports a click on the action.
func sectionHead(c *ui.Context, pal *palette, title string, ic *ui.SVG, action string) bool {
	clicked := false
	ui.Row(c).Height(pal.rowH).Padding(12, 4, 0, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(c.Theme().TextMuted).Grow(1)
		if action != "" {
			clicked = smallIconButton(c, pal, ic, action).Clicked()
		}
	})
	return clicked
}

// The serif's sizes, one per kind of title: a page's name in its title
// bar, an opening's title, and the hero of a page with room for one. The
// serif is for these three and nothing else.
const (
	titlePage    float32 = 16
	titleOpening float32 = 22
	titleHero    float32 = 28
)

// serifTitle is text in the serif of titles: the one place its face,
// weight and spacing are set. Only a page's name (pageTitle), an opening
// (openingTitle) and a hero take it; everything titled inside a page is a
// heading.
func serifTitle(c *ui.Context, text string, size float32) ui.Element {
	return ui.Text(c, text).Font(displayFont).FontSize(size).FontWeight(600).LetterSpacing(0.3)
}

// The heading's sizes: a card's, a panel's or a dialog's title, and the
// name over a detail pane (a skill, an MCP server, an issue).
const (
	headingCard   float32 = 15
	headingDetail float32 = 20
)

// heading is a title inside a page, in the sans at the weight of titles:
// a card, a panel, a dialog, a section, a detail's name. The serif stays
// with the page's own name, so it reads as the one name on the page.
func heading(c *ui.Context, text string, size float32) ui.Element {
	return ui.Text(c, text).FontSize(size).FontWeight(600)
}

// panelTitle is a side panel's or a card's title on one line, cut with an
// ellipsis where it does not fit.
func panelTitle(c *ui.Context, text string) ui.Element {
	return heading(c, text, headingCard).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
}

// pageTitle is a page's name in its title bar, in the serif. Only
// pageHeader shows it: every page names itself there and nowhere else.
func pageTitle(c *ui.Context, text string) ui.Element {
	return serifTitle(c, text, titlePage).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
}

// crumb is a parent of a page in its header: where the page sits, and,
// with open, the way back to it.
type crumb struct {
	label string
	open  func()
}

// head is what a page's header shows, in the one order every page keeps:
// its mark, its parents, its name and what state it is in at the left, its
// actions at the right. A view switch (会话/终端, 待处理/任务) is an action.
type head struct {
	mark    func() // the page's mark: headIcon, or a face at headFace
	parents []crumb
	title   string
	tip     string // on the name: what the bar has no room for
	status  func() // right after the name: its state, its tags
	actions func() // at the right end
}

// headFace is the size of a face or a plugin's mark standing as a page's
// mark; headIcon draws an icon at the same footprint.
const headFace float32 = 20

func headIcon(c *ui.Context, ic *ui.SVG) {
	ui.Row(c).Size(headFace, headFace).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Icon(c, ic).Size(16, 16).TextColor(c.Theme().TextMuted)
	})
}

// pageHeader is every page's title bar: a task, a project, 看板, 自动化,
// settings, a plugin, a bot, an assistant. Parents and name are in the
// serif, the parents in the muted ink, so the trail reads as one title;
// the actions are buttons of the page's size (btnM) and icon buttons.
func pageHeader(c *ui.Context, pal *palette, h head) {
	topBar(c, pal, func() {
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			if h.mark != nil {
				ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(h.mark)
			}
			for _, p := range h.parents {
				pageCrumb(c, pal, p)
				ui.Text(c, "›").FontSize(titlePage).TextColor(pal.subtle).Shrink(0)
			}
			title := pageTitle(c, h.title)
			if h.tip != "" {
				title.Tooltip(h.tip)
			}
			if h.status != nil {
				ui.Row(c).Shrink(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(h.status)
			}
		})
		if h.actions != nil {
			ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(h.actions)
		}
	})
}

// headMeta is a line about the page beside its name in the header: where
// and by what it runs. It gives way first when the bar is narrow.
func headMeta(c *ui.Context, pal *palette, text string) {
	ui.Text(c, text).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(text)
}

// pageCrumb is a parent of the page in its header: the serif of its name in
// the muted ink, lit under the pointer when it leads back.
func pageCrumb(c *ui.Context, pal *palette, p crumb) {
	t := c.Theme()
	r := ui.Row(c).Key("crumb:" + p.label).Shrink(1).MinWidth(0).MaxWidth(240)
	ink := t.TextMuted
	if p.open != nil {
		r.Cursor(ui.CursorPointer).Focusable().Label(p.label).Transition(fade)
		if r.Hovered() {
			ink = t.Text
		}
	}
	r.Children(func() {
		pageTitle(c, p.label).TextColor(ink)
	})
	if p.open != nil && r.Clicked() {
		p.open()
	}
}

// openingTitle and openingBody are the two voices every opening speaks in:
// the new-task page, a bot's conversation, an assistant's introduction and a
// page with nothing in it yet. The title is the serif, the body one line of
// muted text at the size of reading; whichever of them a place needs, it
// takes it from here, so no opening invents a third size for itself.
func openingTitle(c *ui.Context, text string) ui.Element {
	return serifTitle(c, text, titleOpening).Padding(2, 0, 0)
}

func openingBody(c *ui.Context, text string) ui.Element {
	return ui.Text(c, text).FontSize(13.5).TextColor(c.Theme().TextMuted).MaxWidth(560).LineHeight(1.55)
}

// emptyState stands in for a page or list with nothing to show: an icon on
// a rounded square of its color, a title in the serif, a line on what will
// appear, and an optional action.
func emptyState(c *ui.Context, ic *ui.SVG, color ui.Color, title, body string, action func()) {
	ui.Column(c).Padding(48, 24).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Column(c).Size(56, 56).Radius(14).Background(color.Alpha(0.1)).AlignItems(ui.Center).Justify(ui.Center).Margin(0, 0, 4).Children(func() {
			ui.Icon(c, ic).Size(24, 24).TextColor(color)
		})
		openingTitle(c, title)
		if body != "" {
			openingBody(c, body).MaxWidth(400).TextAlign(ui.Center)
		}
		if action != nil {
			ui.Row(c).Padding(4, 0, 0).Children(action)
		}
	})
}

// emptyPage is an emptyState in the middle of what the page has left.
func emptyPage(c *ui.Context, ic *ui.SVG, color ui.Color, title, body string, action func()) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		emptyState(c, ic, color, title, body, action)
	})
}

// menuButton is a button opening a menu: text, and the arrow that says so.
func menuButton(c *ui.Context, pal *palette, key, text, label string, menu func(m *ui.Menu)) {
	btn := ui.Row(c).Key(key).Height(btnS.h).Padding(0, 8, 0, 8).Gap(4).AlignItems(ui.Center).Radius(radL).
		Border(1, pal.edge).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	if btn.Hovered() {
		btn.Background(pal.hover)
	}
	btn.Children(func() {
		ui.Text(c, text).FontSize(btnS.font)
		ui.Icon(c, icChevron).Size(12, 12).TextColor(c.Theme().TextMuted)
	})
	btn.PopoverMenuButton(menu)
}

// scrollFading is a page's scrolling body, fading out at its foot into
// what is pinned under it (the slips, the composer) while there is more
// below; track, if any, keeps where it is scrolled.
func scrollFading(c *ui.Context, pal *palette, track *ui.ScrollState, body func()) {
	fadingScroll(c, pal, track, func() ui.Element {
		sc := ui.Scroll(c).Grow(1)
		if track != nil {
			sc.TrackScroll(track)
		}
		sc.Children(body)
		return sc
	})
}

// fadingScroll is scrollFading around the scroll container build makes.
func fadingScroll(c *ui.Context, pal *palette, track *ui.ScrollState, build func() ui.Element) {
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		outer := fadeBlocks
		fadeBlocks = nil
		sc := build()
		blocks := fadeBlocks
		fadeBlocks = outer
		// Scrolled down, what goes under the title bar fades out rather
		// than being cut through a line of it: the one fade every scrolled
		// conversation has at its top, the task's and 看板's preview alike.
		// A block the edge cuts (a message's bubble, a line of words) is
		// hidden whole down to its foot, never left as a pale strip of itself.
		// A page following its foot asks for math.MaxFloat32 each frame:
		// only content that ran past the top in the last frame (MaxY) is
		// scrolled, else its first line would fade under a bar it does not
		// reach.
		if track != nil && track.Y > 0 && track.MaxY > 0 {
			edgeFadeH(c, pal.content, true, fadeH+cutCover(sc.LayoutBounds(), blocks))
		}
		if track != nil && track.MaxY > 0 && track.Y >= track.MaxY-1 {
			// At the end there is nothing below to fade into.
			return
		}
		edgeFade(c, pal.content, false)
	})
}

// fadeH is the height of a scroll's fade at its edges: a page's scroll pads
// its content by at least as much, so at either end nothing is under it.
const fadeH float32 = 24

// fadeBlocks are the blocks of the scroll being drawn (fadeBlock: a
// message's bubble, a paragraph, a step's row), as they were laid out the
// frame before: the scroll's top fade covers one its edge cuts.
var fadeBlocks []ui.Element

// fadeBlock marks e as a block the top fade of the scroll it is drawn in
// hides whole when the edge cuts it, and returns it.
func fadeBlock(e ui.Element) ui.Element {
	fadeBlocks = append(fadeBlocks, e)
	return e
}

// cutCover is how far down from the top of view a block its top edge cuts
// reaches, 0 when none is cut; a block that shows more than maxCover is left
// to the fade.
func cutCover(view ui.Rect, blocks []ui.Element) float32 {
	cover := float32(0)
	for _, b := range blocks {
		r := b.LayoutBounds()
		if r.H <= 0 || r.Y >= view.Y {
			continue
		}
		if below := r.Y + r.H - view.Y; below > 0 && below <= maxCover {
			cover = max(cover, below)
		}
	}
	return cover
}

// maxCover is the most of a cut block the top fade hides: a long message's
// bubble with more than this in sight fades like its words.
const maxCover float32 = 96

// edgeFade fades a scroll's top or foot into the surface bg it is on, so a
// row the edge goes through reads as more to scroll to, not as cut off.
func edgeFade(c *ui.Context, bg ui.Color, top bool) { edgeFadeH(c, bg, top, fadeH) }

// edgeFadeH is edgeFade h tall.
func edgeFadeH(c *ui.Context, bg ui.Color, top bool, h float32) {
	e := ui.Box(c).Absolute().Left(0).Right(0).Height(h).IgnoreInput(true)
	from, to := bg.Alpha(0), bg
	if top {
		e.Top(0)
		from, to = bg, bg.Alpha(0)
	} else {
		e.Bottom(0)
	}
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		// Taller than fadeH, the edge holds the ground solid and fades only
		// over the last fadeH: a sliver under the bar is hidden, not ghosted.
		solid := max(0, r.H-fadeH)
		band := r
		band.H = solid
		grad := r
		grad.H -= solid
		if top {
			grad.Y += solid
		} else {
			band.Y += r.H - solid
		}
		if solid > 0 {
			p.Fill(band, bg, 0)
		}
		p.FillGradient(grad, ui.LinearGradient{Angle: 180, From: from, To: to}, 0)
	})
}

// fadingPage is a page's scroll, faded at an edge only over what that edge
// hides: its content is padded by pagePadTop and pagePadFoot (pageColumn's
// own), and a fade is never taller than the rows past that padding the
// edge cuts. A page that fits has none, and scrolled to its end the last
// row stands whole above the padding.
//
// A card the foot cuts with little of it in sight (a setting's card under
// one that opened) is hidden whole down to the foot, as the top hides a
// cut message: a card shows whole or not at all, never its upper sliver.
func fadingPage(c *ui.Context, pal *palette, body func()) {
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		sc := ui.Scroll(c).Grow(1)
		trackSetting(c, sc)
		var inner ui.Element
		outer := pageCards
		pageCards = nil
		sc.Children(func() {
			inner = ui.Column(c)
			inner.Children(body)
		})
		blocks := pageCards
		pageCards = outer
		view := sc.LayoutBounds()
		if cut := footCut(view, blocks); cut > 0 {
			// The page ends on the gap above the card, in the paper: no
			// sliver of the card's edge, no fade over the card above it.
			ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(cut + 1).IgnoreInput(true).Background(pal.content)
			return
		}
		edgeFadesOver(c, pal.content, view, inner.LayoutBounds(), pagePadTop, pagePadFoot, fadeH)
	})
}

// pageCards are the cards of the page being drawn (pageCard), where the
// frame before laid them out: fadingPage's foot hides one it cuts.
var pageCards []ui.Rect

// pageCard marks e as a card of the page's column, and returns it.
func pageCard(e ui.Element) ui.Element {
	pageCards = append(pageCards, e.LayoutBounds())
	return e
}

// footCut is how much of a card the foot of view cuts shows above it, 0
// when none is cut or the one cut shows more than maxCover (the fade then
// says there is more of it).
func footCut(view ui.Rect, blocks []ui.Rect) float32 {
	foot := view.Y + view.H
	cut := float32(0)
	for _, r := range blocks {
		if r.H <= 0 || r.Y >= foot || r.Y+r.H <= foot {
			continue
		}
		if shown := foot - r.Y; shown <= maxCover {
			cut = max(cut, shown)
		}
	}
	return cut
}

// The padding a page's scrolling column keeps over its first row and under
// its last.
const (
	pagePadTop  float32 = 28
	pagePadFoot float32 = 64
)

// edgeFadesOver fades the edges of a scroll whose box was view and whose
// content box was content (the frame before) into bg: each edge only over
// the content past its padding (top, foot) that the edge hides, at most h.
func edgeFadesOver(c *ui.Context, bg ui.Color, view, content ui.Rect, top, foot, h float32) {
	if hid := view.Y - content.Y - top; hid > 0 {
		edgeFadeH(c, bg, true, min(h, hid))
	}
	footFadeOver(c, bg, view, content, foot, h)
}

// footFadeOver is edgeFadesOver at the foot alone.
func footFadeOver(c *ui.Context, bg ui.Color, view, content ui.Rect, foot, h float32) {
	if hid := content.Y + content.H - foot - (view.Y + view.H); hid > 0 {
		edgeFadeH(c, bg, false, min(h, hid))
	}
}

// pageColumn is a page's scrolling body on the sheet: a column of reading
// width in the middle, under the page's title in the serif and a line on
// what the page is for.
func pageColumn(c *ui.Context, pal *palette, title, about string, body func()) {
	fadingPage(c, pal, func() {
		ui.Column(c).Padding(pagePadTop, 40, pagePadFoot).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(16).Children(func() {
				// A page whose title bar names it has no title here.
				if title != "" || about != "" {
					ui.Column(c).Gap(4).Padding(0, 2, 4).Children(func() {
						if title != "" {
							serifTitle(c, title, titleHero)
						}
						if about != "" {
							ui.Text(c, about).FontSize(13).LineHeight(1.5).TextColor(c.Theme().TextMuted)
						}
					})
				}
				body()
			})
		})
	})
}

// columnPage is pageColumn without the title: one column of a page's own
// width, centered on the sheet, for a page whose head is in the title bar.
// A page that used to hold its column to the left left the sheet empty at
// its right, and at another width every page was a different measure.
func columnPage(c *ui.Context, pal *palette, width float32, body func()) {
	fadingPage(c, pal, func() {
		ui.Column(c).Padding(pagePadTop, 40, pagePadFoot).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(width).MaxWidthPercent(100).Gap(16).Children(body)
		})
	})
}

// formLabelW is a wide form row's name column: the names line up down a
// form, and each control starts right after them rather than at the far
// side of a wide page. A name longer than this wraps in its column.
const formLabelW float32 = 144

// formField is one row of a form, the same in settings, a plugin's own page
// and an automation's: its name and hint at the left, its control right
// after them. A row too narrow for both puts the name over the control,
// where the control is the width of the row; that is the same row, laid the
// other way, not a second kind. It returns the row so the caller can give it
// the padding and the hairline its container draws.
func formField(c *ui.Context, label, hint string, narrow bool, control func()) ui.Element {
	t := c.Theme()
	var e ui.Element
	if narrow {
		e = ui.Column(c).Gap(4)
		e.Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				nameAndHint(c, t, label, hint)
			})
			ui.Row(c).Grow(1).MinWidth(0).Children(control)
		})
		return e
	}
	e = ui.Row(c).Gap(16).AlignItems(ui.Start)
	e.Children(func() {
		ui.Column(c).Width(formLabelW).Shrink(0).Gap(2).Padding(4, 0, 0).Children(func() {
			nameAndHint(c, t, label, "")
		})
		// The hint goes under the control: beside it, in the name's narrow
		// column, a sentence would break every few words.
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).MinWidth(0).Children(control)
			nameAndHint(c, t, "", hint)
		})
	})
	return e
}

// nameAndHint is a form row's name, and the line that says what it means.
func nameAndHint(c *ui.Context, t *ui.Theme, label, hint string) {
	if label != "" {
		ui.Text(c, label).FontSize(13)
	}
	if hint != "" {
		ui.Text(c, hint).FontSize(11.5).TextColor(t.TextMuted)
	}
}

// narrowForm reports whether a form laid out in this context takes its rows
// stacked: a window too narrow for a name column and a control side by side.
func narrowForm(c *ui.Context) bool {
	w, _ := c.Size()
	return w < narrowWin
}

// cardHead is a card's title row: an icon, the title and what follows it.
func cardHead(c *ui.Context, pal *palette, ic *ui.SVG, title string, trailing func()) {
	t := c.Theme()
	ui.Row(c).Height(44).Padding(0, 8, 0, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Icon(c, ic).Size(14, 14).TextColor(t.TextMuted)
		ui.Text(c, title).FontSize(13).FontWeight(600).Grow(1).SingleLine()
		if trailing != nil {
			trailing()
		}
	})
}

// orphanless narrows paragraph e, its text in the theme's face at size,
// laid in a measure w wide (its column's width the frame before), where
// its last line would hold one Han glyph alone (with the punctuation that
// may not start a line): the whole paragraph rewraps a glyph or two
// shorter, so its last line carries a few glyphs. The words are not
// touched, so what is copied and found is what was written. mygo breaks
// lines greedily and has no balancing of its own.
func orphanless(c *ui.Context, e ui.Element, text string, size, w float32) ui.Element {
	if w <= 0 {
		return e
	}
	r := []rune(strings.TrimRightFunc(text, unicode.IsSpace))
	end := len(r)
	for end > 0 && unicode.IsPunct(r[end-1]) {
		end--
	}
	if end < 4 || !unicode.Is(unicode.Han, r[end-1]) || !unicode.Is(unicode.Han, r[end-2]) {
		return e
	}
	_, full := c.MeasureText(w, ui.Span{Text: string(r), Size: size})
	_, less := c.MeasureText(w, ui.Span{Text: string(r[:end-1]), Size: size})
	if full > less {
		e.MaxWidth(w - 2*size)
	}
	return e
}

package shell

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// The window's surfaces next to its buttons: cards, fields and tags. As
// buttons.go keeps one definition of a button in five levels, this keeps one
// of a card, one of a field and one of a tag, on one scale of corners, one of
// shadows and the same heights as the buttons beside them, so that a screen
// made of them does not drift card by card.
//
// A card is paper on paper, edged by a hairline, and it answers the pointer
// with its edge alone: no card carries a gradient, and no card moves when it
// is reached for. A field is the height of the button in its row, edged in a
// hairline that takes the theme's color while the keyboard is in it and 朱砂
// while what is in it is wrong. A tag is a word on a capsule of its color: the
// state tags lead with their mark, the quiet ones only have the faintest
// ground.

// The corners of the window's surfaces, one scale: radS for a word on a
// capsule, radM for a tag with a mark and a small control, radL for a field
// and a card's inside, radXL for a card and a panel over the page.
const (
	radS  float32 = 4
	radM  float32 = 6
	radL  float32 = 8
	radXL float32 = 12
)

// shadowLevel is how far a surface stands off the sheet: on it, resting on it
// like a card, or floating over the page like a menu or a toast.
type shadowLevel int

const (
	shadowNone  shadowLevel = iota
	shadowRest              // a card of the sheet
	shadowFloat             // a menu, a popover, a toast
)

// castShadow puts a surface at a level of the window's shadows.
func castShadow(e ui.Element, pal *palette, lv shadowLevel) ui.Element {
	switch lv {
	case shadowRest:
		return e.Shadow(0, 1, 2, 0, pal.shadow).Shadow(0, 8, 24, -10, pal.shadow)
	case shadowFloat:
		return e.Shadow(0, 12, 32, -6, pal.lift)
	}
	return e
}

// cardKind is what a card of the sheet is for.
type cardKind int

const (
	cardPlain cardKind = iota // a box of the sheet: paper on paper
	cardClick                 // a card that takes the pointer
	cardFloat                 // a card over the page: a popover, a menu, a toast
)

// cardBox is a box of the sheet: the one definition of a card in the window,
// paper on paper, a hairline edge and radXL corners, with no gradient. A card
// that takes the pointer answers with its edge and nothing else, so a page of
// them stays still; one that floats over the page stands off it.
func cardBox(c *ui.Context, pal *palette, kind cardKind) ui.Element {
	e := ui.Column(c).Radius(radXL).Border(1, pal.edge).Background(pal.card)
	switch kind {
	case cardClick:
		e.Cursor(ui.CursorPointer).Focusable().Transition(fade)
		if e.Hovered() || e.FocusVisible() {
			e.Border(1, c.Theme().Border)
		}
	case cardFloat:
		floatSurface(c, pal, e)
	}
	return e
}

// floatSurface gives an element the look of a card over the page: a menu, a
// popover, a toast. It takes what the framework hands over (a menu's panel, a
// popover's), which is why it is not a cardBox of its own.
func floatSurface(c *ui.Context, pal *palette, e ui.Element) ui.Element {
	e.Radius(radXL).Border(1, c.Theme().Border).Background(pal.content)
	return castShadow(e, pal, shadowFloat)
}

// fieldState is how a field reads. The keyboard's focus is the framework's
// own: a field in focus takes the theme's color on its edge whatever state it
// rests in, which is why fieldFocus is not passed to fieldLook.
type fieldState int

const (
	fieldRest     fieldState = iota
	fieldError               // 朱砂 on the edge: what is in it is wrong
	fieldDisabled            // the muted face of what cannot be typed into
)

// fieldLook gives a text control the window's one field: the height of the
// button in its row, radL corners, the room at its sides and the size of its
// words, on the state it is in.
func fieldLook(c *ui.Context, pal *palette, in ui.Element, sz btnSize, st fieldState) ui.Element {
	t := c.Theme()
	// The card's face and the card's edge: in the dark a field of the
	// page's paper sank into the card and its hairline was lost.
	bg, edge, fg := pal.card, pal.edge, t.Text
	switch st {
	case fieldError:
		edge, fg = t.Danger, t.Text
	case fieldDisabled:
		bg, edge, fg = pal.code, pal.edge, t.TextMuted
	}
	in.Height(sz.h).Radius(radL).Padding(0, 8).FontSize(sz.font)
	return in.Background(bg).Border(1, edge).TextColor(fg)
}

// textField is a field of one line at a rung of the button scale; it reports
// its own state as buttons do, and usable false is the muted field that takes
// no typing.
func textField(c *ui.Context, pal *palette, value *string, sz btnSize, usable bool) ui.Element {
	st := fieldRest
	if !usable {
		st = fieldDisabled
	}
	in := fieldLook(c, pal, ui.TextInput(c, value), sz, st)
	if !usable {
		in.Disabled(true)
	}
	return in
}

// badTextField is textField whose value is wrong: 朱砂 on its edge.
func badTextField(c *ui.Context, pal *palette, value *string, sz btnSize) ui.Element {
	return fieldLook(c, pal, ui.TextInput(c, value), sz, fieldError)
}

// areaField is textField of several lines: it grows with what is typed, so it
// takes the smallest height rather than a fixed one.
func areaField(c *ui.Context, pal *palette, value *string, sz btnSize, usable bool) ui.Element {
	st := fieldRest
	if !usable {
		st = fieldDisabled
	}
	t := c.Theme()
	bg, edge, fg := pal.content, pal.hairline, t.Text
	if st == fieldDisabled {
		bg, edge, fg = pal.code, pal.hairline, pal.subtle
	}
	in := ui.TextArea(c, value).Radius(radL).Padding(4, 8).FontSize(sz.font).MinHeight(sz.h)
	in.Background(bg).Border(1, edge).TextColor(fg)
	if !usable {
		in.Disabled(true)
	}
	return in
}

// tagGround is a tag's ground: its tone, faint, over the paper it lies on.
func tagGround(pal *palette, tone ui.Color) ui.Color {
	return tone.Alpha(0.12).Over(pal.content)
}

// tagInk is a tag's words: its tone, mixed toward the text until it reads at
// 4.5:1 on the ground it lies on, in either mode.
func tagInk(th *ui.Theme, pal *palette, tone ui.Color) ui.Color {
	ground := tagGround(pal, tone)
	ink := tone.Mix(th.Text, 0.25)
	for i := 0; i < 20 && contrast(ink, ground) < 4.5; i++ {
		ink = ink.Mix(th.Text, 0.1)
	}
	return ink
}

// tag is a quiet word beside a name: 组织, a version, a branch. It carries no
// color of its own, only the faintest ground.
func tag(c *ui.Context, pal *palette, text string) {
	ui.Text(c, text).FontSize(11).FontWeight(500).TextColor(c.Theme().TextMuted).
		Background(pal.selected).Padding(1, 8).Radius(radS).Shrink(0).SingleLine()
}

// markTag is a word on a capsule of a color that is not one of the palette's
// tones: a file's 新 or 改, a queue's 即将发送, a review's 批准.
func markTag(c *ui.Context, pal *palette, col ui.Color, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(10.5).FontWeight(600).Padding(1, 4).Radius(radS).Shrink(0).SingleLine().
		TextColor(tagInk(t, pal, col)).Background(col.Alpha(0.12))
}

// tagLabel is tag at the size of a row's aside, for a device's 中继 or 直连.
func tagLabel(c *ui.Context, pal *palette, text string) {
	ui.Text(c, text).FontSize(10.5).FontWeight(500).TextColor(pal.subtle).Shrink(0).SingleLine()
}

// toneTag is a word on a capsule of its tone, for a tag whose color carries
// a meaning: a state, a kind, a tone a plugin names.
func toneTag(c *ui.Context, pal *palette, tone string, text string) {
	t := c.Theme()
	col := toneColor(c, pal, tone)
	ui.Text(c, text).FontSize(11).FontWeight(500).Padding(1, 8).Radius(radS).SingleLine().Shrink(0).
		TextColor(tagInk(t, pal, col)).Background(col.Alpha(0.12))
}

// statusTag is a state as a word on a capsule tinted in its color, led by its
// mark, so that the state reads without color too.
func statusTag(c *ui.Context, pal *palette, m mark, text string) {
	t := c.Theme()
	col := markColor(c, pal, m)
	ui.Row(c).Height(tagH).Padding(0, 8, 0, 4).Gap(4).AlignItems(ui.Center).Radius(radM).
		Background(col.Alpha(0.12)).Shrink(0).Children(func() {
		stateMark(c, pal, m)
		ui.Text(c, tx(text)).FontSize(12).FontWeight(500).TextColor(tagInk(t, pal, col)).SingleLine()
	})
}

// tagH is the height a tag with a mark takes, so that a row of them lines up.
const tagH float32 = 22

// countInk is a count's words on its capsule: what reads on the color, mixed
// toward the text until it reaches 4.5:1.
func countInk(th *ui.Theme, color ui.Color) ui.Color {
	ink := onAccent(color)
	for i := 0; i < 20 && contrast(ink, color) < 4.5; i++ {
		ink = ink.Mix(th.Text, 0.1)
	}
	return ink
}

// countTag is a count in a capsule of its color; nothing at 0.
func countTag(c *ui.Context, color ui.Color, n int) {
	if n <= 0 {
		return
	}
	text := fmt.Sprint(n)
	if n > 99 {
		text = "99+"
	}
	ink := countInk(c.Theme(), color)
	ui.Text(c, text).FontSize(10.5).Bold().FontFeatures("tnum").TextColor(ink).
		Background(color).Padding(1, 4).Radius(radS).Shrink(0)
}

// unreadTag is a conversation's unread count in the sidebar.
func unreadTag(c *ui.Context, pal *palette, n int) { countTag(c, pal.running, n) }

// footChip is a chip of the composer's foot: a picker, a toggle, the model.
// The foot lies on paper, so a chip there answers with its ground alone and
// keeps the row's height, rather than carrying the edge a card would.
func footChip(c *ui.Context, pal *palette, key any, label string, on bool) ui.Element {
	t := c.Theme()
	e := ui.Row(c).Key(key).Height(footChipH).Padding(0, 8, 0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).
		Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	switch {
	case on:
		e.Background(t.Accent.Alpha(0.12))
	case e.Hovered():
		e.Background(pal.hover)
	}
	return e
}

// footChipH is the height of the composer's foot: a chip of it is the small
// button's height plus the room its chevron needs.
const footChipH float32 = 26

// chipButton is a tag that takes the pointer: a filter, a pick. It keeps the
// tag's corner and the small button's height, and answers with its ground and
// its edge alone.
// panelHeading is a section's name inside a popover: 模型, 思考强度, 上下文.
// One style wherever a panel has parts, so the parts read as parts.
func panelHeading(c *ui.Context, pal *palette, text string) {
	ui.Text(c, text).FontSize(11).FontWeight(600).TextColor(pal.subtle).Padding(4, 8, 2)
}

// crumbs is a title bar's path to the thing the page is about: each parent
// in the faint ink, the thing itself in bold, one separator between them,
// and the mark for the page standing before them all. Every page that sits
// under something says it the same way.

func chipButton(c *ui.Context, pal *palette, key any, label string, on bool) ui.Element {
	t := c.Theme()
	e := ui.Row(c).Key(key).Height(btnS.h).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).
		Border(1, pal.edge).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	switch {
	case on:
		e.Background(t.Accent.Alpha(0.12)).Border(1, t.Accent.Alpha(0.45)).Checked(true)
	case e.Hovered():
		e.Background(pal.hover)
	}
	return e
}

// segmentTrack is the groove a segmented control's choices sit in: one
// ground, its corners the field's, so the choices read as one control
// rather than as a row of tags.
func segmentTrack(c *ui.Context, pal *palette, key any, body func()) {
	ui.Row(c).Key(key).Height(btnS.h + 4).Padding(2).Gap(2).AlignItems(ui.Center).Radius(radL).
		Background(pal.btn).Shrink(0).Children(body)
}

// segment is one choice on a segmentTrack: the chosen one is raised on the
// track in the page's own paper. label is what the choice is called and
// text what it shows, which for a filter carries its count. It reports a
// click.
func segment(c *ui.Context, pal *palette, key any, label, text string, sel bool) bool {
	e := segmentCell(c, pal, key, label, sel)
	e.Children(func() { segmentText(c, text, sel) })
	return e.Clicked()
}

// segmentCell is a segment before what it shows: the window's one shape of
// a choice among several, wherever a page switches what it shows (a pane's
// tabs, a bot's panels, a setting's values, a plugin's pages). The caller
// fills it: segmentText, an icon, a count.
func segmentCell(c *ui.Context, pal *palette, key any, label string, sel bool) ui.Element {
	e := ui.Row(c).Key(key).Height(btnS.h).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).
		Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	switch {
	case sel && c.Theme().Dark:
		// Paper raised on the dark track reads as a hole in it: the chosen
		// one takes the lit wash and the card's edge, so it holds at a
		// glance against the dark ground.
		e.Background(pal.selected.Over(pal.card)).Border(1, pal.edge).Shadow(0, 1, 3, 0, pal.shadow)
	case sel:
		e.Background(pal.content).Shadow(0, 1, 3, 0, pal.shadow.Alpha(2.5))
	case e.Hovered():
		e.Background(pal.hover)
	}
	return e
}

// segmentText is a segment's words: bold in the text's ink when chosen,
// muted when not.
func segmentText(c *ui.Context, text string, sel bool) ui.Element {
	txt := ui.Text(c, text).FontSize(12).FontFeatures("tnum").SingleLine()
	if sel {
		txt.FontWeight(600)
	} else {
		txt.TextColor(c.Theme().TextMuted)
	}
	return txt
}

// segmentIcon is a segment's icon, in the ink of its words.
func segmentIcon(c *ui.Context, ic *ui.SVG, sel bool) {
	ink := c.Theme().TextMuted
	if sel {
		ink = c.Theme().Text
	}
	ui.Icon(c, ic).Size(14, 14).TextColor(ink).Shrink(0)
}

// segmentPick is a segmented control over labels, *cur the chosen one: a
// setting with a few values, a filter of a list. It reports a change.
func segmentPick(c *ui.Context, pal *palette, key, label string, cur *int, labels ...string) bool {
	changed := false
	segmentTrack(c, pal, key, func() {
		for i, l := range labels {
			if segment(c, pal, fmt.Sprint(key, ":", i), label+" "+l, l, *cur == i) && *cur != i {
				*cur, changed = i, true
			}
		}
	})
	return changed
}

// bareField is a field with no box of its own: a search in the head of a
// dialog, where the box around it is the dialog's.
func bareField(c *ui.Context, value *string, font float32) ui.Element {
	return ui.TextInput(c, value).Background(ui.Transparent).Border(0, ui.Transparent).Padding(0).FontSize(font)
}

// bareArea is bareField of several lines: the composer's words, inside the box
// the composer draws.
func bareArea(c *ui.Context, value *string, font float32, lines int) ui.Element {
	return ui.TextArea(c, value).Background(ui.Transparent).Border(0, ui.Transparent).Padding(0).FontSize(font).Lines(lines, 10).MinHeight(0)
}

// well is a box inside a card that holds code, a command's output or a
// picture of the window in miniature: the quiet ground, radL corners.
func well(c *ui.Context, pal *palette) ui.Element {
	return wellLook(pal, ui.Column(c))
}

// wellLook is well over an element the framework hands over, or a row.
func wellLook(pal *palette, e ui.Element) ui.Element {
	return e.Radius(radL).Border(1, pal.hairline).Background(pal.code)
}

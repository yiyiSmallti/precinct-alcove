package shell

import "github.com/egoist/mygo/ui"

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

// The corners of the window's surfaces, one scale: radM for a word on a
// capsule or a small control, radL for a field and a card's inside, radXL for
// a card and a panel over the page.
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
	e := ui.Column(c).Radius(radXL).Border(1, pal.hairline).Background(pal.content)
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
	bg, edge, fg := pal.content, pal.hairline, t.Text
	switch st {
	case fieldError:
		edge, fg = t.Danger, t.Text
	case fieldDisabled:
		bg, edge, fg = pal.code, pal.hairline, pal.subtle
	}
	in.Height(sz.h).Radius(radL).Padding(0, 10).FontSize(sz.font)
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
	in := ui.TextArea(c, value).Radius(radL).Padding(6, 10).FontSize(sz.font).MinHeight(sz.h)
	in.Background(bg).Border(1, edge).TextColor(fg)
	if !usable {
		in.Disabled(true)
	}
	return in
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

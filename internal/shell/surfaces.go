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

// well is a box inside a card that holds code, a command's output or a
// picture of the window in miniature: the quiet ground, radL corners.
func well(c *ui.Context, pal *palette) ui.Element {
	return wellLook(pal, ui.Column(c))
}

// wellLook is well over an element the framework hands over, or a row.
func wellLook(pal *palette, e ui.Element) ui.Element {
	return e.Radius(radL).Border(1, pal.hairline).Background(pal.code)
}

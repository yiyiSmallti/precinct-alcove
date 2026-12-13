package shell

import "github.com/egoist/mygo/ui"

// The window's buttons, in five levels after the Precinct design system:
// 主要 fills with the theme's color, and is the one thing a place is for;
// 次要 is an edge and no fill, for what stands beside it; 幽灵 has no face
// until the pointer is over it, for an action in passing, inside a row or
// a title bar; 危险 is 朱砂, for what removes, uninstalls or otherwise
// cannot be undone; and 禁用 is the muted face of what cannot be used now,
// which takes neither the pointer nor the focus.
//
// One place has one main action. A row or a card of a list holds none: its
// buttons are the small rung at most, and what removes stays the ghost
// level with 朱砂 words that show under the pointer, so a screen of rows
// does not read as a screen of red buttons. 危险 is kept for the step that
// really does it, once a dialog or a confirm asks.
//
// The sizes below are one scale of heights, corner radii, side paddings
// and text sizes, so that buttons line up wherever they stand: btnM for
// the buttons of a page, a dialog or a form, btnS for one inside a row or
// a slip.

// btnLevel is a button's level.
type btnLevel int

const (
	btnPrimary   btnLevel = iota // 主要: the theme's color, filled
	btnSecondary                 // 次要: an edge, no fill
	btnGhost                     // 幽灵: no face until hovered
	btnDanger                    // 危险: 朱砂, for what cannot be undone
	btnDisabled                  // 禁用: muted, and takes no click
)

// btnTint is what a ghost's words turn to under the pointer. It is not a
// level of its own: the face is still 幽灵's, and only the hover changes.
type btnTint int

const (
	tintNone   btnTint = iota
	tintDanger         // 朱砂 words and a 朱砂 wash under the pointer
)

// btnSize is one rung of the button scale: the height, the corner radius,
// the room at the sides and the size of the words.
type btnSize struct {
	h, r, padX, font float32
}

var (
	btnM = btnSize{h: 28, r: 7, padX: 12, font: 13} // a page's, a dialog's, a form's
	btnS = btnSize{h: 24, r: 6, padX: 9, font: 12}  // inside a row or a slip
)

// button is a button of a level.
func button(c *ui.Context, level btnLevel, label string) ui.Element {
	return pushButton(c, level, btnM, label, true, tintNone)
}

// smallButton is a button of a level inside a row or a slip.
func smallButton(c *ui.Context, level btnLevel, label string) ui.Element {
	return pushButton(c, level, btnS, label, true, tintNone)
}

// usableButton is button, in the disabled level while usable is false: a
// button that cannot be used now reports no click, takes no focus, and
// reads as what cannot be done.
func usableButton(c *ui.Context, level btnLevel, label string, usable bool) ui.Element {
	return pushButton(c, level, btnM, label, usable, tintNone)
}

// smallUsableButton is smallButton the same way.
func smallUsableButton(c *ui.Context, level btnLevel, label string, usable bool) ui.Element {
	return pushButton(c, level, btnS, label, usable, tintNone)
}

// removalButton is a button that removes something, inside a row: the 危险
// level, quiet in size (a 朱砂 wash, its edge and its words) so that what
// removes is seen for what it is before it is pressed.
func removalButton(c *ui.Context, label string) ui.Element {
	return pushButton(c, btnDanger, btnS, label, true, tintNone)
}

// removalButtonIf is removalButton, while it can be used.
func removalButtonIf(c *ui.Context, label string, usable bool) ui.Element {
	return pushButton(c, btnDanger, btnS, label, usable, tintNone)
}

// selectedButton is the face of what is already chosen: the same height,
// padding and corner as button's 次要, filled with a wash of the theme's
// color and written in it, so the slot does not change size or weight when
// it becomes the current one. It takes no press: what is chosen is not a
// thing to press.
func selectedButton(c *ui.Context, label string) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Height(btnM.h).Padding(0, btnM.padX).Radius(btnM.r).Label(label).Shrink(0)
	b.Background(t.Accent.Alpha(0.12)).Border(1, t.Accent.Alpha(0.45)).TextColor(t.Accent)
	b.Children(func() {
		ui.Text(c, label).FontSize(btnM.font).SingleLine()
	})
	return b
}

// styledLevel is the level of a plugin schema's button style: "primary",
// "danger", and the default one, which stands beside the main action. It
// is for the one place that may hold a main action: a form, a dialog, a
// page of its own. A row or a card takes rowButton or cardButton instead.
func styledLevel(style string) btnLevel {
	switch style {
	case "primary":
		return btnPrimary
	case "danger":
		return btnDanger
	}
	return btnSecondary
}

// rowButton is a schema's button inside a list row: the small rung, and
// never the fill a place keeps for its one main action.
func rowButton(c *ui.Context, style, label string, usable bool) ui.Element {
	return inlineButton(c, btnS, style, label, usable)
}

// cardButton is a schema's button at the foot of a card, as rowButton at
// the middle size.
func cardButton(c *ui.Context, style, label string, usable bool) ui.Element {
	return inlineButton(c, btnM, style, label, usable)
}

// chatCardButton is a card's button in a conversation. A card there is the
// whole place a decision is made in, so the action it leads with keeps 主要
// and the others sit beside it as 次要.
func chatCardButton(c *ui.Context, style, label string, usable bool) ui.Element {
	return pushButton(c, styledLevel(style), btnM, label, usable, tintNone)
}

// inlineButton is what a row or a card may show of a schema's styles: the
// main action reads as 次要 there, because a place's one 主要 is above
// them, and what removes keeps 危险's face.
func inlineButton(c *ui.Context, sz btnSize, style, label string, usable bool) ui.Element {
	if style == "danger" {
		return pushButton(c, btnDanger, sz, label, usable, tintNone)
	}
	return pushButton(c, btnSecondary, sz, label, usable, tintNone)
}

// dangerConfirm is which dangerous button, by key, waits for its second
// press. One button asks at a time: pressing another closes the question.
type dangerConfirm struct{ armed map[string]bool }

// waiting reports whether key's button asked already.
func (d *dangerConfirm) waiting(key string) bool { return d.armed[key] }

// press counts a click on key's button and reports whether it was the one
// that does it: the first press asks, the second acts.
func (d *dangerConfirm) press(key string) bool {
	if d.armed[key] {
		delete(d.armed, key)
		return true
	}
	d.armed = map[string]bool{key: true}
	return false
}

// close drops any question a dangerous button is asking.
func (d *dangerConfirm) close() { d.armed = nil }

// The wash of a 危险 button: 朱砂 at rest, a little deeper under the pointer,
// deeper still pressed, but always a wash rather than a fill, so that a row of
// them does not read as a row of red buttons.
const (
	dangerRest  float32 = 0.12
	dangerHover float32 = 0.16
	dangerPress float32 = 0.2
)

// dangerInk is 危险's words: 朱砂 mixed toward the text until they read at
// 4.5:1 on the deepest of the button's washes, over the ground that is hardest
// for them (石 in the light, a card in the dark). 朱砂 on its own is 4.5:1 on
// the rest wash and 3.4:1 pressed, which is why it is mixed.
func dangerInk(t *ui.Theme) ui.Color {
	ground := ui.Hex(lightNeutrals.ground)
	if t.Dark {
		ground = ui.Hex(darkNeutrals.card)
	}
	ink := t.Danger
	for i := 0; i < 20 && contrast(ink, t.Danger.Alpha(dangerPress).Over(ground)) < 4.5; i++ {
		ink = ink.Mix(t.Text, 0.04)
	}
	return ink
}

func pushButton(c *ui.Context, level btnLevel, sz btnSize, label string, usable bool, tint btnTint) ui.Element {
	return pushButtonBody(c, level, sz, label, usable, tint, func() {
		ui.Text(c, label).FontSize(sz.font).SingleLine()
	})
}

// pushButtonBody is pushButton with what it shows: its words, and the icon
// that stands beside them (a disclosure's chevron, a link's arrow).
func pushButtonBody(c *ui.Context, level btnLevel, sz btnSize, label string, usable bool, tint btnTint, body func()) ui.Element {
	t := c.Theme()
	if !usable {
		level = btnDisabled
	}
	b := ui.ButtonBase(c).Height(sz.h).Padding(0, sz.padX).Radius(sz.r).Label(label).Transition(fade)
	bg, fg, edge := ui.Transparent, t.Text, ui.Transparent
	var hover, press, hoverFg ui.Color
	hoverFg = fg
	switch level {
	case btnPrimary:
		bg, fg, hover, press = t.Accent, t.AccentText, t.AccentHover, t.AccentPressed
	case btnSecondary:
		edge, hover, press = t.Border, t.Surface, t.SurfacePressed
	case btnGhost:
		fg, hover, press, hoverFg = t.TextMuted, t.Surface, t.SurfacePressed, t.Text
		if tint == tintDanger {
			hover, press, hoverFg = t.Danger.Alpha(0.1), t.Danger.Alpha(0.16), dangerInk(t)
		}
	case btnDanger:
		ink := dangerInk(t)
		bg, edge, fg = t.Danger.Alpha(dangerRest), t.Danger.Alpha(0.4), ink
		hover, press, hoverFg = t.Danger.Alpha(dangerHover), t.Danger.Alpha(dangerPress), ink
	case btnDisabled:
		// Painted over what is behind it, then dimmed by the framework
		// for taking no press: a stronger ink keeps it readable.
		bg, fg, hoverFg = t.SurfacePressed, t.Text, t.Text
		b.Disabled(true)
	}
	if level != btnDisabled {
		b.Cursor(ui.CursorPointer)
		switch {
		case b.Pressed():
			bg, fg = press, hoverFg
		case b.Hovered():
			bg, fg = hover, hoverFg
		}
	}
	if bg.A > 0 {
		b.Background(bg)
	}
	if edge.A > 0 {
		b.Border(1, edge)
	}
	b.TextColor(fg)
	b.Children(body)
	return b
}

// disclosureButton is a small 幽灵 button whose words carry a chevron: it
// points down when what it names is open, and right when it is closed.
func disclosureButton(c *ui.Context, label string, open bool) ui.Element {
	rot := float32(-90)
	if open {
		rot = 0
	}
	return pushButtonBody(c, btnGhost, btnS, label, true, tintNone, func() {
		ui.Text(c, label).FontSize(btnS.font).SingleLine()
		ui.Icon(c, icChevron).Size(12, 12).Rotate(rot).TextColor(c.Theme().TextMuted).Shrink(0)
	})
}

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

// removalButton is a button that removes something, inside a row: the
// ghost level, its words and its wash 朱砂 only under the pointer, so that
// a list of rows stays quiet until you reach for one.
func removalButton(c *ui.Context, label string) ui.Element {
	return pushButton(c, btnGhost, btnS, label, true, tintDanger)
}

// removalButtonIf is removalButton, while it can be used.
func removalButtonIf(c *ui.Context, label string, usable bool) ui.Element {
	return pushButton(c, btnGhost, btnS, label, usable, tintDanger)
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

// inlineButton is what a row or a card may show of a schema's styles: the
// main action reads as 次要 there, and what removes reads as 幽灵, 朱砂
// only under the pointer.
func inlineButton(c *ui.Context, sz btnSize, style, label string, usable bool) ui.Element {
	if style == "danger" {
		return pushButton(c, btnGhost, sz, label, usable, tintDanger)
	}
	return pushButton(c, btnSecondary, sz, label, usable, tintNone)
}

func pushButton(c *ui.Context, level btnLevel, sz btnSize, label string, usable bool, tint btnTint) ui.Element {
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
			hover, press, hoverFg = t.Danger.Alpha(0.1), t.Danger.Alpha(0.16), t.Danger
		}
	case btnDanger:
		bg, edge, fg = t.Danger.Alpha(0.12), t.Danger.Alpha(0.4), t.Danger
		hover, press = t.Danger.Alpha(0.2), t.Danger.Alpha(0.3)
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
	b.Children(func() {
		ui.Text(c, label).FontSize(sz.font).SingleLine()
	})
	return b
}

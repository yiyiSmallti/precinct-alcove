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
	return pushButton(c, level, btnM, label, true)
}

// smallButton is a button of a level inside a row or a slip.
func smallButton(c *ui.Context, level btnLevel, label string) ui.Element {
	return pushButton(c, level, btnS, label, true)
}

// usableButton is button, in the disabled level while usable is false: a
// button that cannot be used now reports no click, takes no focus, and
// reads as what cannot be done.
func usableButton(c *ui.Context, level btnLevel, label string, usable bool) ui.Element {
	return pushButton(c, level, btnM, label, usable)
}

// styledLevel is the level of a plugin schema's button style: "primary",
// "danger", and the default one, which stands beside the main action.
func styledLevel(style string) btnLevel {
	switch style {
	case "primary":
		return btnPrimary
	case "danger":
		return btnDanger
	}
	return btnSecondary
}

func pushButton(c *ui.Context, level btnLevel, sz btnSize, label string, usable bool) ui.Element {
	t := c.Theme()
	if !usable {
		level = btnDisabled
	}
	b := ui.ButtonBase(c).Height(sz.h).Padding(0, sz.padX).Radius(sz.r).Label(label).Transition(fade)
	bg, fg, edge := ui.Transparent, t.Text, ui.Transparent
	var hover, press ui.Color
	switch level {
	case btnPrimary:
		bg, fg, hover, press = t.Accent, t.AccentText, t.AccentHover, t.AccentPressed
	case btnSecondary:
		edge, hover, press = t.Border, t.Surface, t.SurfacePressed
	case btnGhost:
		fg, hover, press = t.TextMuted, t.Surface, t.SurfacePressed
	case btnDanger:
		bg, edge, fg = t.Danger.Alpha(0.12), t.Danger.Alpha(0.4), t.Danger
		hover, press = t.Danger.Alpha(0.2), t.Danger.Alpha(0.3)
	case btnDisabled:
		// Painted over what is behind it, then dimmed by the framework
		// for taking no press: a stronger ink keeps it readable.
		bg, fg = t.SurfacePressed, t.Text
		b.Disabled(true)
	}
	if level != btnDisabled {
		b.Cursor(ui.CursorPointer)
		switch {
		case b.Pressed():
			bg = press
		case b.Hovered():
			bg = hover
			if level == btnGhost {
				fg = t.Text
			}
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

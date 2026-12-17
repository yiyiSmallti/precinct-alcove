package shell

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// The picker's colors are solid: the theme's accent is a color, not a film
// over the page, so there is no opacity to pick. The hues of the presets keep
// the 石青 series' depth, so a picked color sits with the institution colors
// rather than beside them.
const (
	accentSat float32 = 0.81
	accentVal float32 = 0.60
	accentHue         = 8 // how many hues the presets spread
)

// hueColor is the color of hue h at the presets' saturation and brightness.
func hueColor(h float32) ui.Color {
	return hsvColor(h, accentSat, accentVal)
}

// hsvColor is a color of hue h, from 0 to 360, saturation s and brightness v,
// both from 0 to 1, fully opaque.
func hsvColor(h, s, v float32) ui.Color {
	h = float32(math.Mod(float64(h), 360))
	if h < 0 {
		h += 360
	}
	c := v * s
	x := c * (1 - abs32(float32(math.Mod(float64(h)/60, 2))-1))
	var r, g, b float32
	switch {
	case h < 60:
		r, g = c, x
	case h < 120:
		r, g = x, c
	case h < 180:
		g, b = c, x
	case h < 240:
		g, b = x, c
	case h < 300:
		r, b = x, c
	default:
		r, b = c, x
	}
	m := v - c
	// design-value: 不透明: 主题色是一块颜色，没有透明度可挑
	return ui.Color{R: byte255(r + m), G: byte255(g + m), B: byte255(b + m), A: 255}
}

// hueOf is a color's hue, from 0 to 360; gray has none, and reads 0.
func hueOf(c ui.Color) float32 {
	r, g, b := float32(c.R)/255, float32(c.G)/255, float32(c.B)/255
	hi, lo := max(r, max(g, b)), min(r, min(g, b))
	d := hi - lo
	if d == 0 {
		return 0
	}
	var h float32
	switch hi {
	case r:
		h = 60 * float32(math.Mod(float64((g-b)/d), 6))
	case g:
		h = 60 * ((b-r)/d + 2)
	default:
		h = 60 * ((r-g)/d + 4)
	}
	if h < 0 {
		h += 360
	}
	return h
}

func byte255(v float32) uint8 {
	return uint8(math.Round(float64(max(0, min(1, v))) * 255))
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// accentPicker is the picker under the custom swatch: the hue across a bar
// and the color in hex. The presets are the theme's own swatches in the row
// above, so the panel adds no second palette.
func (s *Shell) accentPicker(c *ui.Context, pal *palette) {
	t := c.Theme()
	if s.prefs.hex == "" {
		s.prefs.hex = hexOf(s.prefs.custom)
	}
	ui.Column(c).Gap(t.Space(1.5)).Children(func() {
		s.hueBar(c, pal)
		ui.Row(c).Gap(t.Space(1)).AlignItems(ui.Center).Children(func() {
			// design-value: 圆点: 半径是边长的一半
			ui.Box(c).Size(18, 18).Radius(9).Shrink(0).Background(s.prefs.custom)
			f := textField(c, pal, &s.prefs.hex, btnS, true).Grow(1).MinWidth(0).Label(tx("颜色代码"))
			if f.Changed() {
				if col, ok := parseHex(s.prefs.hex); ok {
					s.pickAccent(col, hueOf(col))
				}
			}
		})
	})
}

// hueBar is the bar of hues across the picker, the chosen color's hue under
// a knob: a click or a drag along it picks. The knob travels inside the bar,
// its whole circle on the track, and stands where the color in hand is.
func (s *Shell) hueBar(c *ui.Context, pal *palette) {
	// design-value: 圆点: 半径是边长的一半
	bar := ui.Box(c).Key("accent-hue").Height(20).Radius(10).Shrink(0).Cursor(ui.CursorPointer).Focusable().Label(tx("色相"))
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		stops := make([]ui.GradientStop, 0, accentHue+1)
		for i := 0; i <= accentHue; i++ {
			stops = append(stops, ui.GradientStop{Color: hueColor(360 * float32(i) / accentHue), At: float32(i) / accentHue})
		}
		p.FillGradient(r, ui.LinearGradient{Angle: 90, Stops: stops}, r.H/2)
		// The knob's whole circle keeps on the track: it travels between the
		// two ends, in from each by its radius.
		r = ui.Rect{X: r.X + 10, Y: r.Y, W: max(0, r.W-20), H: r.H}
		x := r.X + r.W*hueOf(s.prefs.custom)/360
		p.Stroke(circle(x, r.Y+r.H/2, r.H/2), pal.content, 1.5, 2)
		fillDot(p, x, r.Y+r.H/2, 5, s.prefs.custom)
	})
	if bar.Dragging() || bar.Pressed() {
		if px, _, ok := bar.PointerPosition(); ok {
			b := bar.LayoutBounds()
			if px, w := px-(b.X+10), b.W-20; w > 0 {
				h := 360 * max(0, min(w, px)) / w
				if h != hueOf(s.prefs.custom) {
					s.pickAccent(hueColor(h), h)
				}
			}
		}
	}
}

// pickAccent sets the accent the user picked, and shows it in the settings at
// once; the window saves it when the picker closes.
func (s *Shell) pickAccent(col ui.Color, hue float32) {
	col.A = 255
	s.prefs.custom = col
	s.prefs.hue = hue
	s.prefs.hex = hexOf(col)
	s.settings.Appearance.Accent = hexOf(col)
	s.prefs.picked = true
}

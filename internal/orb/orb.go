// Package orb computes the thinking orbs: small dotted 3D figures, one per
// State, that animate while something works. It is a port of ThinkingOrbsKit,
// the Swift package of thinking-orbs in Libraries.dev
// (github.com/Jakubantalik/Libraries.dev, packages/thinking-orbs), under the
// MIT license in this directory.
//
// FrameAt gives the geometry of one instant in the orb's own pixel square:
// lines and dots in draw order, each with a grey and an alpha. The caller
// paints them, strokes the lines first, then fills the dots as circles, in
// the colour Ink gives. Time is engine time: seconds times Speed while
// animating, ReducedMotionT times Speed for the one still frame.
package orb

import "math"

// State is which animation to show.
type State int

// The states, in the order ThinkingOrbsKit lists them.
const (
	Working State = iota
	Searching
	Solving
	Listening
	Connecting
	Weaving
	Composing
	Breathing
	Shaping
	numStates
)

// Label is the accessibility label ThinkingOrbsKit gives the state.
func (s State) Label() string {
	switch s {
	case Working:
		return "Working…"
	case Searching:
		return "Searching…"
	case Solving:
		return "Solving…"
	case Listening:
		return "Listening…"
	case Connecting:
		return "Connecting…"
	case Weaving:
		return "Weaving…"
	case Composing:
		return "Composing…"
	case Breathing:
		return "Thinking…"
	case Shaping:
		return "Shaping…"
	}
	return ""
}

// Size is the side of the orb in points. The two sizes are separately tuned
// designs, each with its own dot count and speed, not one design scaled.
type Size int

// The tuned sizes.
const (
	Px64 Size = 64
	Px20 Size = 20
)

// Value is the side in points as a float, the unit of the frame's
// coordinates.
func (z Size) Value() float64 { return float64(z) }

// index is the size's slot in the preset tables.
func (z Size) index() int {
	switch z {
	case Px64:
		return 0
	case Px20:
		return 1
	}
	panic("orb: unknown size")
}

// ReducedMotionT is the instant, before Speed, of the still frame shown when
// motion is reduced or the orb is paused.
const ReducedMotionT = 0.6

// Speed is how many engine time units pass per second for the state at the
// size.
func Speed(s State, z Size) float64 { return resolved[s][z.index()].speed }

// Line is a stroked edge between two points.
type Line struct {
	X1, Y1, X2, Y2 float64
	// W is the stroke width.
	W float64
	// White is the ink, 0 the darkest; Ink mirrors it on dark themes.
	White float64
	A     float64
}

// Dot is a filled circle.
type Dot struct {
	X, Y float64
	// Z is the depth the dots are sorted by, far first.
	Z float64
	R float64
	// White is the ink, 0 the darkest; Ink mirrors it on dark themes.
	White float64
	A     float64
}

// Frame is one instant, ready to paint: Lines first, then Dots in order.
// FrameAt reuses its slices, so a Frame kept across calls does not allocate
// once it has grown.
type Frame struct {
	Lines []Line
	Dots  []Dot

	nodes  [][3]float64
	moves  []move
	amount []float64
}

// FrameAt fills f with the state's geometry at engine time t, for an orb of
// side z. Invisible marks are dropped, dot radii have their floor, and the
// dots are sorted far to near.
func FrameAt(s State, z Size, t float64, f *Frame) {
	p := &resolved[s][z.index()]
	f.Lines = f.Lines[:0]
	f.Dots = f.Dots[:0]
	size := z.Value()
	switch p.mode {
	case modeOrbits:
		frameOrbits(f, size, t, p.opts)
	case modeGlobe:
		frameGlobe(f, size, t, p.opts)
	case modeRubik:
		frameRubik(f, size, t, p.opts)
	case modeWave:
		frameWave(f, size, t, p.opts)
	case modeWeb:
		frameWeb(f, size, t, p.opts)
	case modeBraid:
		frameBraid(f, size, t, p.opts)
	case modeRibbon, modeRing:
		// Ring is ribbon's geometry with the faceOn option set.
		frameRibbon(f, size, t, p.opts)
	case modeMorph:
		frameMorph(f, size, t, p.opts)
	}
}

// Ink is the paint for a mark's white and alpha: an 8-bit grey, mirrored on
// a dark theme, quantised the way every ThinkingOrbs painter does so the
// platforms land on the same greys, and the alpha as given.
func Ink(white, alpha float64, dark bool) (gray uint8, a float64) {
	w := min(1, max(0, white))
	if dark {
		w = 1 - w
	}
	return uint8(math.Round(w * 255)), alpha
}

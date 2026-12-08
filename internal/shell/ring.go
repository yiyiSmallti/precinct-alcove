package shell

import (
	"math"
	"sort"
	"time"

	"github.com/egoist/mygo/ui"
)

// Index's ring: the mark at the foot of a conversation while she works,
// as tall as the text beside it, in the text's one ink. It plays four
// figures in turn, each for ringDwell seconds, A→B→C→D and round again:
//
//	A 星轨  three dots orbiting on concentric circles, 3:2:1, lining up now
//	        and then;
//	B 涟漪  a 3×3 grid a diagonal wave sweeps over;
//	C 陀螺  two arcs turning opposite ways, growing and shrinking;
//	D 聚散  eight dots on a circle, turning slowly, gathering and spreading.
//
// From one figure to the next (the last ringMorph seconds of one), the
// dots of the one (C's are the ends of its arcs) move round the center
// out to an even ring of as many dots as the larger figure has, then on
// from it to the places of the next, while the lines of the one (orbits,
// arcs) fade out, shrinking a little, and those of the next fade in,
// growing into place: halfway, the figure is that ring, so that it is
// regular all the way through. Thinking (or waiting) it plays the same figures,
// slower and paler. With reduced motion it is A, still.

// ringSize is the ring's side in DIPs, about the height of the text.
const ringSize = 16

// The ring's timing: how long a figure plays before it turns into the
// next, and how long that takes (its last ringMorph seconds), in real
// seconds whatever the pace.
const (
	ringDwell = 7.0
	ringMorph = 1.0
)

// Thinking, the figures move at ringThinkPace and are drawn at
// ringThinkInk of the ink.
const (
	ringThinkPace = 0.45
	ringThinkInk  = 0.6
)

// ringRate is, at each intensity (as effortLevels: the service's default,
// off, then the least to the most thinking), the pace the figures move at.
var ringRate = []float32{0.9, 0.8, 0.9, 1.0, 1.15}

// ringClock is how far Index's ring has gone: real seconds, which turn
// the figures, and motion, the figures' own time, which runs at the pace
// of the moment so that a change of pace never makes them jump.
type ringClock struct {
	at           time.Time
	real, motion float64
}

// tick runs the clock on to now, a quarter of a second at most since the
// last (the ring was hidden), the motion at rate; it returns both.
func (k *ringClock) tick(now time.Time, rate float32) (real, motion float64) {
	if !k.at.IsZero() {
		dt := min(max(now.Sub(k.at).Seconds(), 0), 0.25)
		k.real += dt
		k.motion += dt * float64(rate)
	}
	k.at = now
	return k.real, k.motion
}

// ringFrame is what a frame of the ring is drawn from.
type ringFrame struct {
	size         float32
	ink          ui.Color
	alpha        float32 // the ink's strength, 1 at work, less thinking
	rate         float32 // the pace the motion runs at
	still        bool    // reduced motion: A, held
	real, motion float64
}

// ringDot is a dot of a figure, relative to the ring's center, in units
// of its side.
type ringDot struct{ x, y, r, a float32 }

// ringLine is a line of a figure: a circle (a1-a0 a full turn) or an
// arc, of radius r and width w in units of the side, at alpha a.
type ringLine struct{ r, a0, a1, w, a float32 }

// ringFigure is a figure at a moment: its dots and its lines.
type ringFigure struct {
	dots  []ringDot
	lines []ringLine
}

// ringFigureAt is figure i (0 A … 3 D) at motion time t.
func ringFigureAt(i int, t float32) ringFigure {
	const full = 2 * math.Pi
	switch i {
	case 0: // A 星轨
		radii, sizes, speeds := [3]float32{0.18, 0.30, 0.42}, [3]float32{0.075, 0.063, 0.051}, [3]float32{3, 2, 1}
		f := ringFigure{dots: []ringDot{{0, 0, 0.04, 0.5}}}
		for k := range radii {
			a := -math.Pi/2 + speeds[k]*0.8*t
			f.dots = append(f.dots, ringDot{radii[k] * cosf(a), radii[k] * sinf(a), sizes[k], 1})
			f.lines = append(f.lines, ringLine{radii[k], 0, full, 0.035, 0.12})
		}
		return f
	case 1: // B 涟漪
		var f ringFigure
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				p := max(0, sinf(1.6*t-float32(i+j)*0.7))
				f.dots = append(f.dots, ringDot{float32(j-1) * 0.3, float32(i-1) * 0.3, 0.05 + 0.04*p, 0.25 + 0.75*p})
			}
		}
		return f
	case 2: // C 陀螺
		span := math.Pi * (0.5 + 0.35*sinf(1.1*t))
		var f ringFigure
		for _, arc := range [2]struct{ r, w float32 }{{0.38, 1.3}, {0.22, -1.82}} {
			mid := -math.Pi/2 + arc.w*t
			a0, a1 := mid-span/2, mid+span/2
			f.lines = append(f.lines, ringLine{arc.r, 0, full, 0.035, 0.12}, ringLine{arc.r, a0, a1, 0.09, 1})
			for _, a := range [2]float32{a0, a1} {
				f.dots = append(f.dots, ringDot{arc.r * cosf(a), arc.r * sinf(a), 0.045, 1})
			}
		}
		return f
	}
	// D 聚散
	rad := 0.24 + 0.14*(0.5+0.5*sinf(1.4*t))
	var f ringFigure
	for k := 0; k < 8; k++ {
		a := -math.Pi/2 + float32(k)*full/8 + 0.5*t
		f.dots = append(f.dots, ringDot{rad * cosf(a), rad * sinf(a), 0.06, 0.35 + 0.65*(0.5+0.5*sinf(2*t-0.3*float32(k)))})
	}
	return f
}

// paintRing paints a frame of Index's ring, centered in r.
func paintRing(p *ui.Painter, r ui.Rect, f ringFrame) {
	if f.still {
		paintRingFigure(p, r, f, ringFigureAt(0, 0.9), 1, 1)
		return
	}
	phase := math.Mod(f.real, 4*ringDwell)
	i := int(phase / ringDwell)
	t := float32(f.motion)
	from := ringFigureAt(i, t)
	into := phase - float64(i)*ringDwell - (ringDwell - ringMorph)
	if into <= 0 {
		paintRingFigure(p, r, f, from, 1, 1)
		return
	}
	k := float32(into / ringMorph)
	j := (i + 1) % 4
	to := ringFigureAt(j, t)
	// Which dot goes to which is settled as the figures stood when the
	// change began, so that it holds while they turn.
	t0 := t - float32(into)*f.rate
	fo, tord := angleOrder(ringFigureAt(i, t0).dots), angleOrder(ringFigureAt(j, t0).dots)
	n := max(len(from.dots), len(to.dots))
	// Halfway the dots stand as an even ring, turning slowly: the one's go
	// out to it in the first half, while its lines fade, shrinking a
	// little; in the second, the ring's go on to the next's places, while
	// its lines fade in, growing into place. Every dot moves round the
	// center (its angle and distance), never across it.
	spin := 0.5 * t
	if k < 0.5 {
		e := easeInOutCubic(k * 2)
		paintRingLines(p, r, f, from.lines, 1-e, 1-0.08*e)
		for s := 0; s < n; s++ {
			d := from.dots[fo[s*len(from.dots)/n]]
			paintRingDot(p, r, f, polarLerp(d, ringWay(s, n, spin), e), 1)
		}
		return
	}
	e := easeInOutCubic(k*2 - 1)
	paintRingLines(p, r, f, to.lines, e, 0.92+0.08*e)
	for s := 0; s < n; s++ {
		d := to.dots[tord[s*len(to.dots)/n]]
		paintRingDot(p, r, f, polarLerp(ringWay(s, n, spin), d, e), 1)
	}
}

// ringWay is the place of dot s of n on the even ring the dots pass
// through from one figure to the next.
func ringWay(s, n int, spin float32) ringDot {
	a := -math.Pi/2 + float32(s)/float32(n)*2*math.Pi + spin
	return ringDot{0.3 * cosf(a), 0.3 * sinf(a), 0.05, 0.8}
}

// polarLerp is the dot k of the way from a to b round the center: its
// angle the short way round, and its distance, size and ink, in step. A
// dot at the center takes the other's angle.
func polarLerp(a, b ringDot, k float32) ringDot {
	ra, rb := float32(math.Hypot(float64(a.x), float64(a.y))), float32(math.Hypot(float64(b.x), float64(b.y)))
	aa, ab := float32(math.Atan2(float64(a.y), float64(a.x))), float32(math.Atan2(float64(b.y), float64(b.x)))
	switch {
	case ra < 0.01:
		aa = ab
	case rb < 0.01:
		ab = aa
	}
	d := float32(math.Remainder(float64(ab-aa), 2*math.Pi))
	ang, rad := aa+d*k, lerp(ra, rb, k)
	return ringDot{rad * cosf(ang), rad * sinf(ang), lerp(a.r, b.r, k), lerp(a.a, b.a, k)}
}

// paintRingFigure paints a figure, its lines under its dots, at alpha a
// and scale s.
func paintRingFigure(p *ui.Painter, r ui.Rect, f ringFrame, fig ringFigure, a, s float32) {
	paintRingLines(p, r, f, fig.lines, a, s)
	for _, d := range fig.dots {
		paintRingDot(p, r, f, ringDot{d.x * s, d.y * s, d.r, d.a}, a)
	}
}

func paintRingLines(p *ui.Painter, r ui.Rect, f ringFrame, lines []ringLine, a, s float32) {
	if a <= 0.01 {
		return
	}
	cx, cy, w := r.X+r.W/2, r.Y+r.H/2, f.size
	for _, l := range lines {
		col := f.ink.Alpha(l.a * a * f.alpha)
		rad := l.r * w * s
		if l.a1-l.a0 >= 2*math.Pi-1e-3 {
			p.Stroke(ui.Rect{X: cx - rad, Y: cy - rad, W: 2 * rad, H: 2 * rad}, col, rad, l.w*w)
			continue
		}
		n := max(6, int((l.a1-l.a0)/0.12))
		pts := make([][2]float32, 0, n+1)
		for k := 0; k <= n; k++ {
			ang := l.a0 + (l.a1-l.a0)*float32(k)/float32(n)
			pts = append(pts, [2]float32{cx + rad*cosf(ang), cy + rad*sinf(ang)})
		}
		p.StrokePolyline(pts, l.w*w, col)
	}
}

func paintRingDot(p *ui.Painter, r ui.Rect, f ringFrame, d ringDot, a float32) {
	w := f.size
	fillDot(p, r.X+r.W/2+d.x*w, r.Y+r.H/2+d.y*w, d.r*w, f.ink.Alpha(d.a*a*f.alpha))
}

// angleOrder is the indexes of dots in order of their angle round the
// center from the top, clockwise, those at the center first.
func angleOrder(dots []ringDot) []int {
	key := func(d ringDot) float64 {
		if d.x*d.x+d.y*d.y < 1e-4 {
			return -1
		}
		return math.Mod(math.Atan2(float64(d.y), float64(d.x))+math.Pi/2+4*math.Pi, 2*math.Pi)
	}
	idx := make([]int, len(dots))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return key(dots[idx[a]]) < key(dots[idx[b]]) })
	return idx
}

func easeInOutCubic(x float32) float32 {
	x = clamp01(x)
	if x < 0.5 {
		return 4 * x * x * x
	}
	y := -2*x + 2
	return 1 - y*y*y/2
}

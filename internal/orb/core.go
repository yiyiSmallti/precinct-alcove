package orb

import (
	"cmp"
	"math"
	"slices"
)

// The math in this package follows ThinkingOrbsKit operation for operation,
// in float64 like the JavaScript it was first written in, so a frame matches
// the upstream golden vectors. JavaScript rounds every operation, while Go
// may fuse a product into the sum it feeds and round once, so every product
// that feeds a sum is written float64(a*b): that keeps the rounding, and
// with it the order of dots whose depths tie but for rounding noise, the
// same on every machine.

// hash is a deterministic hash in [0, 1).
func hash(a, b float64) float64 {
	h := float64(sin(float64(a*12.9898)+float64(b*78.233)) * 43758.5453)
	return h - math.Floor(h)
}

// vnoise is smooth value noise on a 2D lattice.
func vnoise(x, y float64) float64 {
	xi := math.Floor(x)
	yi := math.Floor(y)
	fx := x - xi
	fy := y - yi
	fx = fx * fx * (3 - float64(2*fx))
	fy = fy * fy * (3 - float64(2*fy))
	a := hash(xi, yi)
	b := hash(xi+1, yi)
	c := hash(xi, yi+1)
	d := hash(xi+1, yi+1)
	return a + float64((b-a)*fx) + float64((c-a)*fy) + float64((a-b-c+d)*fx*fy)
}

// fibDir is the i-th of n stable directions on the unit sphere, a Fibonacci
// lattice.
func fibDir(i, n int) (float64, float64, float64) {
	golden := math.Pi * (3 - math.Sqrt(5))
	y := 1 - (2*(float64(i)+0.5))/float64(n)
	rad := math.Sqrt(1 - float64(y*y))
	a := float64(i) * golden
	return float64(rad * cos(a)), y, float64(rad * sin(a))
}

// angleDelta is the shortest signed angle from b to a, in (-π, π].
func angleDelta(a, b float64) float64 {
	return math.Atan2(sin(a-b), cos(a-b))
}

func lerp(a, b, f float64) float64 { return a + float64((b-a)*f) }

func frac(x float64) float64 { return x - math.Floor(x) }

// projector spins a point about the vertical axis, tilts it towards the
// viewer and projects it orthographically into the frame.
type projector struct {
	st, ct, sy, cyw float64
	cx, cy, scale   float64
}

func newProjector(yaw, tilt, cx, cy, scale float64) projector {
	return projector{
		st: sin(tilt), ct: cos(tilt),
		sy: sin(yaw), cyw: cos(yaw),
		cx: cx, cy: cy, scale: scale,
	}
}

// at returns the frame x and y of the point, and its depth.
func (p *projector) at(x, y, z float64) (float64, float64, float64) {
	x1 := float64(x*p.cyw) + float64(z*p.sy)
	z1 := float64(-x*p.sy) + float64(z*p.cyw)
	y1 := float64(y*p.ct) - float64(z1*p.st)
	z2 := float64(y*p.st) + float64(z1*p.ct)
	return p.cx + float64(x1*p.scale), p.cy - float64(y1*p.scale), z2
}

// radiusScale shrinks radii tuned for a 300pt frame sub-linearly, so small
// orbs stay legible; a lower p shrinks them less.
func radiusScale(size, p float64) float64 {
	return math.Pow(size/300, p)
}

// finalize turns a mode's raw marks into a frame: marks too faint to see are
// dropped, dot radii get the mode's floor, and dots are sorted far to near.
// The sort is stable, as JavaScript's is, so dots at the same depth (every
// dot of shaping) keep the order they were made in.
func finalize(f *Frame, rMin float64) {
	n := 0
	for _, d := range f.Dots {
		if d.A >= 0.02 {
			d.R = max(rMin, d.R)
			f.Dots[n] = d
			n++
		}
	}
	f.Dots = f.Dots[:n]
	slices.SortStableFunc(f.Dots, func(a, b Dot) int { return cmp.Compare(a.Z, b.Z) })

	n = 0
	for _, l := range f.Lines {
		if l.A >= 0.02 {
			f.Lines[n] = l
			n++
		}
	}
	f.Lines = f.Lines[:n]
}

package orb

import "math"

// The morph mode draws shaping: a dotted outline cycling circle, triangle,
// square and back to circle. Each shape is a closed path parameterised by
// arc length, starting top centre and running clockwise. Every frame blends
// the two neighbouring paths, then lays the dots evenly along the blended
// outline.

func smoothE(x float64) float64 { return x * x * (3 - float64(2*x)) }

// polyPath is a closed polygon walked by arc length.
type polyPath struct {
	verts      [][2]float64
	segLengths []float64
	total      float64
}

func newPolyPath(verts [][2]float64) *polyPath {
	p := &polyPath{verts: verts}
	for i := range verts {
		a := verts[i]
		b := verts[(i+1)%len(verts)]
		l := math.Sqrt(float64((b[0]-a[0])*(b[0]-a[0])) + float64((b[1]-a[1])*(b[1]-a[1])))
		p.segLengths = append(p.segLengths, l)
		p.total += l
	}
	return p
}

// point is the point a fraction f of the way round the path.
func (p *polyPath) point(f float64) (float64, float64) {
	target := float64(f * p.total)
	i := 0
	for target > p.segLengths[i] && i < len(p.verts)-1 {
		target -= p.segLengths[i]
		i++
	}
	a := p.verts[i]
	b := p.verts[(i+1)%len(p.verts)]
	ff := 0.0
	if p.segLengths[i] != 0 {
		ff = min(1, target/p.segLengths[i])
	}
	return a[0] + float64((b[0]-a[0])*ff), a[1] + float64((b[1]-a[1])*ff)
}

// shape is the circle when poly is nil, else that polygon.
type shape struct{ poly *polyPath }

func (s shape) point(f float64) (float64, float64) {
	if s.poly == nil {
		a := -math.Pi/2 + float64(f*2*math.Pi)
		return float64(cos(a) * 0.24), float64(sin(a) * 0.24)
	}
	return s.poly.point(f)
}

var morphCycle = []shape{
	{},
	{newPolyPath([][2]float64{{0.0, -0.26}, {0.24, 0.16}, {-0.24, 0.16}})},
	// Five vertices, so the square's path also starts at top centre.
	{newPolyPath([][2]float64{{0, -0.2}, {0.2, -0.2}, {0.2, 0.2}, {-0.2, 0.2}, {-0.2, -0.2}})},
}

// morphN is the dot count for an icon density; the floor keeps sparse
// outlines possible without degenerating.
func morphN(d float64) int {
	return max(6, int(math.Round(34*d)))
}

// The hold and blend times are variables, not constants, so their sum is
// rounded in float64 as ThinkingOrbsKit rounds it.
var (
	morphHold  = 1.4
	morphBlend = 0.9
	morphSeg   = morphHold + morphBlend
)

// morphSamples is how many points measure the blended outline.
const morphSamples = 160

func frameMorph(f *Frame, size, t float64, o opts) {
	K := len(morphCycle)
	tc := math.Mod(t, morphSeg*float64(K))
	k := int(math.Floor(tc / morphSeg))
	local := tc - float64(float64(k)*morphSeg)
	m := 0.0
	if local > morphHold {
		m = smoothE((local - morphHold) / morphBlend)
	}
	sprd := o.get("spread", 1)

	// Blend the two shapes' paths at m, then measure the blended outline.
	pA := morphCycle[k]
	pB := morphCycle[(k+1)%K]
	const M = morphSamples
	var pts [M][2]float64
	for i := range M {
		fi := float64(i) / float64(M)
		ax, ay := pA.point(fi)
		bx, by := pB.point(fi)
		pts[i] = [2]float64{(ax + float64((bx-ax)*m)) * sprd, (ay + float64((by-ay)*m)) * sprd}
	}
	var L [M]float64
	total := 0.0
	for i := range M {
		a := pts[i]
		b := pts[(i+1)%M]
		l := math.Sqrt(float64((b[0]-a[0])*(b[0]-a[0])) + float64((b[1]-a[1])*(b[1]-a[1])))
		L[i] = l
		total += l
	}

	// The dot radius depends only on rDot; the count sets the gaps. A formed
	// shape breathes a little, all dots together.
	n := morphN(o.get("iconD", 1))
	re := o.get("rDot", 0.021) * 1.35 * sprd
	pulse := 1 + float64(0.02*sin(local*3.1))

	c2 := size / 2
	seg := 0
	acc := 0.0
	for k2 := range n {
		target := float64((float64(k2) / float64(n)) * total)
		for acc+L[seg] < target && seg < M-1 {
			acc += L[seg]
			seg++
		}
		a := pts[seg]
		b := pts[(seg+1)%M]
		ff := 0.0
		if L[seg] != 0 {
			ff = min(1, (target-acc)/L[seg])
		}
		x := (a[0] + float64((b[0]-a[0])*ff)) * pulse
		y := (a[1] + float64((b[1]-a[1])*ff)) * pulse
		f.Dots = append(f.Dots, Dot{
			X:     c2 + float64(x*size),
			Y:     c2 + float64(y*size),
			Z:     0,
			R:     max(0.35, re*size),
			White: 0.1,
			A:     1,
		})
	}
	finalize(f, o.get("rMin", 0.3))
}

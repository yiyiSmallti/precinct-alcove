package orb

import "math"

// The sphere-lattice modes: globe (searching), rubik (solving) and wave
// (listening).

// move is one quarter turn of rubik: the band of points whose coordinate on
// axis lies in [lo, hi) turns by ang.
type move struct {
	axis   int
	lo, hi float64
	ang    float64
}

// solveCycle sets how far each move has turned at time: quick eased moves
// scramble the sphere, then replay backwards so it clicks back to solved,
// rests, and repeats. It returns the move turning now, or -1 at rest.
func solveCycle(amount []float64, time float64, count int, slotDur, rest float64) int {
	cyc := float64(2*float64(count)*slotDur) + rest
	tc := math.Mod(time, cyc)
	for i := range amount {
		amount[i] = 0
	}
	active := -1
	if tc < 2*float64(count)*slotDur {
		slot := int(math.Floor(tc / slotDur))
		p := (tc - float64(float64(slot)*slotDur)) / slotDur
		cl := min(1, p/0.7)
		ep := 1 - math.Pow(1-cl, 3)
		if slot < count {
			for i := range slot {
				amount[i] = 1
			}
			amount[slot] = ep
			active = slot
		} else {
			u := 2*count - 1 - slot
			for i := range u {
				amount[i] = 1
			}
			amount[u] = 1 - ep
			active = u
		}
	}
	return active
}

// applyMoves turns the point through every move under way, and reports
// whether it lies in the band turning now.
func applyMoves(x, y, z float64, moves []move, amount []float64, active int) (float64, float64, float64, bool) {
	inActive := false
	for i, mv := range moves {
		if amount[i] <= 0 {
			continue
		}
		coord := z
		switch mv.axis {
		case 0:
			coord = x
		case 1:
			coord = y
		}
		if coord < mv.lo || coord >= mv.hi {
			continue
		}
		if i == active {
			inActive = true
		}
		a := mv.ang * amount[i]
		ca := cos(a)
		sa := sin(a)
		switch mv.axis {
		case 0:
			y2 := float64(y*ca) - float64(z*sa)
			z = float64(y*sa) + float64(z*ca)
			y = y2
		case 1:
			x2 := float64(x*ca) + float64(z*sa)
			z = float64(-x*sa) + float64(z*ca)
			x = x2
		default:
			x2 := float64(x*ca) - float64(y*sa)
			y = float64(x*sa) + float64(y*ca)
			x = x2
		}
	}
	return x, y, z, inActive
}

// makeMoves appends rubik's fixed sequence of count moves to moves.
func makeMoves(moves []move, count int) []move {
	for i := range count {
		axis := min(2, int(math.Floor(hash(float64(i), 2.3)*3)))
		lo := -1.0 + float64(0.5*float64(min(3, int(math.Floor(hash(float64(i), 5.9)*4)))))
		dir := -1.0
		if hash(float64(i), 7.7) < 0.5 {
			dir = 1
		}
		moves = append(moves, move{axis: axis, lo: lo, hi: lo + 0.5, ang: dir * math.Pi / 2})
	}
	return moves
}

// frameGlobe draws searching: a latitude and longitude field with a scan
// meridian sweeping across it, read as a swell in dot size.
func frameGlobe(f *Frame, size, t float64, o opts) {
	spin := 0.5
	cx := size / 2
	cy := size / 2
	radius := (size / 2) * 0.82
	tilt := 0.4 + float64(0.06*sin(t*0.35))
	pt := newProjector(t*spin, tilt, cx, cy, radius)
	// The scan sweeps relative to the spin; scanMul scales that rate.
	scan := float64(t * (spin + float64((1.7-spin)*o.get("scanMul", 1))))
	rs := radiusScale(size, o.get("rsPow", 0.6))
	dimBase := o.get("dimBase", 1)
	rBase := o.get("rBase", 0.6)
	rDepth := o.get("rDepth", 1.7)
	rBoost := o.get("rBoost", 1)
	inkFar := o.get("inkFar", 0.62)
	inkSpan := o.get("inkSpan", 0.54)

	latRings := int(o.get("latRings", 17))
	lonDensity := o.get("lonDensity", 44)
	for li := 0; li <= latRings; li++ {
		lat := -math.Pi/2 + float64((float64(li)/float64(latRings))*math.Pi)
		cosLat := cos(lat)
		sinLat := sin(lat)
		lonCount := max(1, int(math.Round(math.Abs(cosLat)*lonDensity)))
		for lj := range lonCount {
			lon := float64((float64(lj) / float64(lonCount)) * 2 * math.Pi)
			px, py, z := pt.at(cosLat*cos(lon), sinLat, cosLat*sin(lon))
			depth := (z + 1) / 2
			d := angleDelta(lon+float64(t*spin), scan)
			boost := math.Exp(-(d*d)/0.18) * max(0, z)
			f.Dots = append(f.Dots, Dot{
				X: px, Y: py, Z: z,
				R:     (rBase + float64(rDepth*depth) + float64(rBoost*boost)) * rs,
				White: inkFar - float64(inkSpan*depth),
				// A dimBase under 1 fades the dots the scan is not on, so
				// the meridian reads clearly.
				A: dimBase + float64((1-dimBase)*min(1, boost)),
			})
		}
	}
	finalize(f, o.get("rMin", 0.3))
}

// frameRubik draws solving: bands of a dotted sphere twist in quarter turns,
// scramble, then solve.
func frameRubik(f *Frame, size, t float64, o opts) {
	cx := size / 2
	cy := size / 2
	R := (size / 2) * 0.82
	pt := newProjector(t*0.55, 0.35+float64(0.1*sin(t*0.9)), cx, cy, R)
	rs := radiusScale(size, o.get("rsPow", 0.6))
	moveCount := int(o.get("moveCount", 14))
	f.moves = makeMoves(f.moves[:0], moveCount)
	f.amount = resize(f.amount, moveCount)
	active := solveCycle(f.amount, t, moveCount, 0.42, 1.2)
	rBase := o.get("rBase", 0.6)
	rDepth := o.get("rDepth", 1.7)
	rActive := o.get("rActive", 0.3)
	inkFar := o.get("inkFar", 0.62)
	inkSpan := o.get("inkSpan", 0.54)

	latRings := int(o.get("latRings", 15))
	lonDensity := o.get("lonDensity", 40)
	for li := 0; li <= latRings; li++ {
		lat := -math.Pi/2 + float64((float64(li)/float64(latRings))*math.Pi)
		cosLat := cos(lat)
		sinLat := sin(lat)
		lonCount := max(1, int(math.Round(math.Abs(cosLat)*lonDensity)))
		for lj := range lonCount {
			lon := (float64(lj) / float64(lonCount)) * 2 * math.Pi
			x, y, z, inActive := applyMoves(cosLat*cos(lon), sinLat, cosLat*sin(lon), f.moves, f.amount, active)
			px, py, zr := pt.at(x, y, z)
			depth := (zr + 1) / 2
			// The band being turned inks a touch darker, like a hand on it.
			grow, darken := 0.0, 0.0
			if inActive {
				grow, darken = rActive, 0.14
			}
			f.Dots = append(f.Dots, Dot{
				X: px, Y: py, Z: zr,
				R:     (rBase + float64(rDepth*depth) + grow) * rs,
				White: inkFar - float64(inkSpan*depth) - darken,
				A:     1,
			})
		}
	}
	finalize(f, o.get("rMin", 0.3))
}

// resize returns s with length n, reusing its storage when it can.
func resize(s []float64, n int) []float64 {
	if cap(s) < n {
		return make([]float64, n)
	}
	return s[:n]
}

// frameWave draws listening: a waveform rolls through the rings of a dotted
// sphere.
func frameWave(f *Frame, size, t float64, o opts) {
	cx := size / 2
	cy := size / 2
	// The undulation pulls the sphere inward, so the base 0.76 is scaled by
	// 1.15 to match the other lattice modes in size.
	R := (size / 2) * 0.874
	pt := newProjector(t*0.18, 0.38, cx, cy, 1)
	rs := radiusScale(size, o.get("rsPow", 0.6))
	rBase := o.get("rBase", 0.6)
	rDepth := o.get("rDepth", 1.7)

	rings := int(o.get("rings", 15))
	lonDensity := o.get("lonDensity", 40)
	for ri := 0; ri <= rings; ri++ {
		lat := -math.Pi/2 + float64((float64(ri)/float64(rings))*math.Pi)
		cosLat := cos(lat)
		sinLat := sin(lat)
		// Two waves at different tempi, so it never quite repeats.
		w := float64(0.62*sin(float64(t*2.1)-float64(float64(ri)*0.52))) +
			float64(0.38*sin(float64(t*1.27)+float64(float64(ri)*0.83)))
		rr := R * (0.88 + float64(0.105*w))
		lonCount := max(1, int(math.Round(math.Abs(cosLat)*lonDensity)))
		for lj := range lonCount {
			lon := (float64(lj) / float64(lonCount)) * 2 * math.Pi
			px, py, z := pt.at(cosLat*cos(lon)*rr, sinLat*rr, cosLat*sin(lon)*rr)
			depth := (z/R + 1) / 2
			crest := max(0, w)
			f.Dots = append(f.Dots, Dot{
				X: px, Y: py, Z: z,
				R:     (rBase + float64(rDepth*depth)) * (1 + float64(0.4*crest)) * rs,
				White: 0.66 - float64(0.56*depth) - float64(0.1*crest),
				A:     1,
			})
		}
	}
	finalize(f, o.get("rMin", 0.3))
}

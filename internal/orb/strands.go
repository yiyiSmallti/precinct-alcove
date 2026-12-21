package orb

import "math"

// The strand modes: braid (weaving), ribbon (composing) and ring
// (breathing).

// frameBraid draws weaving: three strands plait around a faint sphere.
func frameBraid(f *Frame, size, t float64, o opts) {
	cx := size / 2
	cy := size / 2
	R := (size / 2) * 0.76
	pt := newProjector(t*0.4, 0.3, cx, cy, 1)
	rs := radiusScale(size, o.get("rsPow", 0.6))

	ghostN := int(o.get("ghostN", 150))
	for i := range ghostN {
		dx, dy, dz := fibDir(i, ghostN)
		px, py, z := pt.at(dx*R, dy*R, dz*R)
		depth := (z/R + 1) / 2
		f.Dots = append(f.Dots, Dot{X: px, Y: py, Z: z, R: 0.8 * rs, White: 0.78, A: 0.1 + float64(0.22*depth)})
	}

	strandN := int(o.get("strandN", 52))
	turns := o.get("turns", 3)
	rBase := o.get("rBase", 1.2)
	rDepth := o.get("rDepth", 1.8)
	for s := range 3 {
		phase := float64((float64(s) / 3) * 2 * math.Pi)
		for i := range strandN {
			// u walks pole to pole, and the drift in time slides the whole
			// strand along.
			u := (float64(frac(float64(i)/float64(strandN)+float64(t*0.045))*2) - 1) * 0.96
			surf := math.Sqrt(max(0, 1-float64(u*u)))
			endFade := min(1, (1-math.Abs(u))/0.1)
			a := float64(u*math.Pi*turns) + phase
			// The strands breathe radially and trade places, the over and
			// under of a plait.
			weave := 1 + float64(0.075*sin(float64(u*math.Pi*turns*2)+float64(phase*2)+float64(t*0.8)))
			rr := surf * R * weave
			px, py, zr := pt.at(cos(a)*rr, u*R*weave, sin(a)*rr)
			depth := (zr/R + 1) / 2
			f.Dots = append(f.Dots, Dot{
				X: px, Y: py, Z: zr,
				R:     (rBase + float64(rDepth*depth)) * rs,
				White: 0.55 - float64(0.45*depth),
				A:     endFade * (0.45 + float64(0.55*depth)),
			})
		}
	}
	finalize(f, o.get("rMin", 0.3))
}

// frameRibbon draws composing: an undulating sash around a faint sphere.
// With the faceOn option it draws breathing instead: a circle facing the
// viewer whose radius undulates, so it reads as a ring slowly changing
// shape rather than a sash.
func frameRibbon(f *Frame, size, t float64, o opts) {
	cx := size / 2
	cy := size / 2
	R := (size / 2) * 0.78
	// spin scales the 3D tumble; at 0 the band's orientation is frozen and
	// only the travelling undulation moves.
	spin := o.get("spin", 1)
	camTilt := 0.3
	faceOn := o.get("faceOn", 0) != 0
	pt := newProjector(t*0.1*spin, camTilt, cx, cy, 1)
	rs := radiusScale(size, o.get("rsPow", 0.6))

	ghostN := int(o.get("ghostN", 150))
	if ghostN > 0 {
		for i := range ghostN {
			dx, dy, dz := fibDir(i, ghostN)
			px, py, z := pt.at(dx*R, dy*R, dz*R)
			depth := (z/R + 1) / 2
			f.Dots = append(f.Dots, Dot{X: px, Y: py, Z: z, R: 0.8 * rs, White: 0.78, A: 0.1 + float64(0.22*depth)})
		}
	}

	// The band's plane precesses, unless spin is 0. The projection squashes
	// the band vertically by cos(ta + camTilt); face-on sets ta to -camTilt
	// so that is 1 and the band is a true circle, not ribbon's ellipse.
	ya := t * 0.24 * spin
	ta := 0.55 + float64(0.3*sin(t*0.18)*spin)
	if faceOn {
		ta = -camTilt
	}
	ux := cos(ya)
	uy := 0.0
	uz := sin(ya)
	vx := -uz * sin(ta)
	vy := cos(ta)
	vz := ux * sin(ta)
	// The plane's normal, u × v.
	nx := float64(uy*vz) - float64(uz*vy)
	ny := float64(uz*vx) - float64(ux*vz)
	nz := float64(ux*vy) - float64(uy*vx)

	// Face-on lobes swell past R, so the base radius is pulled in by most of
	// the wobble's amplitude: the outline stays inside the frame however far
	// the shape is pushed.
	wobMul := o.get("wobMul", 1)
	wobAmp := 0.23 * wobMul
	baseR := R
	if faceOn {
		baseR = R / (1 + float64(0.85*wobAmp))
	}

	baseLanes := o.get("lanes", 5)
	segs := int(o.get("segs", 88))
	lanes := max(1, int(math.Round(baseLanes*o.get("bandMul", 1))))
	rBase := o.get("rBase", 1.1)
	rDepth := o.get("rDepth", 1.7)
	for w := range lanes {
		laneOff := float64((float64(w) - float64(lanes-1)/2) * 0.075)
		edge := math.Abs(float64(w)-float64(lanes-1)/2) / max(1, float64(lanes-1)/2)
		for k := range segs {
			a := (float64(k) / float64(segs)) * 2 * math.Pi
			// Two waves travel along the band; wobMul scales them, and 0 is
			// a clean band.
			wob := float64((float64(0.16*sin(float64(a*3)-float64(t*1.7)+float64(float64(w)*0.22))) +
				float64(0.07*sin(float64(a*5)+float64(t*1.1)))) * wobMul)
			// Pushed along the normal, the wobble is undone when the point
			// is put back on the sphere, so the ribbon's outline stays at R
			// and dots only ever move inward. Face-on changes the radius in
			// the plane instead, so lobes really swell and pinch.
			radial := 1.0
			off := laneOff + wob
			if faceOn {
				radial = 1 + wob
				off = laneOff
			}
			ca, sa := cos(a), sin(a)
			x := float64(ux*ca) + float64(vx*sa) + float64(nx*off)
			y := float64(uy*ca) + float64(vy*sa) + float64(ny*off)
			z := float64(uz*ca) + float64(vz*sa) + float64(nz*off)
			l := math.Sqrt(float64(x*x) + float64(y*y) + float64(z*z))
			rr := baseR * radial
			px, py, zr := pt.at((x/l)*rr, (y/l)*rr, (z/l)*rr)
			depth := (zr/R + 1) / 2
			f.Dots = append(f.Dots, Dot{
				X: px, Y: py, Z: zr,
				R:     (rBase + float64(rDepth*depth)) * (1 - float64(0.25*edge)) * rs,
				White: 0.52 - float64(0.44*depth) + float64(0.18*edge),
				A:     0.4 + float64(0.6*depth),
			})
		}
	}
	finalize(f, o.get("rMin", 0.3))
}

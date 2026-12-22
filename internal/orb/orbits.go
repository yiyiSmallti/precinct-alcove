package orb

import "math"

// frameOrbits draws working: particles running on tilted circular orbits,
// each orbit a faint ghost path, with no nucleus.
func frameOrbits(f *Frame, size, t float64, o opts) {
	cx := size / 2
	cy := size / 2
	R := (size / 2) * 0.82
	pt := newProjector(t*0.12, 0.3, cx, cy, 1)
	rs := radiusScale(size, o.get("rsPow", 0.6))

	orbitN := int(o.get("orbitN", 12))
	ghostN := int(o.get("ghostN", 40))
	particles := int(o.get("particles", 3))
	ghostR := o.get("ghostR", 0.9)
	ghostA := o.get("ghostA", 0.5)
	partR := o.get("partR", 1.2)
	partRDepth := o.get("partRDepth", 1.6)

	for orb := range orbitN {
		h1 := hash(float64(orb), 1.7)
		h2 := hash(float64(orb), 5.2)
		h3 := hash(float64(orb), 8.9)
		ro := R * (0.45 + float64(0.52*h1))
		th := h1 * 2 * math.Pi
		phi := math.Acos(float64(2*h2) - 1)
		// The orbit plane's basis u and v, both perpendicular to its normal n.
		nx := sin(phi) * cos(th)
		ny := cos(phi)
		nz := sin(phi) * sin(th)
		ux := -ny
		uy := nx
		uz := 0.0
		ul := max(1e-6, math.Sqrt(float64(ux*ux)+float64(uy*uy)))
		ux /= ul
		uy /= ul
		vx := float64(ny*uz) - float64(nz*uy)
		vy := float64(nz*ux) - float64(nx*uz)
		vz := float64(nx*uy) - float64(ny*ux)
		dir := -1.0
		if h3 > 0.5 {
			dir = 1
		}
		speed := (0.25 + float64(0.55*h3)) * dir

		for k := range ghostN {
			a := (float64(k) / float64(ghostN)) * 2 * math.Pi
			ca, sa := cos(a), sin(a)
			px, py, z := pt.at(
				(float64(ux*ca)+float64(vx*sa))*ro,
				(float64(uy*ca)+float64(vy*sa))*ro,
				(float64(uz*ca)+float64(vz*sa))*ro,
			)
			depth := (z/ro + 1) / 2
			f.Dots = append(f.Dots, Dot{
				X: px, Y: py, Z: z,
				R:     ghostR * rs,
				White: 0.72,
				A:     ghostA * (0.4 + float64(0.6*depth)),
			})
		}
		for m := range particles {
			a := float64(t*speed) + float64((float64(m)/float64(particles))*2*math.Pi) + float64(h2*6)
			ca, sa := cos(a), sin(a)
			px, py, z := pt.at(
				(float64(ux*ca)+float64(vx*sa))*ro,
				(float64(uy*ca)+float64(vy*sa))*ro,
				(float64(uz*ca)+float64(vz*sa))*ro,
			)
			depth := (z/ro + 1) / 2
			f.Dots = append(f.Dots, Dot{
				X: px, Y: py, Z: z,
				R:     (partR + float64(partRDepth*depth)) * rs,
				White: 0.3 - float64(0.22*depth),
				A:     1,
			})
		}
	}
	finalize(f, o.get("rMin", 0.3))
}

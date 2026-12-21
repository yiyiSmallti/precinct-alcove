package orb

import "math"

// frameWeb draws connecting: nodes drift on a sphere under slow value noise,
// any pair closer than thr is joined by an edge, and bright packets run
// between node pairs picked again every so often.
func frameWeb(f *Frame, size, t float64, o opts) {
	cx := size / 2
	cy := size / 2
	R := (size / 2) * 0.8 * o.get("spread", 1)
	// The projector carries the radius as its scale, so node vectors stay
	// unit length and the distances below are on the unit sphere.
	pt := newProjector(t*0.12, 0.32, cx, cy, R)
	rs := radiusScale(size, o.get("rsPow", 0.6))

	nodeN := int(o.get("nodeN", 30))
	thr := o.get("thr", 0.72)
	nodeR := o.get("nodeR", 1.4)
	nodeRDepth := o.get("nodeRDepth", 1.8)
	lineW := o.get("lineW", 0.8)

	// Nodes sit on the Fibonacci lattice, wander under noise, and are put
	// back on the surface.
	nodes := f.nodes[:0]
	for i := range nodeN {
		dx, dy, dz := fibDir(i, nodeN)
		x := dx + float64(0.3*(vnoise(float64(float64(i)*0.31)+9, float64(t*0.24))-0.5)*2)
		y := dy + float64(0.3*(vnoise(float64(float64(i)*0.53)+27, float64(t*0.21))-0.5)*2)
		z := dz + float64(0.3*(vnoise(float64(float64(i)*0.77)+55, float64(t*0.27))-0.5)*2)
		l := math.Sqrt(float64(x*x) + float64(y*y) + float64(z*z))
		nodes = append(nodes, [3]float64{x / l, y / l, z / l})
	}
	f.nodes = nodes

	// Edges join close neighbours, fading with distance and depth.
	for i := range nodeN {
		for j := i + 1; j < nodeN; j++ {
			dx := nodes[i][0] - nodes[j][0]
			dy := nodes[i][1] - nodes[j][1]
			dz := nodes[i][2] - nodes[j][2]
			dist := math.Sqrt(float64(dx*dx) + float64(dy*dy) + float64(dz*dz))
			if dist >= thr {
				continue
			}
			x1, y1, z1 := pt.at(nodes[i][0], nodes[i][1], nodes[i][2])
			x2, y2, z2 := pt.at(nodes[j][0], nodes[j][1], nodes[j][2])
			depth := ((z1+z2)/2 + 1) / 2
			f.Lines = append(f.Lines, Line{
				X1: x1, Y1: y1, X2: x2, Y2: y2,
				W:     max(0.6, lineW*rs),
				White: 0.42,
				A:     (1 - dist/thr) * (0.3 + float64(0.55*depth)),
			})
		}
	}

	for i := range nodeN {
		px, py, z := pt.at(nodes[i][0], nodes[i][1], nodes[i][2])
		depth := (z + 1) / 2
		pulse := 1 + float64(0.25*sin(float64(t*1.4)+float64(float64(i)*2.7)))
		f.Dots = append(f.Dots, Dot{
			X: px, Y: py, Z: z,
			R:     (nodeR + float64(nodeRDepth*depth)) * pulse * rs,
			White: 0.55 - float64(0.45*depth),
			A:     1,
		})
	}

	// Signals are dark packets running from one node to another.
	signals := int(o.get("signals", 5))
	for s := range signals {
		run := float64(t*0.55) + float64(float64(s)*7.31)
		seg := math.Floor(run)
		a := int(math.Floor(hash(seg, float64(float64(s)*3.1)+1.7) * float64(nodeN)))
		b := int(math.Floor(hash(seg, float64(float64(s)*5.7)+4.2) * float64(nodeN)))
		if a == b {
			continue
		}
		fr := frac(run)
		x := lerp(nodes[a][0], nodes[b][0], fr)
		y := lerp(nodes[a][1], nodes[b][1], fr)
		z := lerp(nodes[a][2], nodes[b][2], fr)
		l := max(1e-6, math.Sqrt(float64(x*x)+float64(y*y)+float64(z*z)))
		px, py, zr := pt.at(x/l, y/l, z/l)
		depth := (zr + 1) / 2
		f.Dots = append(f.Dots, Dot{
			X: px, Y: py, Z: zr,
			R:     (float64(nodeR*1.5) + float64(nodeRDepth*depth)) * rs,
			White: 0.05,
			A:     0.5 + float64(0.5*depth),
		})
	}

	finalize(f, o.get("rMin", 0.3))
}

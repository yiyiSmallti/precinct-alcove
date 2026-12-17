package shell

import (
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (g *replyFlow) touches(e flowLink, node int) bool {
	return node < 0 || e.from == node || e.to == node
}

func (g *replyFlow) details(node int) string {
	var lines []string
	for _, e := range g.edges {
		if !g.touches(e, node) {
			continue
		}
		arrow := " → "
		if e.label != "" {
			arrow = " → " + e.label + " → "
		}
		lines = append(lines, g.names[e.from]+arrow+g.names[e.to])
	}
	if len(lines) == 0 {
		return g.names[node]
	}
	return strings.Join(lines, "\n")
}

// flowAt is a point on the flow's two axes: main with the arrows, cross
// across them.
type flowAt struct{ main, cross float32 }

// screen turns a point on the axes into one in the canvas.
func (g *replyFlow) screen(p flowAt) (x, y float32) {
	m := p.main
	if g.reverse {
		m = g.span - m
	}
	if g.horizontal {
		return m, p.cross
	}
	return p.cross, m
}

// extent is a node's half size along the main axis and across it.
func (g *replyFlow) extent(n flowItem) (main, cross float32) {
	if g.horizontal {
		return n.w / 2, n.h / 2
	}
	return n.h / 2, n.w / 2
}

// route is an edge's way, all of it along the two axes: where it starts,
// the corners it turns at and where it ends, and the point its label sits
// on. A decision's branch leaves from the diamond's side corner toward its
// side, so 是 and 否 part at the decision itself. The label sits on a
// stretch that is the edge's own, where it parts from its siblings, so two
// branches never put their words on one shared line.
func (g *replyFlow) route(e flowLink) (pts []flowAt, label flowAt) {
	a, b := g.nodes[e.from], g.nodes[e.to]
	am, ac := g.extent(a)
	bm, bc := g.extent(b)
	if e.back {
		lane := g.backLane
		start := flowAt{a.main, a.cross + ac}
		end := flowAt{b.main, b.cross + bc}
		if e.from == e.to {
			start.main -= am / 2
			end.main += am / 2
		}
		pts = []flowAt{start, {start.main, lane}, {end.main, lane}, end}
		return pts, flowAt{(start.main + end.main) / 2, lane}
	}
	var stops []flowAt
	for k, c := range e.via {
		stops = append(stops, flowAt{g.mainAt(a.rank + 1 + k), c})
	}
	stops = append(stops, flowAt{b.main - bm, b.cross})
	pts = []flowAt{{a.main + am, a.cross}}
	// A child beyond the diamond's corner leaves from that corner; one
	// nearer drops straight down from the diamond's lower edge above it.
	// Every branch of a decision is then its own straight line from the
	// diamond, its word on it, and none doubles back under the diamond.
	if next := stops[0]; a.shape == 'd' {
		switch dx := abs32(next.cross - a.cross); {
		case dx >= ac:
			side := ac
			if next.cross < a.cross {
				side = -ac
			}
			pts = []flowAt{{a.main, a.cross + side}, {a.main, next.cross}, next}
			label = flowAt{(a.main + next.main) / 2, next.cross}
			stops = stops[1:]
		case dx > 0.5:
			pts = []flowAt{{a.main + am*(1-dx/ac), next.cross}}
		}
	}
	for k, p := range stops {
		prev := pts[len(pts)-1]
		mid := (prev.main + p.main) / 2
		if prev.cross != p.cross {
			pts = append(pts, flowAt{mid, prev.cross}, flowAt{mid, p.cross})
		}
		pts = append(pts, p)
		if k == 0 && label == (flowAt{}) {
			// A branch that turns carries its words on the stretch across,
			// where it has left its siblings; a straight one at its middle.
			label = flowAt{(prev.main + p.main) / 2, p.cross}
			if prev.cross != p.cross {
				label = flowAt{mid, (prev.cross + p.cross) / 2}
			}
		}
	}
	return pts, label
}

// flowCorner is how round an edge turns its corners: enough to read as one
// line, never more than half of the shorter stretch beside it.
const flowCorner float32 = 6

func (g *replyFlow) draw(c *ui.Context, pal *palette, pick *int) {
	active := *pick
	t := c.Theme()
	ui.Column(c).Margin(4, 12, 12).Padding(12).Radius(radM).Background(pal.code).Draw(func(p *ui.Painter, r ui.Rect) {
		ink := pal.subtle.Alpha(.19)
		for x := r.X + 10; x < r.X+r.W-4; x += 16 {
			for y := r.Y + 10; y < r.Y+r.H-4; y += 16 {
				fillDot(p, x, y, 1, ink)
			}
		}
	}).Children(func() {
		ui.Scroll(c).MaxHeight(520).Children(func() {
			sc := ui.ScrollHorizontal(c).Height(g.height)
			sc.Children(func() {
				ui.Row(c).Shrink(0).Justify(ui.Center).Width(max(sc.LayoutBounds().W, g.width)).Children(func() {
					ui.Box(c).Size(g.width, g.height).Draw(func(p *ui.Painter, r ui.Rect) {
						at := func(q flowAt) (float32, float32) {
							x, y := g.screen(q)
							return r.X + x, r.Y + y
						}
						// The edges touching the chosen node over the rest.
						for _, lit := range []bool{false, true} {
							for _, e := range g.edges {
								on := active >= 0 && g.touches(e, active)
								if on != lit {
									continue
								}
								pts, _ := g.route(e)
								path := new(ui.Path).MoveTo(at(pts[0]))
								for k := 1; k < len(pts)-1; k++ {
									// Each corner rounds off: the line stops short of it and
									// bends through it to the next stretch.
									px, py := at(pts[k-1])
									cx, cy := at(pts[k])
									nx, ny := at(pts[k+1])
									in := min(flowCorner, dist32(px, py, cx, cy)/2)
									out := min(flowCorner, dist32(cx, cy, nx, ny)/2)
									ox, oy := toward(cx, cy, nx, ny, out)
									path.LineTo(toward(cx, cy, px, py, in)).QuadTo(cx, cy, ox, oy)
								}
								// The arrowhead, along the last stretch's way in.
								end := pts[len(pts)-1]
								path.LineTo(at(end))
								var w1, w2 flowAt
								if e.back {
									w1, w2 = flowAt{end.main - 4, end.cross + 6}, flowAt{end.main + 4, end.cross + 6}
								} else {
									w1, w2 = flowAt{end.main - 6, end.cross - 4}, flowAt{end.main - 6, end.cross + 4}
								}
								x, y := at(end)
								path.MoveTo(at(w1)).LineTo(x, y).LineTo(at(w2))
								// One ink for every edge: the chosen node's edges are
								// told by their weight, not by a second color.
								width := float32(1.4)
								if on {
									width = 2.2
								}
								p.StrokePath(path, width, t.TextMuted)
							}
						}
					}).Children(func() {
						for _, e := range g.edges {
							if e.label == "" {
								continue
							}
							_, at := g.route(e)
							x, y := g.screen(at)
							w := min(float32(88), flowTextWidth(e.label)*11.5/12.5+12)
							ink := t.TextMuted
							if active >= 0 && g.touches(e, active) {
								ink = t.Text
							}
							ui.Text(c, e.label).Absolute().Left(x-w/2).Top(y-10).Width(w).TextAlign(ui.Center).Background(pal.code).Radius(radS).FontSize(11.5).FontWeight(600).TextColor(ink).SingleLine().Padding(2, 0).Ellipsis("…").Tooltip(e.label)
						}
						for i, n := range g.nodes {
							x, y := g.screen(flowAt{n.main, n.cross})
							on := active == i
							btn := ui.Row(c).Absolute().Left(x-n.w/2).Top(y-n.h/2).Size(n.w, n.h).Justify(ui.Center).AlignItems(ui.Center).Tooltip(n.name).Label(tx("节点 ") + n.name).Focusable().Cursor(ui.CursorPointer).Transition(fade)
							fill, border, stroke := pal.card, pal.edge, float32(1)
							if n.shape == 'd' {
								// A diamond has no shadow to stand on: its edge
								// takes the strong line, so every decision reads
								// as firmly as the steps.
								border, stroke = t.Border.Mix(t.TextMuted, 0.45), 1.3
							}
							if on {
								fill, border, stroke = t.Accent.Mix(pal.card, .9), t.Accent, 1.6
							} else if btn.Hovered() {
								border = t.Accent.Mix(pal.card, .4)
							}
							switch n.shape {
							case 'd':
								// A decision is a diamond; its words sit in the middle.
								btn.Padding(0, 32).Draw(func(p *ui.Painter, r ui.Rect) {
									cx, cy := r.X+r.W/2, r.Y+r.H/2
									d := new(ui.Path).MoveTo(cx, r.Y).LineTo(r.X+r.W, cy).LineTo(cx, r.Y+r.H).LineTo(r.X, cy).Close()
									p.FillPath(d, fill)
									p.StrokePath(d, stroke, border)
								})
							case 't':
								// design-value: 起止节点: 圆角取节点高度的一半, 两端成半圆
								btn.Padding(0, 16).Radius(n.h/2).Background(fill).Border(stroke, border).Shadow(0, 1, 3, 0, pal.shadow)
							default:
								btn.Padding(0, 16).Radius(radM).Background(fill).Border(stroke, border).Shadow(0, 1, 3, 0, pal.shadow)
							}
							btn.Children(func() {
								ui.Text(c, n.name).FontSize(12.5).FontWeight(500).TextColor(t.Text).TextAlign(ui.Center).MaxLines(2).Ellipsis("…").Shrink(1).MinWidth(0)
							})
							if btn.Clicked() {
								if on {
									*pick = -1
								} else {
									*pick = i
								}
							}
						}
					})
				})
			})
		})
	})
	if active >= 0 {
		ui.Row(c).Padding(0, 16, 12).Gap(12).AlignItems(ui.Start).Children(func() {
			ui.Text(c, g.details(active)).FontSize(12).LineHeight(1.6).Grow(1).MinWidth(0).TextColor(t.TextMuted).Selectable()
			if smallButton(c, btnGhost, tx("显示全部")).Clicked() {
				*pick = -1
			}
		})
	}
}

func dist32(x1, y1, x2, y2 float32) float32 {
	return float32(math.Hypot(float64(x2-x1), float64(y2-y1)))
}

// toward is the point d along the way from (x, y) to (tx, ty).
func toward(x, y, tx, ty, d float32) (float32, float32) {
	l := dist32(x, y, tx, ty)
	if l == 0 {
		return x, y
	}
	return x + (tx-x)*d/l, y + (ty-y)*d/l
}

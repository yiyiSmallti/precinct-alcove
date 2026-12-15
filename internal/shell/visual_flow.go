package shell

import (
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

// flowCurve is one piece of an edge: a cubic from the point before it.
type flowCurve struct{ c1, c2, to flowAt }

// route is an edge's way: where it starts, its pieces, and the point its
// label sits on. A decision's branch leaves from the diamond's side corner
// toward its side, so 是 and 否 part at the decision itself.
func (g *replyFlow) route(e flowLink) (start flowAt, path []flowCurve, label flowAt) {
	a, b := g.nodes[e.from], g.nodes[e.to]
	am, ac := g.extent(a)
	bm, bc := g.extent(b)
	if e.back {
		lane := g.backLane
		start = flowAt{a.main, a.cross + ac}
		end := flowAt{b.main, b.cross + bc}
		if e.from == e.to {
			start.main -= am / 2
			end.main += am / 2
		}
		corner := func(p flowAt) flowCurve { return flowCurve{p, p, p} }
		path = []flowCurve{corner(flowAt{start.main, lane}), corner(flowAt{end.main, lane}), corner(end)}
		return start, path, flowAt{(start.main + end.main) / 2, lane}
	}
	var pts []flowAt
	for k, c := range e.via {
		pts = append(pts, flowAt{g.mainAt(a.rank + 1 + k), c})
	}
	pts = append(pts, flowAt{b.main - bm, b.cross})
	start = flowAt{a.main + am, a.cross}
	prev := start
	// A child beyond the diamond's corner leaves from that corner; one
	// nearer leaves from the bottom point with its sibling.
	if next := pts[0]; a.shape == 'd' && abs32(next.cross-a.cross) >= ac {
		side := ac
		if next.cross < a.cross {
			side = -ac
		}
		start = flowAt{a.main, a.cross + side}
		bend := flowAt{a.main, next.cross}
		path = append(path, flowCurve{bend, bend, next})
		prev, pts = next, pts[1:]
	}
	// The label sits on the edge's first stretch toward the next layer.
	first := next0(path, pts)
	label = flowAt{a.main + am + (first.main-a.main-am)*0.4, first.cross}
	if len(path) == 0 {
		label.cross = start.cross + (first.cross-start.cross)*0.4
	}
	for _, p := range pts {
		mid := (prev.main + p.main) / 2
		path = append(path, flowCurve{flowAt{mid, prev.cross}, flowAt{mid, p.cross}, p})
		prev = p
	}
	return start, path, label
}

// next0 is where an edge first reaches: the end of its corner piece, or
// its first point.
func next0(path []flowCurve, pts []flowAt) flowAt {
	if len(path) > 0 {
		return path[0].to
	}
	return pts[0]
}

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
								start, curves, _ := g.route(e)
								path := new(ui.Path).MoveTo(at(start))
								for _, k := range curves {
									x1, y1 := at(k.c1)
									x2, y2 := at(k.c2)
									x3, y3 := at(k.to)
									path.CubeTo(x1, y1, x2, y2, x3, y3)
								}
								// The arrowhead, along the last piece's way in.
								end := curves[len(curves)-1].to
								var w1, w2 flowAt
								if e.back {
									w1, w2 = flowAt{end.main - 4, end.cross + 6}, flowAt{end.main + 4, end.cross + 6}
								} else {
									w1, w2 = flowAt{end.main - 6, end.cross - 4}, flowAt{end.main - 6, end.cross + 4}
								}
								x, y := at(end)
								path.MoveTo(at(w1)).LineTo(x, y).LineTo(at(w2))
								ink, width := t.TextMuted, float32(1.4)
								if on {
									ink, width = t.Accent, 1.8
								}
								p.StrokePath(path, width, ink)
							}
						}
					}).Children(func() {
						for _, e := range g.edges {
							if e.label == "" {
								continue
							}
							_, _, at := g.route(e)
							x, y := g.screen(at)
							w := min(float32(88), flowTextWidth(e.label)*11.5/12.5+12)
							ink := t.TextMuted
							if active >= 0 && g.touches(e, active) {
								ink = t.Accent
							}
							ui.Text(c, e.label).Absolute().Left(x-w/2).Top(y-10).Width(w).TextAlign(ui.Center).Background(pal.code).Radius(radS).FontSize(11.5).FontWeight(600).TextColor(ink).SingleLine().Padding(2, 0).Ellipsis("…").Tooltip(e.label)
						}
						for i, n := range g.nodes {
							x, y := g.screen(flowAt{n.main, n.cross})
							on := active == i
							btn := ui.Row(c).Absolute().Left(x-n.w/2).Top(y-n.h/2).Size(n.w, n.h).Justify(ui.Center).AlignItems(ui.Center).Tooltip(n.name).Label("节点 " + n.name).Focusable().Cursor(ui.CursorPointer).Transition(fade)
							fill, border, stroke := pal.card, pal.edge, float32(1)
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
			if smallButton(c, btnGhost, "显示全部").Clicked() {
				*pick = -1
			}
		})
	}
}

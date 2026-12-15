package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

func (g *replyFlow) touches(e flowLink, node int) bool {
	return node < 0 || g.ids[e.from] == g.ids[node] || g.ids[e.to] == g.ids[node]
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

func (g *replyFlow) draw(c *ui.Context, pal *palette, pick *int) {
	active := *pick
	var in, out [32]int
	for _, edge := range g.edges {
		in[g.ids[edge.to]]++
		out[g.ids[edge.from]]++
	}
	// Use shared identities even when a loop is displayed as edge rows.
	ui.Column(c).Margin(4, 12, 12).Padding(12).Radius(radM).Background(pal.code).Draw(func(p *ui.Painter, r ui.Rect) {
		ink := pal.subtle.Alpha(.19)
		for x := r.X + 10; x < r.X+r.W-4; x += 16 {
			for y := r.Y + 10; y < r.Y+r.H-4; y += 16 {
				fillDot(p, x, y, 1, ink)
			}
		}
	}).Children(func() {
		ui.Scroll(c).MaxHeight(404).Children(func() {
			sc := ui.ScrollHorizontal(c).Height(g.height)
			sc.Children(func() {
				ui.Row(c).Shrink(0).Justify(ui.Center).Width(max(sc.LayoutBounds().W, g.width)).Children(func() {
					ui.Box(c).Size(g.width, g.height).Draw(func(p *ui.Painter, r ui.Rect) {
						for _, e := range g.edges {
							a, b := g.points[e.from], g.points[e.to]
							dx, dy := float32(0), float32(1)
							if g.horizontal {
								dx, dy = 1, 0
								if b.x < a.x {
									dx = -1
								}
							} else if b.y < a.y {
								dy = -1
							}
							x, y := r.X+a.x+58*dx, r.Y+a.y+20*dy
							u, v := r.X+b.x-58*dx, r.Y+b.y-20*dy
							mx, my := (u+x)/2, (v+y)/2
							path := new(ui.Path).MoveTo(x, y)
							if g.horizontal {
								path.CubeTo(mx, y, mx, v, u, v)
							} else {
								path.CubeTo(x, my, u, my, u, v)
							}
							for _, d := range []float32{-4, 4} {
								path.MoveTo(u-6*dx+d*dy, v-6*dy+d*dx).LineTo(u, v)
							}
							ink := pal.running
							if !g.touches(e, active) {
								ink = pal.edge
							}
							p.StrokePath(path, 1.6, ink)
						}
					}).Children(func() {
						for _, e := range g.edges {
							if e.label == "" {
								continue
							}
							a, b := g.points[e.from], g.points[e.to]
							w := min(float32(64), float32(12*len([]rune(e.label))+12))
							ink := pal.link
							if !g.touches(e, active) {
								ink = pal.subtle
							}
							ui.Text(c, e.label).Absolute().Left((a.x+b.x-w)/2).Top((a.y+b.y)/2-10).Width(w).TextAlign(ui.Center).Background(pal.code).FontSize(11.5).FontWeight(500).TextColor(ink).SingleLine().Padding(2, 0).Ellipsis("…").Tooltip(e.label)
						}
						for i, name := range g.names {
							pt, id := g.points[i], g.ids[i]
							on := active >= 0 && id == g.ids[active]
							tint := pal.running
							if out[id] == 0 {
								tint = pal.done
							} else if out[id] > 1 {
								tint = pal.waiting
							}
							btn := ui.Row(c).Absolute().Left(pt.x-58).Top(pt.y-20).Size(116, 40).Radius(radM).Justify(ui.Center).AlignItems(ui.Center).Gap(8).Padding(0, 8).Tooltip(name).Label("节点 " + name).Focusable().Cursor(ui.CursorPointer).Transition(fade)
							fg, bg, border := c.Theme().Text, pal.card, pal.edge
							if on {
								fg, bg, border = onAccent(tint), tint, tint
							} else if btn.Hovered() {
								border = tint
								bg = tint.Mix(pal.card, .9)
							} else if in[id] == 0 || out[id] == 0 {
								border = tint.Mix(pal.card, .54)
								bg = tint.Mix(pal.card, .93)
							}
							btn.Background(bg).Border(1, border).Shadow(0, 2, 4, 0, pal.shadow)
							btn.Children(func() {
								if on {
									tint = fg
								}
								if out[id] > 1 {
									ui.Icon(c, icBranch).Size(14, 14).TextColor(tint).Shrink(0)
								} else {
									ui.Box(c).Size(8, 8).Radius(radS).Background(tint).Shrink(0)
								}
								ui.Text(c, name).FontSize(12.5).FontWeight(500).TextColor(fg).TextAlign(ui.Center).MaxLines(2).Ellipsis("…").Shrink(1).MinWidth(0)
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
			ui.Text(c, g.details(active)).FontSize(12).LineHeight(1.6).Grow(1).MinWidth(0).TextColor(c.Theme().TextMuted).Selectable()
			if smallButton(c, btnGhost, "显示全部").Clicked() {
				*pick = -1
			}
		})
	}
}

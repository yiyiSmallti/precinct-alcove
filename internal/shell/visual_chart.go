package shell

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

var figureIcon = map[string]*ui.SVG{
	"bar":  icon("<path d='M4 20V10h3v10zM11 20V4h3v16zM18 20V8h3v12z'/>"),
	"line": icon("<path d='M3 17l6-7 5 4 7-9'/>"),
	"pie":  icon("<path d='M10 3a9 9 0 1 0 11 11H10zM14 3v7h7a9 9 0 0 0-7-7z'/>"),
	"flow": icBranch,
}

func (f *replyFigure) canPie() bool {
	return len(f.Values) <= 12 && slices.Min(f.Values) >= 0 && slices.Max(f.Values) > 0
}

func (st *figureState) header(c *ui.Context, pal *palette) {
	f, i := st.fig, st.selected
	t := c.Theme()
	unit := figureUnit(f.Title)
	ui.Row(c).AlignItems(ui.End).Gap(8).Wrap().Children(func() {
		// The figure's one number says what it is: the point it stands for
		// over it, its unit after it, and the change since the point
		// before in the unit too.
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, f.Labels[i]).FontSize(12).FontWeight(500).SingleLine().Ellipsis("…").TextColor(t.TextMuted).Tooltip(f.Labels[i])
			ui.Row(c).AlignItems(ui.End).Gap(8).MinWidth(0).Children(func() {
				ui.Row(c).AlignItems(ui.End).Gap(4).Shrink(0).Children(func() {
					ui.Text(c, figureNum(f.Values[i])).FontSize(22).FontWeight(600).FontFeatures("tnum").SingleLine()
					if unit != "" {
						ui.Text(c, unit).FontSize(12).TextColor(t.TextMuted).Padding(0, 0, 4).SingleLine()
					}
				})
				if i > 0 && st.mode != "pie" {
					diff := strings.TrimSpace(figureSigned(f.Values[i]-f.Values[i-1]) + " " + unit)
					ui.Text(c, diff).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(pal.running).Padding(2, 8).Margin(0, 0, 4).Background(pal.running.Alpha(.10)).Radius(radM).Tooltip(tx("相比 ") + f.Labels[i-1]).SingleLine()
				}
			})
		})
		segmentTrack(c, pal, "figure-mode", func() {
			for _, item := range []struct{ mode, label string }{{"bar", tx("柱状")}, {"line", tx("折线")}, {"pie", tx("占比")}} {
				if item.mode == "pie" && !f.canPie() {
					continue
				}
				if segment(c, pal, "mode:"+item.mode, fmt.Sprintf(tx("切换为%s图"), item.label), item.label, st.mode == item.mode) {
					st.mode = item.mode
				}
			}
		})
	})
}

func (st *figureState) plot(c *ui.Context, pal *palette) {
	f := st.fig
	x := chart.NewBand(f.Labels...).Padding(.42, .28) // design-value: dimensionless fractions of a chart band
	lo, hi := chart.Extent(f.Values...)
	lo, hi = min(0, lo), max(0, hi)
	if hi == lo {
		hi = 1
	}
	// The axis ends at the first round step past the data, not at the next
	// round number (151,200 tops at 160,000, not 200,000), while its labels
	// stay four or five round values.
	y := chart.NewLinear(lo, hi).Nice(4)
	for n := 5; n <= 8; n++ {
		if alt := chart.NewLinear(lo, hi).Nice(n); alt.Hi-alt.Lo < y.Hi-y.Lo {
			y = alt
		}
	}
	ticks := y.Ticks(4)
	if unit := figureUnit(f.Title); unit != "" {
		// The axis's values carry no unit each: one caption over the axis
		// says it once.
		ui.Text(c, tx("单位：")+unit).FontSize(11).TextColor(pal.subtle).Padding(4, 0, 0)
	}
	sc := ui.ScrollHorizontal(c).Height(184)
	sc.Children(func() {
		ui.Column(c).Width(max(sc.LayoutBounds().W, float32(64*len(f.Labels)+56))).Shrink(0).Padding(8, 8, 4, 0).Children(func() {
			chart.Plot(c, chart.Axes{Bottom: x.Ticks(), Left: ticks, Label: func(side chart.Side, t chart.Tick) {
				label := t.Label
				ink := pal.subtle
				if side == chart.Left {
					label = figureNum(t.Value)
				}
				if side == chart.Bottom {
					label = clipRunes(label, 5)
					if t.At == x.At(st.selected) {
						ink = pal.running
					}
				}
				ui.Text(c, label).NoWrap().FontSize(11.5).TextColor(ink).Tooltip(t.Label)
			}}, func(area ui.Element) {
				xs, ys := make([]float32, len(f.Values)), make([]float32, len(f.Values))
				for i, v := range f.Values {
					xs[i], ys[i] = x.At(i), y.At(v)
					label := f.Labels[i] + " · " + figureNum(v)
					hit := chart.Rect(c, chart.Span{Lo: float32(i) / float32(len(xs)), Hi: float32(i+1) / float32(len(xs))}, chart.Span{Hi: 1}).Tooltip(label).Label(label).Focusable().Cursor(ui.CursorPointer)
					if hit.Clicked() {
						st.selected = i
					}
					if hit.Shortcut(0, ui.KeyRight) {
						st.selected = min(len(xs)-1, st.selected+1)
					}
					if hit.Shortcut(0, ui.KeyLeft) {
						st.selected = max(0, st.selected-1)
					}
					if hit.Hovered() {
						hit.Background(pal.running.Alpha(.045)).Radius(radM)
					}
				}
				active, mode := st.selected, st.mode
				area.Draw(func(p *ui.Painter, r ui.Rect) {
					for _, tick := range ticks {
						py := chart.Y(r, tick.At)
						ink := pal.hairline
						if tick.Value == 0 {
							ink = pal.edge
						}
						p.Line(r.X, py, r.X+r.W, py, 1, ink)
					}
					if mode == "line" && len(xs) > 1 {
						if lo >= 0 {
							p.FillPathGradient(chart.Area(r, xs, nil, ys, chart.CurveMonotone), ui.LinearGradient{From: pal.running.Alpha(.18), To: pal.running.Alpha(.01), Angle: 180})
						}
						p.StrokePath(chart.Line(r, xs, ys, chart.CurveMonotone), 2.5, pal.running)
						px := chart.X(r, xs[active])
						p.Line(px, r.Y, px, r.Y+r.H, 1, pal.running.Alpha(.38))
					}
					for i := range xs {
						px, py := chart.X(r, xs[i]), chart.Y(r, ys[i])
						if mode == "bar" {
							zero := chart.Y(r, y.At(0))
							w := min(64, r.W*x.Width())
							// The chosen bar is the full pigment; the rest stay
							// a clear blue, a step lighter, never washed out to
							// look disabled. A zero is no bar at all.
							if f.Values[i] == 0 {
								continue
							}
							ink := pal.running.Mix(pal.card, .35)
							if i == active {
								ink = pal.running
							}
							p.Fill(ui.Rect{X: px - w/2, Y: min(py, zero), W: w, H: max(py, zero) - min(py, zero)}, ink, radM)
						} else {
							if i == active {
								p.Fill(circle(px, py, 10), pal.running.Alpha(.18), 10)
							}
							p.Fill(circle(px, py, 5), pal.running, 5)
							if i != active {
								p.Fill(circle(px, py, 3), pal.card, 3)
							}
						}
					}
				})
			}).Height(168).Gap(8)
		})
	})
}

func (st *figureState) pie(c *ui.Context, pal *palette) {
	f := st.fig
	colors := []ui.Color{pal.running, pal.done, pal.waiting, c.Theme().Danger}
	color := func(i int) ui.Color { return colors[i%4].Mix(pal.card, float32(i/4)*.23) }
	slices := chart.Pie(f.Values, .018)
	total := 0.0
	for _, v := range f.Values {
		total += v
	}
	percent := func(i int) string { return fmt.Sprintf("%.1f%%", 100*f.Values[i]/total) }
	ui.Row(c).Wrap().Gap(16).AlignItems(ui.Center).Children(func() {
		ring := ui.Column(c).Size(168, 168).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Label(tx("选择扇区"))
		if px, py, over := ring.PointerPosition(); over && ring.Clicked() {
			if i, ok := chart.SliceAt(slices, px-84, py-84, 50, 84); ok && f.Values[i] > 0 {
				st.selected = i
			}
		}
		active := st.selected
		ring.Draw(func(p *ui.Painter, r ui.Rect) {
			for i, s := range slices {
				outer := float32(75)
				if i == active {
					outer = 82
				}
				if f.Values[i] > 0 {
					p.FillPath(chart.Sector(r.X+84, r.Y+84, 51, outer, s), color(i))
				}
			}
		}).Children(func() {
			ui.Text(c, percent(active)).FontSize(19).FontWeight(600).FontFeatures("tnum")
			ui.Text(c, clipRunes(f.Labels[active], 6)).FontSize(11).TextColor(pal.subtle).SingleLine()
		})
		ui.Column(c).Grow(1).MinWidth(168).Gap(2).Children(func() {
			for i, name := range f.Labels {
				ink := color(i)
				b := ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(8).Radius(radM).Focusable().Label(tx("选择占比 ") + name).Cursor(ui.CursorPointer)
				if active == i {
					b.Background(ink.Alpha(.11))
				} else if b.Hovered() {
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Box(c).Size(8, 8).Radius(radS).Background(ink)
					ui.Text(c, name).FontSize(12).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(name)
					ui.Text(c, figureNum(f.Values[i])).FontSize(12).FontWeight(600).FontFeatures("tnum")
					ui.Text(c, percent(i)).FontSize(12).TextColor(c.Theme().TextMuted).FontFeatures("tnum").Width(52).TextAlign(ui.End)
				})
				if b.Clicked() {
					st.selected = i
				}
			}
		})
	})
}

// figureNum writes a chart's number the way the reply's prose does: digits
// grouped by thousands (151,200), at most four decimals, no exponent.
// figureUnit is the unit a figure's title names in its closing brackets,
// 元 of 「第三季度每月收入（元）」; "" when it names none.
func figureUnit(title string) string {
	title = strings.TrimSpace(title)
	for _, br := range [][2]string{{"（", "）"}, {"(", ")"}} {
		if !strings.HasSuffix(title, br[1]) {
			continue
		}
		i := strings.LastIndex(title, br[0])
		if i < 0 {
			continue
		}
		if u := strings.TrimSpace(title[i+len(br[0]) : len(title)-len(br[1])]); u != "" && len([]rune(u)) <= 6 {
			return u
		}
	}
	return ""
}

func figureNum(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if r := strconv.FormatFloat(v, 'f', 4, 64); len(r) < len(s) {
		s = strings.TrimRight(strings.TrimRight(r, "0"), ".")
	}
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, d := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	if frac != "" {
		b.WriteString("." + frac)
	}
	return sign + b.String()
}

// figureSigned is a difference: always signed (+18,900, -2.5).
func figureSigned(v float64) string {
	if v >= 0 {
		return "+" + figureNum(v)
	}
	return figureNum(v)
}

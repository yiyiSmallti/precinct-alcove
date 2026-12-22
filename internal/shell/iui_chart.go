package shell

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/yiyiSmallti/precinct-alcove/internal/iui"
)

// The charts of Intelligent UI blocks (iui.go), drawn with mygo's chart
// marks: bar, hbar, line, area, pie and donut.

type iuiSeries struct {
	name   string
	values []float64
	shown  []string // the values as they read
	color  ui.Color
	tones  []string // a tone per value, "" for the series' own
}

func (s iuiSeries) text(i int) string {
	if i < len(s.shown) {
		return s.shown[i]
	}
	return ""
}

// colorAt is the color of value i: its own tone's, else its series'.
func (s iuiSeries) colorAt(c *ui.Context, pal *palette, i int) ui.Color {
	if i < len(s.tones) && s.tones[i] != "" {
		return toneColor(c, pal, s.tones[i])
	}
	return s.color
}

func seriesColor(c *ui.Context, pal *palette, tone string, idx int) ui.Color {
	if tone != "" {
		return toneColor(c, pal, tone)
	}
	if len(pal.chartColors) > 0 {
		return pal.chartColors[idx%len(pal.chartColors)]
	}
	return c.Theme().Accent
}

func iuiStrings(p map[string]any, key string) []string {
	list, _ := p[key].([]any)
	out := make([]string, len(list))
	for i, v := range list {
		out[i], _ = v.(string)
	}
	return out
}

func (v *iuiView) chart(n *iui.Node) {
	c, pal, p, t := v.c, v.pal, n.Props, v.c.Theme()
	labels := iuiStrings(p, "labels")
	var series []iuiSeries
	for i, m := range iuiList(p, "series") {
		s := iuiSeries{name: iuiStr(m, "name"), shown: iuiStrings(m, "shown"), tones: iuiStrings(m, "tones"), color: seriesColor(c, pal, iuiStr(m, "tone"), i)}
		vals, _ := m["values"].([]any)
		for _, x := range vals {
			f, _ := x.(float64)
			s.values = append(s.values, f)
		}
		series = append(series, s)
	}
	if len(labels) == 0 || len(series) == 0 {
		return // its numbers are still coming
	}
	kind := iuiStr(p, "type")
	round := kind == "pie" || kind == "donut"
	height := float32(min(max(iuiNum(p, "height", 200), 120), 380))
	box := ui.Column(c).Key(n.Key).Gap(8).MinWidth(0).AlignSelf(ui.Stretch)
	width := box.LayoutBounds().W
	if width == 0 {
		c.Invalidate() // it is known from the next frame on
	}
	box.Children(func() {
		v.head(p)
		if len(series) > 1 && !round {
			ui.Row(c).Key("legend").Gap(12).Wrap().AlignItems(ui.Center).Children(func() {
				for i, s := range series {
					ui.Row(c).Key(i).Gap(4).AlignItems(ui.Center).Children(func() {
						dot(c, s.color)
						ui.Text(c, s.name).FontSize(12).TextColor(t.TextMuted).SingleLine()
					})
				}
			})
		}
		switch {
		case round:
			renderPieChart(c, pal, labels, series[0], kind == "donut", height)
		case kind == "hbar":
			renderHBarChart(c, pal, labels, series[0])
		case kind == "line" || kind == "area":
			renderLineChart(c, pal, v.b.picked, n.Key, labels, series, kind == "area", width, height)
		default:
			renderBarChart(c, pal, v.b.picked, n.Key, labels, series, width, height)
		}
	})
}

func renderBarChart(c *ui.Context, pal *palette, picked map[string]int, path string, labels []string, series []iuiSeries, width, height float32) {
	lo, hi := 0.0, 1.0
	for _, s := range series {
		for _, v := range s.values {
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	// design-value: chart.Band.Padding takes fractional band ratios, not DIP spacing
	x := chart.NewBand(labels...).Padding(0.4, 0.2)
	y := chartScale(lo, hi, series)
	yTicks := y.Ticks(4)
	xTicks := thinTicks(c, x.Ticks(), width)

	sel, ok := picked[path]
	if !ok {
		sel = -1
	}
	xs := make([]float32, len(labels))
	for i := range labels {
		xs[i] = x.At(i)
	}

	axisLabel := func(side chart.Side, tick chart.Tick) {
		ui.Text(c, tick.Label).NoWrap().FontSize(11).FontFeatures("tnum").TextColor(pal.subtle)
	}

	barAnim := ui.ElementTransition{Duration: 200 * time.Millisecond}

	chart.Plot(c, chart.Axes{Left: yTicks, Bottom: xTicks, Label: axisLabel}, func(area ui.Element) {
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			chartGrid(p, r, pal, y, yTicks)
			chartValues(p, r, pal, xs, y, series, sel)
		})
		describe := func(i int) string {
			if i < 0 || i >= len(labels) {
				return ""
			}
			var parts []string
			for _, s := range series {
				if i < len(s.values) {
					v := s.text(i)
					if len(series) > 1 && s.name != "" {
						parts = append(parts, s.name+": "+v)
					} else {
						parts = append(parts, v)
					}
				}
			}
			return labels[i] + " · " + strings.Join(parts, " / ")
		}
		if chart.Select(c, area, &sel, xs, describe) {
			picked[path] = sel
		}
		nSer := len(series)
		for i := range labels {
			band := x.Band(i)
			subW := (band.Hi - band.Lo) / float32(nSer)
			for si, s := range series {
				if i >= len(s.values) {
					continue
				}
				v := s.values[i]
				sub := chart.Span{
					Lo: band.Lo + float32(si)*subW,
					Hi: band.Lo + float32(si+1)*subW,
				}
				col := s.colorAt(c, pal, i)
				if sel >= 0 && sel != i {
					col = col.Alpha(0.45)
				}
				tip := fmt.Sprintf("%s: %s", labels[i], s.text(i))
				if len(series) > 1 && s.name != "" {
					tip = fmt.Sprintf("%s · %s: %s", labels[i], s.name, s.text(i))
				}
				chart.Rect(c, sub, y.Span(0, v)).Radius(radM).Background(col).Tooltip(tip).Transition(barAnim)
			}
		}
	}).Height(height).Gap(8).AlignSelf(ui.Stretch)

	if sel >= 0 && sel < len(labels) {
		renderChartReadout(c, pal, labels[sel], series, sel)
	}
}

func renderLineChart(c *ui.Context, pal *palette, picked map[string]int, path string, labels []string, series []iuiSeries, filled bool, width, height float32) {
	t := c.Theme()
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range series {
		for _, v := range s.values {
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	if math.IsInf(lo, 0) || math.IsInf(hi, 0) {
		lo, hi = 0, 1
	}
	if lo > 0 && filled {
		lo = 0
	}
	if lo == hi {
		hi = lo + 1
	}
	// design-value: chart.Band.Padding takes fractional band ratios, not DIP spacing
	x := chart.NewBand(labels...).Padding(0, 0.05)
	y := chartScale(lo, hi, series)
	yTicks := y.Ticks(4)
	xTicks := thinTicks(c, x.Ticks(), width)

	xs := make([]float32, len(labels))
	for i := range labels {
		xs[i] = x.At(i)
	}
	sel, ok := picked[path]
	if !ok {
		sel = -1
	}

	axisLabel := func(side chart.Side, tick chart.Tick) {
		ui.Text(c, tick.Label).NoWrap().FontSize(11).FontFeatures("tnum").TextColor(pal.subtle)
	}

	chart.Plot(c, chart.Axes{Left: yTicks, Bottom: xTicks, Label: axisLabel}, func(area ui.Element) {
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			chartGrid(p, r, pal, y, yTicks)
			baseY := y.At(lo)
			for _, s := range series {
				m := min(len(xs), len(s.values))
				if m < 2 {
					continue
				}
				ys := make([]float32, m)
				base := make([]float32, m)
				for i := 0; i < m; i++ {
					ys[i] = y.At(s.values[i])
					base[i] = baseY
				}
				// The area under a line fades to the axis; with more than one
				// line only an area chart fills, or the fills would cloud.
				if filled || len(series) == 1 {
					from := float32(0.22)
					if !filled {
						from = 0.12
					}
					p.FillPathGradient(chart.Area(r, xs[:m], base, ys, chart.CurveMonotone), ui.LinearGradient{From: s.color.Alpha(from), To: s.color.Alpha(0), Angle: 180})
				}
				p.StrokePath(chart.Line(r, xs[:m], ys, chart.CurveMonotone), 2.5, s.color)
			}
			chartValues(p, r, pal, xs, y, series, sel)
		})
		describe := func(i int) string {
			if i < 0 || i >= len(labels) {
				return ""
			}
			return labels[i]
		}
		if chart.Select(c, area, &sel, xs, describe) {
			picked[path] = sel
		}
		// A few points are marked.
		if len(xs) <= 12 {
			for si, s := range series {
				for i := 0; i < min(len(xs), len(s.values)); i++ {
					if i == sel {
						continue
					}
					chart.Point(c, xs[i], y.At(s.values[i]), 8, 8).Key(fmt.Sprint("pt", si, ":", i)).Radius(radS).Background(pal.content).Border(2, s.color)
				}
			}
		}
		if sel >= 0 && sel < len(labels) {
			chart.RuleX(c, xs[sel], 1).Background(t.Border)
			for _, s := range series {
				if sel < len(s.values) {
					chart.Point(c, xs[sel], y.At(s.values[sel]), 12, 12).Radius(radM).Background(s.color).Border(2, pal.content)
				}
			}
		}
	}).Height(height).Gap(8).AlignSelf(ui.Stretch)

	if sel >= 0 && sel < len(labels) {
		renderChartReadout(c, pal, labels[sel], series, sel)
	}
}

func renderChartReadout(c *ui.Context, pal *palette, label string, series []iuiSeries, idx int) {
	t := c.Theme()
	ui.Row(c).Gap(12).Wrap().AlignItems(ui.Center).Padding(4, 8).Radius(radM).Background(pal.content).Border(1, pal.hairline).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(t.Text)
		for si, s := range series {
			if idx >= len(s.values) {
				continue
			}
			val := s.text(idx)
			ui.Row(c).Key(si).Gap(4).AlignItems(ui.Center).Children(func() {
				dot(c, s.color)
				if len(series) > 1 && s.name != "" {
					ui.Text(c, s.name).FontSize(11.5).TextColor(t.TextMuted)
				}
				ui.Text(c, val).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(t.Text)
			})
		}
	})
}

func renderHBarChart(c *ui.Context, pal *palette, labels []string, s iuiSeries) {
	t := c.Theme()
	maxV := 0.0
	for _, v := range s.values {
		if v > maxV {
			maxV = v
		}
	}
	if maxV <= 0 {
		maxV = 1
	}
	ui.Column(c).Gap(8).AlignSelf(ui.Stretch).Children(func() {
		for i, lbl := range labels {
			if i >= len(s.values) {
				continue
			}
			v := s.values[i]
			frac := float32(v / maxV)
			if frac < 0 {
				frac = 0
			}
			col := s.colorAt(c, pal, i)
			valText := s.text(i)
			ui.Column(c).Key(i).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, lbl).FontSize(12.5).TextColor(t.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Text(c, valText).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(t.TextMuted).Shrink(0)
				})
				ui.Box(c).Height(8).AlignSelf(ui.Stretch).Draw(func(p *ui.Painter, r ui.Rect) {
					p.Fill(r, pal.hairline, radS)
					if frac > 0 {
						p.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(radS, r.W*frac), H: r.H}, col, radS)
					}
				})
			})
		}
	})
}

func renderPieChart(c *ui.Context, pal *palette, labels []string, s iuiSeries, donut bool, height float32) {
	t := c.Theme()
	values := s.values
	slices := chart.Pie(values, 0.025)
	total := 0.0
	for _, v := range values {
		if v > 0 {
			total += v
		}
	}
	if total <= 0 {
		return
	}
	colors := make([]ui.Color, len(values))
	for i := range values {
		tone := ""
		if i < len(s.tones) {
			tone = s.tones[i]
		}
		colors[i] = seriesColor(c, pal, tone, i)
	}
	size := min(height, 180)
	ui.Row(c).Gap(20).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		ui.Box(c).Size(size, size).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			outer := min(r.W, r.H)/2 - 4
			inner := float32(0)
			if donut {
				inner = outer * 0.56
			}
			for i, sl := range slices {
				if sl.End <= sl.Start {
					continue
				}
				p.FillPath(chart.Sector(cx, cy, inner, outer, sl), colors[i])
			}
		})
		ui.Column(c).Grow(1).Basis(180).MinWidth(0).Gap(8).Children(func() {
			for i, lbl := range labels {
				if i >= len(values) || values[i] <= 0 {
					continue
				}
				pct := values[i] / total * 100
				valText := s.text(i)
				ui.Row(c).Key(i).Gap(8).AlignItems(ui.Center).Children(func() {
					dot(c, colors[i])
					ui.Text(c, lbl).FontSize(12.5).TextColor(t.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Text(c, fmt.Sprintf("%s (%.1f%%)", valText, pct)).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted).Shrink(0)
				})
			}
		})
	})
}

// thinTicks keeps every second label, or third and so on, of an axis in a
// chart this wide, so that they do not run into each other.
func thinTicks(c *ui.Context, ticks []chart.Tick, width float32) []chart.Tick {
	widest := float32(0)
	for _, tick := range ticks {
		w, _ := c.MeasureText(0, ui.Span{Text: tick.Label, Size: 11})
		widest = max(widest, w)
	}
	// The numbers up its side take about 56 of the width.
	room := max(width, 320) - 56
	every := int(math.Ceil(float64((widest + 8) * float32(len(ticks)) / room)))
	if every < 2 {
		return ticks
	}
	var kept []chart.Tick
	for i := 0; i < len(ticks); i += every {
		kept = append(kept, ticks[i])
	}
	return kept
}

// chartGrid is a plot's horizontal lines: the axis drawn, at zero or else at
// the foot, the others barely there, so the marks carry the figure.
func chartGrid(p *ui.Painter, r ui.Rect, pal *palette, y chart.Linear, ticks []chart.Tick) {
	axis := y.At(max(y.Lo, min(0, y.Hi)))
	for _, tick := range ticks {
		col := pal.hairline.Alpha(0.5)
		if math.Abs(float64(tick.At-axis)) < 1e-4 {
			col = pal.hairline
		}
		p.Line(r.X, chart.Y(r, tick.At), r.X+r.W, chart.Y(r, tick.At), 1, col)
	}
}

// chartLabelled reports whether a chart's marks carry their numbers, as a
// figure in a report does: one series, of few values.
func chartLabelled(series []iuiSeries) bool {
	return len(series) == 1 && len(series[0].values) <= 8
}

// chartScale is a chart's upward scale, with room over the highest mark for
// its number.
func chartScale(lo, hi float64, series []iuiSeries) chart.Linear {
	y := chart.NewLinear(lo, hi).Nice(4)
	y.Format = axisNumber
	if room := (y.Hi - y.Lo) * 0.16; chartLabelled(series) && y.Hi-hi < room {
		y.Hi = hi + room
	}
	return y
}

// axisNumber is a number up a chart's side, in the units a block's compact
// format has (core.js).
func axisNumber(v float64) string {
	num := func(v float64, digits int) string {
		p := math.Pow10(digits)
		return strconv.FormatFloat(math.Round(v*p)/p, 'f', -1, 64)
	}
	switch a := math.Abs(v); {
	case a >= 1e8:
		return num(v/1e8, 2) + "亿"
	case a >= 1e4:
		return num(v/1e4, 2) + "万"
	}
	return num(v, 6)
}

// chartValues writes each mark's number just above it, or none of them where
// they would run into each other: the readout has them then.
func chartValues(p *ui.Painter, r ui.Rect, pal *palette, xs []float32, y chart.Linear, series []iuiSeries, sel int) {
	if !chartLabelled(series) {
		return
	}
	s, t := series[0], p.Theme()
	n := min(len(xs), len(s.values))
	spans, widths := make([]ui.Span, n), make([]float32, n)
	for i := range n {
		col := t.TextMuted
		if i == sel {
			col = t.Text
		}
		spans[i] = ui.Span{Text: s.text(i), Size: 11.5, Weight: 600, Color: col}
		widths[i], _ = p.MeasureText(0, spans[i])
		if widths[i]+8 > r.W/float32(len(xs)) {
			return
		}
	}
	for i := range n {
		_, h := p.MeasureText(0, spans[i])
		p.RichText(r.X+xs[i]*r.W-widths[i]/2, chart.Y(r, y.At(max(s.values[i], min(0, y.Hi))))-h-8, 0, spans[i])
	}
}

package shell

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/yiyiSmallti/precinct-alcove/internal/smartui"
)

// Native GPU-accelerated chart renderers for Smart UI blocks using
// github.com/egoist/mygo/ui/chart. Supports bar, hbar (horizontal bar),
// line, area, pie, and donut charts with reactive expressions and interactive
// hover/keyboard selection.

type resolvedSeries struct {
	name   string
	values []float64
	color  ui.Color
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

func resolveChartData(c *ui.Context, pal *palette, env map[string]any, n smartui.Node) ([]string, []resolvedSeries) {
	if len(n.Series) > 0 {
		labels := make([]string, len(n.Labels))
		for i, l := range n.Labels {
			labels[i] = smartui.Interpolate(l, env)
		}
		maxN := len(labels)
		series := make([]resolvedSeries, 0, len(n.Series))
		for si, s := range n.Series {
			vals := make([]float64, 0, max(len(s.Values), len(s.Exprs)))
			if len(s.Exprs) > 0 {
				for _, ex := range s.Exprs {
					vals = append(vals, smartui.EvalNumber(ex, nil, env))
				}
			} else {
				vals = append(vals, s.Values...)
			}
			if len(vals) > maxN {
				maxN = len(vals)
			}
			series = append(series, resolvedSeries{
				name:   smartui.Interpolate(s.Name, env),
				values: vals,
				color:  seriesColor(c, pal, s.Tone, si),
			})
		}
		for len(labels) < maxN {
			labels = append(labels, fmt.Sprint(len(labels)+1))
		}
		return labels, series
	}

	if len(n.Items) > 0 {
		labels := make([]string, len(n.Items))
		vals := make([]float64, len(n.Items))
		for i, it := range n.Items {
			lbl := smartui.Interpolate(it.Label, env)
			if lbl == "" {
				lbl = smartui.Interpolate(it.Title, env)
			}
			labels[i] = lbl
			vals[i] = smartui.EvalNumber(it.Expr, it.Value, env)
		}
		return labels, []resolvedSeries{{
			name:   smartui.Interpolate(n.Title, env),
			values: vals,
			color:  seriesColor(c, pal, n.Tone, 0),
		}}
	}

	return nil, nil
}

func renderSmartChart(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	labels, series := resolveChartData(c, pal, env, n)
	if len(labels) == 0 || len(series) == 0 {
		return
	}
	t := c.Theme()
	kind := strings.ToLower(strings.TrimSpace(n.Kind))
	if kind == "" {
		kind = "bar"
	}
	height := n.Height
	if height <= 0 {
		height = 200
	}
	if height < 120 {
		height = 120
	}
	if height > 380 {
		height = 380
	}

	ui.Column(c).Key(path).Radius(radL).Border(1, pal.hairline).Background(pal.code).Padding(12, 16).Gap(8).AlignSelf(ui.Stretch).Children(func() {
		if n.Title != "" || n.Subtitle != "" {
			ui.Column(c).Gap(2).Children(func() {
				if n.Title != "" {
					ui.Text(c, smartui.Interpolate(n.Title, env)).FontSize(13.5).FontWeight(600).Selectable()
				}
				if n.Subtitle != "" {
					ui.Text(c, smartui.Interpolate(n.Subtitle, env)).FontSize(12).TextColor(t.TextMuted).Selectable()
				}
			})
		}

		// Legend for multi-series charts.
		if len(series) > 1 && kind != "pie" && kind != "donut" {
			ui.Row(c).Gap(12).Wrap().AlignItems(ui.Center).Children(func() {
				for si, s := range series {
					ui.Row(c).Key(si).Gap(4).AlignItems(ui.Center).Children(func() {
						dot(c, s.color)
						ui.Text(c, s.name).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
					})
				}
			})
		}

		switch kind {
		case "pie", "donut":
			renderPieChart(c, pal, env, n, labels, series[0].values, kind == "donut", height)
		case "hbar", "horizontal":
			renderHBarChart(c, pal, env, n, labels, series[0])
		case "line", "area":
			renderLineChart(c, pal, st, n, path, labels, series, kind == "area", height)
		default:
			renderBarChart(c, pal, st, n, path, labels, series, height)
		}
	})
}

func renderBarChart(c *ui.Context, pal *palette, st *smartui.RuntimeState, n smartui.Node, path string, labels []string, series []resolvedSeries, height float32) {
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
	x := chart.NewBand(labels...).Padding(0.28, 0.14)
	y := chart.NewLinear(lo, hi).Nice(4)
	yTicks := y.Ticks(4)
	xTicks := x.Ticks()

	sel, ok := st.ChartSelect[path]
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
			for _, tick := range yTicks {
				p.Line(r.X, chart.Y(r, tick.At), r.X+r.W, chart.Y(r, tick.At), 1, pal.hairline)
			}
		})
		describe := func(i int) string {
			if i < 0 || i >= len(labels) {
				return ""
			}
			var parts []string
			for _, s := range series {
				if i < len(s.values) {
					v := smartui.FormatValue(s.values[i], n.Format) + n.Unit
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
			st.ChartSelect[path] = sel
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
				col := s.color
				if len(n.Items) > i && n.Items[i].Tone != "" {
					col = toneColor(c, pal, n.Items[i].Tone)
				}
				if sel >= 0 && sel != i {
					col = col.Alpha(0.45)
				}
				tip := fmt.Sprintf("%s: %s%s", labels[i], smartui.FormatValue(v, n.Format), n.Unit)
				if len(series) > 1 && s.name != "" {
					tip = fmt.Sprintf("%s · %s: %s%s", labels[i], s.name, smartui.FormatValue(v, n.Format), n.Unit)
				}
				chart.Rect(c, sub, y.Span(0, v)).Radius(radS).Background(col).Tooltip(tip).Transition(barAnim)
			}
		}
	}).Height(height).Gap(8).AlignSelf(ui.Stretch)

	if sel >= 0 && sel < len(labels) {
		renderChartReadout(c, pal, n, labels[sel], series, sel)
	}
}

func renderLineChart(c *ui.Context, pal *palette, st *smartui.RuntimeState, n smartui.Node, path string, labels []string, series []resolvedSeries, filled bool, height float32) {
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
	y := chart.NewLinear(lo, hi).Nice(4)
	yTicks := y.Ticks(4)
	xTicks := x.Ticks()

	xs := make([]float32, len(labels))
	for i := range labels {
		xs[i] = x.At(i)
	}
	sel, ok := st.ChartSelect[path]
	if !ok {
		sel = -1
	}

	axisLabel := func(side chart.Side, tick chart.Tick) {
		ui.Text(c, tick.Label).NoWrap().FontSize(11).FontFeatures("tnum").TextColor(pal.subtle)
	}

	chart.Plot(c, chart.Axes{Left: yTicks, Bottom: xTicks, Label: axisLabel}, func(area ui.Element) {
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			for _, tick := range yTicks {
				p.Line(r.X, chart.Y(r, tick.At), r.X+r.W, chart.Y(r, tick.At), 1, pal.hairline)
			}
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
				if filled {
					p.FillPath(chart.Area(r, xs[:m], base, ys, chart.CurveLinear), s.color.Alpha(0.16))
				}
				p.StrokePath(chart.Line(r, xs[:m], ys, chart.CurveLinear), 2, s.color)
			}
		})
		describe := func(i int) string {
			if i < 0 || i >= len(labels) {
				return ""
			}
			return labels[i]
		}
		if chart.Select(c, area, &sel, xs, describe) {
			st.ChartSelect[path] = sel
		}
		if sel >= 0 && sel < len(labels) {
			chart.RuleX(c, xs[sel], 1).Background(t.Border)
			for _, s := range series {
				if sel < len(s.values) {
					chart.Point(c, xs[sel], y.At(s.values[sel]), 8, 8).Radius(radS).Background(s.color).Border(2, pal.content)
				}
			}
		}
	}).Height(height).Gap(8).AlignSelf(ui.Stretch)

	if sel >= 0 && sel < len(labels) {
		renderChartReadout(c, pal, n, labels[sel], series, sel)
	}
}

func renderChartReadout(c *ui.Context, pal *palette, n smartui.Node, label string, series []resolvedSeries, idx int) {
	t := c.Theme()
	ui.Row(c).Gap(12).Wrap().AlignItems(ui.Center).Padding(4, 8).Radius(radM).Background(pal.content).Border(1, pal.hairline).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(t.Text)
		for si, s := range series {
			if idx >= len(s.values) {
				continue
			}
			val := smartui.FormatValue(s.values[idx], n.Format) + n.Unit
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

func renderHBarChart(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, labels []string, s resolvedSeries) {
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
			col := s.color
			if len(n.Items) > i && n.Items[i].Tone != "" {
				col = toneColor(c, pal, n.Items[i].Tone)
			}
			valText := smartui.FormatValue(v, n.Format) + n.Unit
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

func renderPieChart(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, labels []string, values []float64, donut bool, height float32) {
	t := c.Theme()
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
		if len(n.Items) > i {
			tone = n.Items[i].Tone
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
				valText := smartui.FormatValue(values[i], n.Format) + n.Unit
				ui.Row(c).Key(i).Gap(8).AlignItems(ui.Center).Children(func() {
					dot(c, colors[i])
					ui.Text(c, lbl).FontSize(12.5).TextColor(t.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Text(c, fmt.Sprintf("%s (%.1f%%)", valText, pct)).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted).Shrink(0)
				})
			}
		})
	})
}

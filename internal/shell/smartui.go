package shell

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/smartui"
)

// Smart Interface (智能界面) native renderer for Markdown replies.
//
// Fenced blocks tagged smartui / ui / widget / alcove-ui (or chart /
// alcove-chart for chart shorthand) are compiled into native mygo/ui
// components styled with Alcove's Precinct design system. While a block is
// still streaming (b.Open), partial JSON is auto-closed so widgets materialize
// progressively, and ui.Local preserves any interactive state the user changes
// mid-stream.

type smartUIActionFunc func(prompt string)

// smartUICodeHandlers returns the markdown.Options.Code map for Smart UI and
// chart blocks. onPrompt, when non-nil, is invoked when a user clicks an
// action button that sends a follow-up prompt into the conversation.
func smartUICodeHandlers(pal *palette, onPrompt smartUIActionFunc) map[string]func(c *ui.Context, b *markdown.CodeBlockView) {
	full := func(c *ui.Context, b *markdown.CodeBlockView) {
		renderSmartUIBlock(c, pal, b, false, onPrompt)
	}
	chartOnly := func(c *ui.Context, b *markdown.CodeBlockView) {
		renderSmartUIBlock(c, pal, b, true, onPrompt)
	}
	return map[string]func(c *ui.Context, b *markdown.CodeBlockView){
		"smartui":      full,
		"ui":           full,
		"widget":       full,
		"alcove-ui":    full,
		"chart":        chartOnly,
		"alcove-chart": chartOnly,
	}
}

type smartUILocal struct {
	state   *smartui.RuntimeState
	lastSrc string
	lastDoc *smartui.Document
	lastErr error
	lastOp  bool
}

func renderSmartUIBlock(c *ui.Context, pal *palette, b *markdown.CodeBlockView, chartShorthand bool, onPrompt smartUIActionFunc) {
	src := b.Code()
	host := ui.Column(c).Key(fmt.Sprintf("smartui:%d", b.Index)).AlignSelf(ui.Stretch)
	loc := ui.Local(host, "state", func() smartUILocal {
		return smartUILocal{state: smartui.NewRuntimeState()}
	})

	if loc.lastSrc != src || loc.lastOp != b.Open {
		var doc *smartui.Document
		var err error
		if chartShorthand {
			doc, err = smartui.CompileChart(src, b.Open)
		} else {
			doc, err = smartui.Compile(src, b.Open)
		}
		loc.lastSrc = src
		loc.lastOp = b.Open
		if err == nil && doc != nil {
			loc.lastDoc = doc
			loc.lastErr = nil
			loc.state.Sync(doc)
		} else {
			loc.lastErr = err
			if !b.Open {
				loc.lastDoc = nil
			}
		}
	}

	// If a closed block is not valid Smart UI JSON (e.g. a user pasted a
	// non-JSON snippet tagged ```ui), fall back cleanly to the standard code
	// block so nothing is ever lost.
	if loc.lastDoc == nil {
		if b.Open {
			host.Children(func() {
				smartUIStreamingPlaceholder(c, pal)
			})
			return
		}
		host.Children(func() {
			markdown.DefaultCodeBlock(c, b)
		})
		return
	}

	doc := loc.lastDoc
	st := loc.state
	env := st.Env(doc)

	host.Children(func() {
		cardBox(c, pal, cardPlain).Padding(16).Gap(12).AlignSelf(ui.Stretch).Children(func() {
			smartUIHeader(c, pal, doc, st, b.Open)
			if st.ShowSource {
				markdown.DefaultCodeBlock(c, b)
				return
			}
			for i, node := range doc.Nodes() {
				renderSmartNode(c, pal, doc, st, env, node, fmt.Sprintf("n%d", i), onPrompt)
			}
		})
	})
}

func smartUIStreamingPlaceholder(c *ui.Context, pal *palette) {
	t := c.Theme()
	cardBox(c, pal, cardPlain).Padding(12, 16).AlignSelf(ui.Stretch).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(12, 12).TextColor(t.TextMuted)
			ui.Text(c, "正在构建智能界面…").FontSize(12.5).TextColor(t.TextMuted)
		})
	})
}

func smartUIHeader(c *ui.Context, pal *palette, doc *smartui.Document, st *smartui.RuntimeState, streaming bool) {
	t := c.Theme()
	title := smartui.Interpolate(doc.Title, st.Env(doc))
	sub := smartui.Interpolate(doc.Subtitle, st.Env(doc))
	if sub == "" {
		sub = smartui.Interpolate(doc.Description, st.Env(doc))
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			if title != "" {
				ui.Text(c, title).FontSize(16).FontWeight(600).Selectable()
			} else {
				ui.Text(c, "智能界面").FontSize(12.5).FontWeight(600).TextColor(t.TextMuted)
			}
			if sub != "" {
				ui.Text(c, sub).FontSize(12).LineHeight(1.45).TextColor(t.TextMuted).Selectable()
			}
		})
		if streaming {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(2, 8).Radius(radM).Background(pal.running.Alpha(0.1)).Shrink(0).Children(func() {
				ui.Spinner(c).Size(10, 10).TextColor(pal.running)
				ui.Text(c, "生成中").FontSize(11).FontWeight(500).TextColor(tagInk(t, pal, pal.running))
			})
		}
		if st.Dirty() && !st.ShowSource {
			if smallButton(c, btnGhost, "重置").Key("reset").Clicked() {
				st.Reset()
			}
		}
		toggleLabel := "源码"
		if st.ShowSource {
			toggleLabel = "界面"
		}
		if smallButton(c, btnGhost, toggleLabel).Key("src-toggle").Clicked() {
			st.ShowSource = !st.ShowSource
		}
	})
}

func renderSmartNode(c *ui.Context, pal *palette, doc *smartui.Document, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string, onPrompt smartUIActionFunc) {
	switch strings.ToLower(strings.TrimSpace(n.Type)) {
	case "column", "stack", "box":
		gap := smartGap(n.Gap, 12)
		ui.Column(c).Key(path).Gap(gap).AlignSelf(ui.Stretch).Children(func() {
			for i, ch := range n.Children {
				renderSmartNode(c, pal, doc, st, env, ch, fmt.Sprintf("%s.%d", path, i), onPrompt)
			}
		})
	case "row":
		gap := smartGap(n.Gap, 8)
		r := ui.Row(c).Key(path).Gap(gap).AlignItems(ui.Center).AlignSelf(ui.Stretch)
		if n.Wrap || len(n.Children) > 3 {
			r.Wrap()
		}
		r.Children(func() {
			for i, ch := range n.Children {
				renderSmartNode(c, pal, doc, st, env, ch, fmt.Sprintf("%s.%d", path, i), onPrompt)
			}
		})
	case "grid":
		gap := smartGap(n.Gap, 12)
		cols := n.Columns
		if cols <= 0 {
			cols = 2
		}
		if cols > 4 {
			cols = 4
		}
		basis := float32(640/cols - 16)
		if basis < 140 {
			basis = 140
		}
		ui.Row(c).Key(path).Gap(gap).Wrap().AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
			for i, ch := range n.Children {
				ui.Column(c).Key(fmt.Sprintf("g%d", i)).Grow(1).Basis(basis).MinWidth(0).Children(func() {
					renderSmartNode(c, pal, doc, st, env, ch, fmt.Sprintf("%s.%d", path, i), onPrompt)
				})
			}
		})
	case "card":
		renderSmartCard(c, pal, doc, st, env, n, path, onPrompt)
	case "divider":
		ui.Box(c).Key(path).Height(1).AlignSelf(ui.Stretch).Background(pal.hairline)
	case "heading":
		renderSmartHeading(c, pal, env, n, path)
	case "text", "paragraph":
		renderSmartText(c, pal, env, n, path)
	case "callout", "banner":
		renderSmartCallout(c, pal, env, n, path)
	case "chips", "tags":
		renderSmartChips(c, pal, env, n, path)
	case "metrics", "kpi", "stats":
		renderSmartMetrics(c, pal, env, n, path)
	case "progress", "meter":
		renderSmartProgress(c, pal, env, n, path)
	case "chart":
		renderSmartChart(c, pal, st, env, n, path)
	case "table":
		renderSmartTable(c, pal, st, env, n, path)
	case "timeline", "steps":
		renderSmartTimeline(c, pal, env, n, path)
	case "checklist":
		renderSmartChecklist(c, pal, st, env, n, path)
	case "tabs":
		renderSmartTabs(c, pal, doc, st, env, n, path, onPrompt)
	case "accordion", "collapsible":
		renderSmartAccordion(c, pal, doc, st, env, n, path, onPrompt)
	case "slider":
		renderSmartSlider(c, pal, st, env, n, path)
	case "number", "stepper":
		renderSmartNumber(c, pal, st, env, n, path)
	case "input", "textarea":
		renderSmartInput(c, pal, st, env, n, path)
	case "toggle", "switch":
		renderSmartToggle(c, pal, st, env, n, path)
	case "checkbox":
		renderSmartCheckbox(c, pal, st, env, n, path)
	case "select":
		renderSmartSelect(c, pal, st, env, n, path)
	case "segmented":
		renderSmartSegmented(c, pal, st, env, n, path)
	case "button":
		renderSmartButton(c, pal, st, env, n, path, onPrompt)
	}
}

func smartGap(v int, def float32) float32 {
	switch {
	case v <= 0:
		return def
	case v <= 4:
		return 4
	case v <= 8:
		return 8
	case v <= 12:
		return 12
	case v <= 16:
		return 16
	default:
		return 20
	}
}

func renderSmartCard(c *ui.Context, pal *palette, doc *smartui.Document, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string, onPrompt smartUIActionFunc) {
	t := c.Theme()
	box := ui.Column(c).Key(path).Padding(12, 16).Gap(8).Radius(radL).Border(1, pal.hairline).Background(pal.code).AlignSelf(ui.Stretch)
	if n.Tone != "" {
		col := toneColor(c, pal, n.Tone)
		box.Border(1, col.Alpha(0.28)).Background(col.Alpha(0.05))
	}
	box.Children(func() {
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
		for i, ch := range n.Children {
			renderSmartNode(c, pal, doc, st, env, ch, fmt.Sprintf("%s.%d", path, i), onPrompt)
		}
	})
}

func renderSmartHeading(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, path string) {
	txt := smartui.Interpolate(n.Text, env)
	if txt == "" {
		txt = smartui.Interpolate(n.Title, env)
	}
	if txt == "" {
		return
	}
	var size float32 = 16
	switch n.Level {
	case 1:
		size = 19
	case 3:
		size = 14
	}
	ui.Text(c, txt).Key(path).FontSize(size).FontWeight(600).Selectable()
}

func renderSmartText(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, path string) {
	t := c.Theme()
	txt := smartui.Interpolate(n.Text, env)
	if txt == "" && n.Expr != "" {
		txt = smartui.EvalDisplay(n.Expr, n.Value, n.Format, n.Unit, env)
	}
	if txt == "" {
		return
	}
	el := ui.Text(c, txt).Key(path).FontSize(13).LineHeight(1.55).Selectable()
	if n.Muted {
		el.TextColor(t.TextMuted)
	}
	if n.Tone != "" {
		el.TextColor(tagInk(t, pal, toneColor(c, pal, n.Tone)))
	}
	if n.Mono {
		el.Font(pal.mono).FontSize(12.5)
	}
	if n.Bold {
		el.FontWeight(600)
	}
}

func renderSmartCallout(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, path string) {
	t := c.Theme()
	tone := n.Tone
	if tone == "" {
		tone = "accent"
	}
	col := toneColor(c, pal, tone)
	ui.Row(c).Key(path).Padding(12, 12).Gap(8).AlignItems(ui.Start).Radius(radL).
		Background(col.Alpha(0.08)).Border(1, col.Alpha(0.2)).AlignSelf(ui.Stretch).Children(func() {
		ui.Box(c).Width(4).AlignSelf(ui.Stretch).Radius(radS).Background(col).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			if n.Title != "" {
				ui.Text(c, smartui.Interpolate(n.Title, env)).FontSize(13).FontWeight(600).TextColor(tagInk(t, pal, col)).Selectable()
			}
			if n.Text != "" {
				ui.Text(c, smartui.Interpolate(n.Text, env)).FontSize(12.5).LineHeight(1.5).TextColor(t.Text).Selectable()
			}
		})
	})
}

func renderSmartChips(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, path string) {
	ui.Row(c).Key(path).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
		for _, ch := range n.Chips {
			lbl := smartui.Interpolate(ch.Label, env)
			if lbl == "" {
				continue
			}
			if ch.Tone == "" {
				tag(c, pal, lbl)
			} else {
				toneTag(c, pal, ch.Tone, lbl)
			}
		}
		for _, it := range n.Items {
			lbl := smartui.Interpolate(it.Label, env)
			if lbl == "" {
				lbl = smartui.Interpolate(it.Title, env)
			}
			if lbl == "" {
				continue
			}
			if it.Tone == "" {
				tag(c, pal, lbl)
			} else {
				toneTag(c, pal, it.Tone, lbl)
			}
		}
	})
}

func renderSmartMetrics(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, path string) {
	if len(n.Items) == 0 {
		return
	}
	t := c.Theme()
	ui.Row(c).Key(path).Gap(8).Wrap().AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
		for i, it := range n.Items {
			val := smartui.EvalDisplay(it.Expr, it.Value, it.Format, it.Unit, env)
			lbl := smartui.Interpolate(it.Label, env)
			delta := smartui.Interpolate(it.Delta, env)
			ui.Column(c).Key(fmt.Sprintf("m%d", i)).Grow(1).Basis(140).MinWidth(0).
				Padding(12, 12).Gap(4).Radius(radL).Border(1, pal.hairline).Background(pal.code).Children(func() {
				if lbl != "" {
					ui.Text(c, lbl).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
				}
				valEl := ui.Text(c, val).FontSize(20).FontWeight(600).FontFeatures("tnum").Selectable()
				if it.Tone != "" {
					valEl.TextColor(tagInk(t, pal, toneColor(c, pal, it.Tone)))
				}
				if delta != "" {
					dCol := t.TextMuted
					if it.Tone != "" {
						dCol = tagInk(t, pal, toneColor(c, pal, it.Tone))
					} else if strings.HasPrefix(delta, "+") {
						dCol = pal.done
					} else if strings.HasPrefix(delta, "-") {
						dCol = t.Danger
					}
					ui.Text(c, delta).FontSize(11.5).FontFeatures("tnum").TextColor(dCol).SingleLine()
				}
			})
		}
	})
}

func renderSmartProgress(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, path string) {
	t := c.Theme()
	lo, hi := 0.0, 100.0
	if n.Min != nil {
		lo = *n.Min
	}
	if n.Max != nil && *n.Max > lo {
		hi = *n.Max
	}
	val := smartui.EvalNumber(n.Expr, n.Value, env)
	frac := float32(0)
	if hi > lo {
		frac = float32((val - lo) / (hi - lo))
	}
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	col := t.Accent
	if n.Tone != "" {
		col = toneColor(c, pal, n.Tone)
	}
	lbl := smartui.Interpolate(n.Label, env)
	readout := smartui.EvalDisplay(n.Expr, n.Value, n.Format, n.Unit, env)
	if n.Unit == "" && n.Format == "" && hi == 100 && lo == 0 {
		readout = fmt.Sprintf("%.0f%%", frac*100)
	}
	ui.Column(c).Key(path).Gap(4).AlignSelf(ui.Stretch).Children(func() {
		if lbl != "" || readout != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if lbl != "" {
					ui.Text(c, lbl).FontSize(12.5).TextColor(t.Text).Grow(1).MinWidth(0)
				}
				ui.Text(c, readout).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(t.TextMuted).Shrink(0)
			})
		}
		ui.Box(c).Height(8).AlignSelf(ui.Stretch).Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, pal.hairline, radS)
			if frac > 0 {
				w := max(radS*2, r.W*frac)
				if w > r.W {
					w = r.W
				}
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, col, radS)
			}
		})
	})
}

func renderSmartTabs(c *ui.Context, pal *palette, doc *smartui.Document, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string, onPrompt smartUIActionFunc) {
	if len(n.Tabs) == 0 {
		return
	}
	labels := make([]string, len(n.Tabs))
	for i, tp := range n.Tabs {
		labels[i] = smartui.Interpolate(tp.Label, env)
		if labels[i] == "" {
			labels[i] = fmt.Sprintf("标签 %d", i+1)
		}
	}
	sel := st.Tabs[path]
	if sel < 0 || sel >= len(n.Tabs) {
		sel = 0
	}
	ui.Column(c).Key(path).Gap(12).AlignSelf(ui.Stretch).Children(func() {
		if ui.Tabs(c, &sel, labels...).Changed() {
			st.Tabs[path] = sel
			if n.Bind != "" {
				st.Set(n.Bind, labels[sel])
			}
		}
		pane := n.Tabs[sel]
		ui.Column(c).Key(fmt.Sprintf("pane:%d", sel)).Gap(12).AlignSelf(ui.Stretch).Children(func() {
			for i, ch := range pane.Children {
				renderSmartNode(c, pal, doc, st, env, ch, fmt.Sprintf("%s.t%d.%d", path, sel, i), onPrompt)
			}
		})
	})
}

func renderSmartAccordion(c *ui.Context, pal *palette, doc *smartui.Document, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string, onPrompt smartUIActionFunc) {
	t := c.Theme()
	open, ok := st.Accordions[path]
	if !ok {
		open = n.Open
	}
	title := smartui.Interpolate(n.Title, env)
	if title == "" {
		title = smartui.Interpolate(n.Label, env)
	}
	ui.Column(c).Key(path).Radius(radL).Border(1, pal.hairline).Background(pal.code).AlignSelf(ui.Stretch).Children(func() {
		head := ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(title).Transition(fade)
		if head.Hovered() {
			head.Background(pal.hover)
		}
		head.Children(func() {
			arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle).Shrink(0)
			rot := float32(-90)
			if open {
				rot = 0
			}
			arrow.Rotate(arrow.AnimateTo("acc", rot, ui.Snappy))
			ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(t.Text).Grow(1).MinWidth(0)
		})
		if head.Clicked() {
			st.Accordions[path] = !open
			open = !open
		}
		if open {
			ui.Column(c).Padding(8, 12, 12).Gap(8).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				for i, ch := range n.Children {
					renderSmartNode(c, pal, doc, st, env, ch, fmt.Sprintf("%s.a%d", path, i), onPrompt)
				}
			})
		}
	})
}

func renderSmartTimeline(c *ui.Context, pal *palette, env map[string]any, n smartui.Node, path string) {
	if len(n.Items) == 0 {
		return
	}
	t := c.Theme()
	ui.Column(c).Key(path).Radius(radL).Border(1, pal.hairline).Background(pal.code).Padding(4, 0).AlignSelf(ui.Stretch).Children(func() {
		if n.Title != "" {
			ui.Text(c, smartui.Interpolate(n.Title, env)).FontSize(13.5).FontWeight(600).Padding(8, 12, 4)
		}
		last := len(n.Items) - 1
		for i, it := range n.Items {
			first, end := i == 0, i == last
			row := ui.Row(c).Key(i).Gap(12).AlignItems(ui.Start).Padding(8, 12)
			row.Draw(func(p *ui.Painter, r ui.Rect) {
				top, bot := r.Y, r.Y+r.H
				if first {
					top = r.Y + 14
				}
				if end {
					bot = r.Y + 14
				}
				if bot > top {
					p.Fill(ui.Rect{X: r.X + 12 + 4.5, Y: top, W: 1.5, H: bot - top}, pal.hairline, 0)
				}
			})
			row.Children(func() {
				// design-value: 圆点: 半径是边长的一半
				ui.Box(c).Size(10, 10).Radius(5).Background(toneColor(c, pal, it.Tone)).Border(2, pal.code).Margin(2, 0, 0).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						title := smartui.Interpolate(it.Title, env)
						if title == "" {
							title = smartui.Interpolate(it.Label, env)
						}
						ui.Text(c, title).FontSize(13).FontWeight(500).Selectable()
						for _, ch := range it.Chips {
							if ch.Tone == "" {
								tag(c, pal, smartui.Interpolate(ch.Label, env))
							} else {
								toneTag(c, pal, ch.Tone, smartui.Interpolate(ch.Label, env))
							}
						}
						if it.Time != "" {
							ui.Spacer(c)
							ui.Text(c, smartui.Interpolate(it.Time, env)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).SingleLine()
						}
					})
					if it.Text != "" {
						ui.Text(c, smartui.Interpolate(it.Text, env)).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).Selectable()
					}
				})
			})
		}
	})
}

func renderSmartChecklist(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	if len(n.Items) == 0 {
		return
	}
	t := c.Theme()
	doneCount := 0
	for i, it := range n.Items {
		key := fmt.Sprintf("%s.c%d", path, i)
		if it.ID != "" {
			key = path + "." + it.ID
		}
		checked, ok := st.Checklist[key]
		if !ok {
			checked = it.Checked
		}
		if checked {
			doneCount++
		}
	}
	frac := float32(doneCount) / float32(len(n.Items))
	ui.Column(c).Key(path).Radius(radL).Border(1, pal.hairline).Background(pal.code).Padding(12).Gap(8).AlignSelf(ui.Stretch).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			title := smartui.Interpolate(n.Title, env)
			if title == "" {
				title = "清单"
			}
			ui.Text(c, title).FontSize(13.5).FontWeight(600).Grow(1).MinWidth(0)
			ui.Text(c, fmt.Sprintf("%d / %d", doneCount, len(n.Items))).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
		})
		ui.Box(c).Height(6).AlignSelf(ui.Stretch).Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, pal.hairline, radS)
			if frac > 0 {
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(radS, r.W*frac), H: r.H}, pal.done, radS)
			}
		})
		for i, it := range n.Items {
			key := fmt.Sprintf("%s.c%d", path, i)
			if it.ID != "" {
				key = path + "." + it.ID
			}
			checked, ok := st.Checklist[key]
			if !ok {
				checked = it.Checked
			}
			lbl := smartui.Interpolate(it.Label, env)
			if lbl == "" {
				lbl = smartui.Interpolate(it.Title, env)
			}
			ui.Column(c).Key(key).Gap(2).Children(func() {
				if ui.Checkbox(c, &checked, lbl).Changed() {
					st.Checklist[key] = checked
					if n.Bind != "" {
						st.Set(n.Bind, float64(doneCount))
					}
				}
				if it.Note != "" {
					ui.Text(c, smartui.Interpolate(it.Note, env)).FontSize(11.5).TextColor(t.TextMuted).Padding(0, 0, 0, 24)
				}
			})
		}
	})
}

func renderSmartTable(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	if len(n.TableCols) == 0 && len(n.TableRows) == 0 {
		return
	}
	t := c.Theme()
	cols := n.TableCols
	if len(cols) == 0 && len(n.TableRows) > 0 {
		keys := make([]string, 0, len(n.TableRows[0]))
		for k := range n.TableRows[0] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			cols = append(cols, smartui.TableColumn{Key: k, Label: k})
		}
	}

	query := st.TableQuery[path]
	rows := make([]map[string]any, 0, len(n.TableRows))
	qLower := strings.ToLower(strings.TrimSpace(query))
	for _, row := range n.TableRows {
		if qLower != "" {
			matched := false
			for _, col := range cols {
				cell := smartui.EvalDisplay("", row[col.Key], col.Format, "", env)
				if strings.Contains(strings.ToLower(cell), qLower) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		rows = append(rows, row)
	}

	sortCol := st.SortCol[path]
	sortDesc := st.SortDesc[path]
	if sortCol != "" {
		sort.SliceStable(rows, func(i, j int) bool {
			vi, vj := rows[i][sortCol], rows[j][sortCol]
			fi, oki := asFloatStrict(vi)
			fj, okj := asFloatStrict(vj)
			less := false
			if oki && okj {
				less = fi < fj
			} else {
				less = smartui.FormatValue(vi, "") < smartui.FormatValue(vj, "")
			}
			if sortDesc {
				return !less
			}
			return less
		})
	}

	ui.Column(c).Key(path).Radius(radL).Border(1, pal.hairline).Background(pal.content).Clip().AlignSelf(ui.Stretch).Children(func() {
		if n.Title != "" || n.Searchable {
			ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(pal.code).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				if n.Title != "" {
					ui.Text(c, smartui.Interpolate(n.Title, env)).FontSize(13).FontWeight(600).Grow(1).MinWidth(0)
				} else {
					ui.Spacer(c)
				}
				if n.Searchable {
					if textField(c, pal, &query, btnS, true).Placeholder("筛选…").Width(160).Changed() {
						st.TableQuery[path] = query
					}
				}
			})
		}
		// Header row.
		ui.Row(c).Padding(8, 12).Gap(8).Background(pal.code).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			for ci, col := range cols {
				lbl := col.Label
				if lbl == "" {
					lbl = col.Key
				}
				if sortCol == col.Key {
					if sortDesc {
						lbl += " ↓"
					} else {
						lbl += " ↑"
					}
				}
				cell := ui.Row(c).Key(ci).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center)
				if col.Align == "right" {
					cell.Justify(ui.End)
				} else if col.Align == "center" {
					cell.Justify(ui.Center)
				}
				if n.Sortable {
					cell.Cursor(ui.CursorPointer).Focusable().Label(lbl)
				}
				cell.Children(func() {
					ui.Text(c, lbl).FontSize(12).FontWeight(600).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
				})
				if n.Sortable && cell.Clicked() {
					if st.SortCol[path] == col.Key {
						st.SortDesc[path] = !st.SortDesc[path]
					} else {
						st.SortCol[path] = col.Key
						st.SortDesc[path] = false
					}
				}
			}
		})
		// Data rows.
		if len(rows) == 0 {
			ui.Text(c, "没有匹配的数据").FontSize(12.5).TextColor(pal.subtle).Padding(12).TextAlign(ui.Center)
			return
		}
		for ri, row := range rows {
			rEl := ui.Row(c).Key(ri).Padding(8, 12).Gap(8).AlignItems(ui.Center)
			if ri > 0 {
				rEl.BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline)
			}
			rEl.Children(func() {
				for ci, col := range cols {
					val := smartui.EvalDisplay("", row[col.Key], col.Format, "", env)
					cell := ui.Row(c).Key(ci).Grow(1).Basis(0).MinWidth(0)
					if col.Align == "right" {
						cell.Justify(ui.End)
					} else if col.Align == "center" {
						cell.Justify(ui.Center)
					}
					cell.Children(func() {
						ui.Text(c, val).FontSize(12.5).FontFeatures("tnum").TextColor(t.Text).Selectable().SingleLine().Ellipsis("…")
					})
				}
			})
		}
	})
}

func asFloatStrict(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	default:
		return 0, false
	}
}

func renderSmartSlider(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	t := c.Theme()
	lo, hi := 0.0, 100.0
	if n.Min != nil {
		lo = *n.Min
	}
	if n.Max != nil && *n.Max > lo {
		hi = *n.Max
	}
	step := 0.0
	if n.Step != nil && *n.Step > 0 {
		step = *n.Step
	}
	def := lo
	if n.Value != nil {
		def = smartui.EvalNumber("", n.Value, env)
	}
	key := n.Bind
	if key == "" {
		key = path
	}
	cur := st.Float(key, def)
	if cur < lo {
		cur = lo
	}
	if cur > hi {
		cur = hi
	}
	lbl := smartui.Interpolate(n.Label, env)
	readout := smartui.FormatValue(cur, n.Format)
	if n.Unit != "" {
		readout += n.Unit
	}
	ui.Column(c).Key(path).Gap(4).AlignSelf(ui.Stretch).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if lbl != "" {
				ui.Text(c, lbl).FontSize(12.5).FontWeight(500).TextColor(t.Text).Grow(1).MinWidth(0)
			}
			ui.Text(c, readout).FontSize(12.5).FontWeight(600).FontFeatures("tnum").TextColor(t.Accent).Shrink(0)
		})
		var el ui.Element
		if step > 0 && (hi-lo)/step <= 24 {
			el = ui.StepSlider(c, &cur, lo, hi, step)
		} else {
			el = ui.Slider(c, &cur, lo, hi)
		}
		if el.AlignSelf(ui.Stretch).Changed() {
			if step > 0 {
				cur = lo + math.Round((cur-lo)/step)*step
				if cur < lo {
					cur = lo
				}
				if cur > hi {
					cur = hi
				}
			}
			st.Set(key, cur)
		}
	})
}

func renderSmartNumber(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	t := c.Theme()
	lo, hi, step := -1e9, 1e9, 1.0
	if n.Min != nil {
		lo = *n.Min
	}
	if n.Max != nil {
		hi = *n.Max
	}
	if n.Step != nil && *n.Step > 0 {
		step = *n.Step
	}
	key := n.Bind
	if key == "" {
		key = path
	}
	cur := st.Float(key, smartui.EvalNumber("", n.Value, env))
	lbl := smartui.Interpolate(n.Label, env)
	ui.Row(c).Key(path).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		if lbl != "" {
			ui.Text(c, lbl).FontSize(12.5).FontWeight(500).TextColor(t.Text).Grow(1).MinWidth(0)
		}
		if ui.NumberInput(c, &cur, lo, hi, step).Width(120).Changed() {
			st.Set(key, cur)
		}
		if n.Unit != "" {
			ui.Text(c, n.Unit).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		}
	})
}

func renderSmartInput(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	t := c.Theme()
	key := n.Bind
	if key == "" {
		key = path
	}
	cur := st.String(key, smartui.FormatValue(n.Value, ""))
	lbl := smartui.Interpolate(n.Label, env)
	ui.Column(c).Key(path).Gap(4).AlignSelf(ui.Stretch).Children(func() {
		if lbl != "" {
			ui.Text(c, lbl).FontSize(12.5).FontWeight(500).TextColor(t.Text)
		}
		var el ui.Element
		if n.Multiline || strings.EqualFold(n.Type, "textarea") {
			el = areaField(c, pal, &cur, btnM, true)
		} else {
			el = textField(c, pal, &cur, btnM, true)
		}
		if n.Placeholder != "" {
			el.Placeholder(n.Placeholder)
		}
		if el.AlignSelf(ui.Stretch).Changed() {
			st.Set(key, cur)
		}
	})
}

func renderSmartToggle(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	t := c.Theme()
	key := n.Bind
	if key == "" {
		key = path
	}
	on := st.Bool(key, false)
	lbl := smartui.Interpolate(n.Label, env)
	ui.Row(c).Key(path).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			if lbl != "" {
				ui.Text(c, lbl).FontSize(13).TextColor(t.Text)
			}
			if n.Help != "" {
				ui.Text(c, smartui.Interpolate(n.Help, env)).FontSize(11.5).TextColor(t.TextMuted)
			}
		})
		if toggle(c, &on).Label(lbl).Changed() {
			st.Set(key, on)
		}
	})
}

func renderSmartCheckbox(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	key := n.Bind
	if key == "" {
		key = path
	}
	on := st.Bool(key, false)
	lbl := smartui.Interpolate(n.Label, env)
	if ui.Checkbox(c, &on, lbl).Key(path).Changed() {
		st.Set(key, on)
	}
}

func renderSmartSelect(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	if len(n.Options) == 0 {
		return
	}
	t := c.Theme()
	key := n.Bind
	if key == "" {
		key = path
	}
	labels := make([]string, len(n.Options))
	curVal := st.String(key, n.Options[0].Value)
	curLabel := n.Options[0].Label
	for i, opt := range n.Options {
		labels[i] = opt.Label
		if opt.Value == curVal || opt.Label == curVal {
			curLabel = opt.Label
		}
	}
	lbl := smartui.Interpolate(n.Label, env)
	ui.Row(c).Key(path).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		if lbl != "" {
			ui.Text(c, lbl).FontSize(12.5).FontWeight(500).TextColor(t.Text).Grow(1).MinWidth(0)
		}
		if ui.Select(c, &curLabel, labels).Label(lbl).Width(180).Changed() {
			for _, opt := range n.Options {
				if opt.Label == curLabel {
					st.Set(key, opt.Value)
					break
				}
			}
		}
	})
}

func renderSmartSegmented(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string) {
	if len(n.Options) == 0 {
		return
	}
	t := c.Theme()
	key := n.Bind
	if key == "" {
		key = path
	}
	labels := make([]string, len(n.Options))
	curVal := st.String(key, n.Options[0].Value)
	sel := 0
	for i, opt := range n.Options {
		labels[i] = opt.Label
		if opt.Value == curVal || opt.Label == curVal {
			sel = i
		}
	}
	lbl := smartui.Interpolate(n.Label, env)
	ui.Row(c).Key(path).Gap(8).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
		if lbl != "" {
			ui.Text(c, lbl).FontSize(12.5).FontWeight(500).TextColor(t.Text).Shrink(0)
		}
		if ui.Segmented(c, &sel, labels...).Label(lbl).Changed() {
			st.Set(key, n.Options[sel].Value)
		}
	})
}

func renderSmartButton(c *ui.Context, pal *palette, st *smartui.RuntimeState, env map[string]any, n smartui.Node, path string, onPrompt smartUIActionFunc) {
	lbl := smartui.Interpolate(n.Label, env)
	if lbl == "" {
		lbl = "执行"
	}
	lv := styledLevel(n.Style)
	usable := n.Prompt == "" || onPrompt != nil || len(n.Set) > 0 || n.Reset
	if usableButton(c, lv, lbl, usable).Key(path).Clicked() && usable {
		if n.Reset {
			st.Reset()
		}
		for k, v := range n.Set {
			if exprStr, ok := v.(string); ok && strings.Contains(exprStr, "{{") {
				st.Set(k, smartui.Interpolate(exprStr, env))
			} else {
				st.Set(k, v)
			}
		}
		if n.Prompt != "" && onPrompt != nil {
			onPrompt(smartui.Interpolate(n.Prompt, env))
		}
	}
}

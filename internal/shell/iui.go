package shell

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/iui"
)

// Intelligent UI in replies: a ```ui block, written by the model for this
// one answer, drawn with native views in the conversation's own look. The
// block's code runs in package iui, off the window's thread; this file
// draws the tree it leaves and sends back what the user does.

// iuiCall is a handler of the tree to run.
type iuiCall struct {
	id   int
	args []any
}

// iuiBlock is one block. The shell's lock guards it, but for prog, which
// only the run in progress touches.
type iuiBlock struct {
	prog    *iui.Program
	src     string // the source as last drawn, and whether more is coming
	open    bool
	ran     string // what the last run took
	ranOpen bool
	calls   []iuiCall
	running bool
	gen     int // counts the messages that took this block's place
	tree    []*iui.Node
	err     string
	source  bool
	// held is what the user set a control to while the block's code has not
	// answered yet, by node key: a slider stays under the pointer.
	held   map[string]any
	picked map[string]int  // the open tab, the chosen chart point
	folds  map[string]bool // Details the user opened or closed
	sorts  map[string]int  // a table's column + 1, negative when descending
	svgs   map[string]*ui.SVG
	md     *markdown.Options
	mdBase *markdown.Options
}

func newIUIBlock() iuiBlock {
	return iuiBlock{held: map[string]any{}, picked: map[string]int{}, folds: map[string]bool{}, sorts: map[string]int{}, svgs: map[string]*ui.SVG{}}
}

// iuiView draws a block in one frame.
type iuiView struct {
	s     *Shell
	c     *ui.Context
	pal   *palette
	b     *iuiBlock
	draft func() *string
	cards int     // how many cards the node being drawn is inside
	wide  float32 // the widest figure of the row being drawn, at full size
}

func (s *Shell) intelligentUI(c *ui.Context, pal *palette, cb *markdown.CodeBlockView, draft func() *string) {
	box := ui.Column(c).Key(fmt.Sprintf("iui:%d", cb.Index)).MinWidth(0).AlignSelf(ui.Stretch)
	b := blockState(s, box, "iui", cb.Index, newIUIBlock)
	src := cb.Code()
	if cb.Open {
		src = strings.TrimSuffix(strings.TrimRight(src, "\n"), streamCaret) // the live text's caret
	}
	if b.src != "" && !strings.HasPrefix(src, strings.TrimRight(b.src, "`~ \n")) {
		// (The closing fence arrives a character at a time, first as text.)
		// Another message in its place shares nothing with it. A run still
		// going finds the count changed and drops its result.
		gen := b.gen + 1
		*b = newIUIBlock()
		b.gen = gen
	}
	b.src, b.open = src, cb.Open
	if b.md == nil || b.mdBase != pal.md {
		b.md = &markdown.Options{Theme: pal.md.Theme, Extensions: pal.md.Extensions, OnLink: pal.md.OnLink}
		b.mdBase = pal.md
	}
	s.pumpIUI(b, draft)
	v := &iuiView{s: s, c: c, pal: pal, b: b, draft: draft}
	box.Children(func() {
		failed := b.err != "" && len(b.tree) == 0
		if b.source || failed {
			if failed {
				ui.Text(c, fmt.Sprintf(tx("这个界面没能画出来：%s"), b.err)).FontSize(12.5).TextColor(c.Theme().TextMuted).Padding(0, 0, 8).Selectable()
			}
			markdown.DefaultCodeBlock(c, cb)
		} else if len(b.tree) == 0 {
			ui.Row(c).Key("wait").Gap(8).AlignItems(ui.Center).Padding(4, 0).Children(func() {
				ui.Spinner(c).Size(12, 12).TextColor(c.Theme().TextMuted)
				ui.Text(c, tx("正在画界面…")).FontSize(12.5).TextColor(c.Theme().TextMuted)
			})
			return
		} else {
			ui.Column(c).Key("body").Gap(16).AlignSelf(ui.Stretch).Children(func() { v.nodes(b.tree) })
			if b.err != "" {
				ui.Text(c, fmt.Sprintf(tx("有一部分没能画出来：%s"), b.err)).FontSize(12).TextColor(c.Theme().TextMuted).Padding(8, 0, 0).Selectable()
			}
		}
		if cb.Open || failed {
			return
		}
		ui.Row(c).Key("foot").Justify(ui.End).Children(func() {
			label, ic := tx("查看源码"), icCode
			if b.source {
				label, ic = tx("查看界面"), icImage
			}
			if iconButton(c, pal, ic, label, false).Clicked() {
				b.source = !b.source
			}
		})
	})
}

// pumpIUI starts the block's next run when one is due: what the user did
// first, then the newest source. One runs at a time, so a fast stream only
// ever has its latest text compiled.
func (s *Shell) pumpIUI(b *iuiBlock, draft func() *string) {
	stale := b.ran != b.src || b.ranOpen != b.open
	if b.running || !stale && len(b.calls) == 0 {
		return
	}
	b.running = true
	prog, src, open, calls, gen := b.prog, b.src, b.open, b.calls, b.gen
	b.calls = nil
	go func() {
		var res iui.Result
		var err error
		ask := ""
		if prog == nil {
			prog, err = iui.New()
		}
		for _, call := range calls {
			if err != nil {
				break
			}
			if res, err = prog.Invoke(call.id, call.args...); res.Ask != "" {
				ask = res.Ask
			}
		}
		if err == nil && stale {
			res, err = prog.Update(src, open)
		}
		s.post(func() {
			if b.gen != gen {
				return // another message took the block's place
			}
			b.prog, b.running = prog, false
			if stale {
				b.ran, b.ranOpen = src, open
			}
			switch {
			case err != nil && !open:
				b.err = err.Error()
			case err == nil:
				b.tree, b.err = res.Tree, res.Error
			}
			if len(b.calls) == 0 {
				clear(b.held)
			}
			if ask != "" && draft != nil {
				if input := draft(); input != nil {
					appendVisualDraft(input, ask)
				}
			}
			s.pumpIUI(b, draft)
		})
	}()
}

// ---- properties ----

func iuiStr(p map[string]any, key string) string {
	switch v := p[key].(type) {
	case string:
		return v
	case float64:
		return strings.TrimSuffix(fmt.Sprintf("%.2f", v), ".00")
	}
	return ""
}

func iuiNum(p map[string]any, key string, def float64) float64 {
	if v, ok := p[key].(float64); ok {
		return v
	}
	return def
}

func iuiOn(p map[string]any, key string) bool { v, _ := p[key].(bool); return v }

func iuiList(p map[string]any, key string) []map[string]any {
	list, _ := p[key].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, it := range list {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// send runs node's handler named on with args, if it has one.
func (v *iuiView) send(n *iui.Node, on string, args ...any) {
	id, ok := n.Props[on].(float64)
	if !ok {
		return
	}
	if len(args) == 1 {
		v.b.held[n.Key] = args[0]
		// Only where a drag ends matters once it is behind.
		if k := len(v.b.calls); k > 0 && v.b.calls[k-1].id == int(id) {
			v.b.calls = v.b.calls[:k-1]
		}
	}
	v.b.calls = append(v.b.calls, iuiCall{int(id), args})
	v.s.pumpIUI(v.b, v.draft)
}

// iuiHeld is a control's value: what the user just set, else the tree's.
func iuiHeld[T any](v *iuiView, n *iui.Node, value T) T {
	if h, ok := v.b.held[n.Key].(T); ok {
		return h
	}
	return value
}

// iuiGap puts a gap on the spacing scale.
func iuiGap(g, def float64) float32 {
	if g <= 0 {
		g = def
	}
	for _, step := range []float32{4, 8, 12, 16} {
		if float32(g) <= step {
			return step
		}
	}
	return 20
}

// ---- components ----

func (v *iuiView) nodes(list []*iui.Node) {
	for _, n := range list {
		v.node(n)
	}
}

func (v *iuiView) node(n *iui.Node) {
	c, pal, t, p := v.c, v.pal, v.c.Theme(), n.Props
	switch n.Type {
	case "Box", "Tab":
		el := ui.Column(c).Key(n.Key).Gap(iuiGap(iuiNum(p, "gap", 0), 12)).MinWidth(0).AlignSelf(ui.Stretch)
		if iuiStr(p, "align") == "center" {
			el.AlignItems(ui.Center)
		}
		el.Children(func() { v.nodes(n.Kids) })
	case "Row":
		el := ui.Row(c).Key(n.Key).Gap(iuiGap(iuiNum(p, "gap", 0), 8)).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch)
		switch iuiStr(p, "justify") {
		case "between", "space-between":
			el.Justify(ui.SpaceBetween)
		case "center":
			el.Justify(ui.Center)
		case "end":
			el.Justify(ui.End)
		}
		el.Children(func() {
			defer v.figures(n)()
			for _, k := range n.Kids {
				switch k.Type {
				// These fill a line; in a row they share it.
				case "Box", "Card", "Metric", "Chart", "Table", "Slider", "Progress", "Input", "Svg", "Callout", "Grid", "Tabs", "Details", "Timeline", "Markdown":
					ui.Column(c).Key("in:" + k.Key).Grow(1).Basis(180).MinWidth(0).AlignSelf(ui.Stretch).Children(func() { v.node(k) })
				default:
					v.node(k)
				}
			}
		})
	case "Grid":
		cols := min(max(iuiNum(p, "columns", 2), 1), 4)
		basis := float32(max(640/cols-24, 132))
		ui.Row(c).Key(n.Key).Gap(iuiGap(iuiNum(p, "gap", 0), 12)).Wrap().AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
			defer v.figures(n)()
			for _, k := range n.Kids {
				ui.Column(c).Key("in:" + k.Key).Grow(1).Basis(basis).MinWidth(0).Children(func() { v.node(k) })
			}
		})
	case "Card":
		box := ui.Column(c).Key(n.Key).Padding(16, 20).Gap(iuiGap(iuiNum(p, "gap", 0), 12)).Radius(radXL).Border(1, pal.hairline).Background(pal.card).MinWidth(0).Grow(1).AlignSelf(ui.Stretch)
		if tone := iuiStr(p, "tone"); tone != "" {
			col := toneColor(c, pal, tone)
			box.Border(1, col.Alpha(0.28)).Background(col.Alpha(0.05))
		}
		box.Children(func() {
			v.cards++
			defer func() { v.cards-- }()
			defer v.figures(n)()
			v.head(p)
			v.nodes(n.Kids)
		})
	case "Divider":
		ui.Box(c).Key(n.Key).Height(1).AlignSelf(ui.Stretch).Background(pal.hairline)
	case "Heading":
		level := iuiNum(p, "level", 2)
		size := map[float64]float32{1: 22, 3: 15}[level]
		if size == 0 {
			size = 17
		}
		weight := 600
		if level == 1 {
			weight = 700
		}
		ui.Text(c, iuiStr(p, "text")).Key(n.Key).FontSize(size).FontWeight(weight).LineHeight(1.35).Selectable()
	case "Text":
		v.text(n)
	case "Markdown":
		ui.Column(c).Key(n.Key).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			if v.b.open {
				markdown.Stream(c, iuiStr(p, "text"), v.b.md)
			} else {
				markdown.View(c, iuiStr(p, "text"), v.b.md)
			}
		})
	case "Badge":
		// In a line of its own, so that a column does not stretch it.
		ui.Row(c).Key(n.Key).Children(func() {
			if tone := iuiStr(p, "tone"); tone != "" {
				toneTag(c, pal, tone, iuiStr(p, "text"))
			} else {
				tag(c, pal, iuiStr(p, "text"))
			}
		})
	case "Callout":
		tone := iuiStr(p, "tone")
		if tone == "" {
			tone = "accent"
		}
		col := toneColor(c, pal, tone)
		ink := tagInk(t, pal, col)
		mark := icBulb
		switch tone {
		case "done":
			mark = icCheck
		case "waiting", "danger":
			mark = icAlert
		}
		ui.Row(c).Key(n.Key).Padding(12, 16).Gap(12).AlignItems(ui.Start).Radius(radXL).Background(col.Alpha(0.09)).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			ui.Column(c).Size(24, 24).Shrink(0).Radius(radXL).Background(col.Alpha(0.16)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Icon(c, mark).Size(12, 12).TextColor(ink)
			})
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Padding(2, 0).Children(func() {
				if title := iuiStr(p, "title"); title != "" {
					ui.Text(c, title).FontSize(13.5).FontWeight(600).TextColor(ink).Selectable()
				}
				if iuiStr(p, "text") != "" {
					v.text(n)
				}
				v.nodes(n.Kids)
			})
		})
	case "Metric":
		v.metric(n)
	case "Progress":
		v.progress(n)
	case "Chart":
		v.chart(n)
	case "Table":
		v.table(n)
	case "Timeline":
		v.timeline(n)
	case "Tabs":
		v.tabs(n)
	case "Details":
		v.details(n)
	case "Svg":
		v.svg(n)
	case "Button":
		usable := !iuiOn(p, "disabled")
		// A block's buttons are pills, as a card's actions are on the web.
		if usableButton(c.Key(n.Key), styledLevel(map[string]string{"primary": "primary", "danger": "danger"}[iuiStr(p, "tone")+iuiStr(p, "variant")]), iuiStr(p, "text"), usable).Radius(btnM.h/2).Clicked() && usable {
			v.send(n, "onClick")
		}
	default:
		v.control(n)
	}
}

func (v *iuiView) head(p map[string]any) {
	title, sub := iuiStr(p, "title"), iuiStr(p, "subtitle")
	if title == "" && sub == "" {
		return
	}
	ui.Column(v.c).Key("head").Gap(2).Children(func() {
		if title != "" {
			ui.Text(v.c, title).FontSize(15).FontWeight(600).Selectable()
		}
		if sub != "" {
			ui.Text(v.c, sub).FontSize(12).TextColor(v.c.Theme().TextMuted).Selectable()
		}
	})
}

func (v *iuiView) text(n *iui.Node) {
	c, p, t := v.c, n.Props, v.c.Theme()
	size := map[string]float32{"small": 12, "large": 16}[iuiStr(p, "size")]
	if size == 0 {
		size = 13.5
	}
	col := t.Text
	if iuiOn(p, "muted") {
		col = t.TextMuted
	}
	if tone := iuiStr(p, "tone"); tone != "" && n.Type == "Text" {
		col = tagInk(t, v.pal, toneColor(c, v.pal, tone))
	}
	weight := 400
	if iuiOn(p, "bold") {
		weight = 600
	}
	var el ui.Element
	if runs := iuiList(p, "runs"); len(runs) > 0 {
		spans := make([]ui.Span, len(runs))
		for i, r := range runs {
			style := iuiStr(r, "y")
			sp := ui.Span{Text: iuiStr(r, "s"), Size: size, Weight: weight, Color: col, Italic: strings.Contains(style, "i")}
			if strings.Contains(style, "b") {
				sp.Weight = 600
			}
			if strings.Contains(style, "c") {
				sp.Font, sp.Background, sp.Radius = v.pal.mono, v.pal.code, radS
			}
			if strings.Contains(style, "h") { // a <mark>: the line to take away
				sp.Background, sp.Radius = t.Accent.Alpha(0.16), radS
			}
			spans[i] = sp
		}
		el = ui.RichText(c, spans...)
	} else {
		el = ui.Text(c, iuiStr(p, "text")).FontSize(size).FontWeight(weight).TextColor(col)
	}
	el.Key("t:" + n.Key).LineHeight(1.6).MinWidth(0).Selectable()
	if iuiStr(p, "align") == "center" {
		el.TextAlign(ui.Center).AlignSelf(ui.Stretch)
	}
}

// A figure's size, and the least it shrinks to so as to keep to its line.
const (
	iuiFigure    float32 = 28
	iuiFigureMin float32 = 13
)

// figures makes the figures among a row's kids one size, that of the widest,
// until what it returns is called.
func (v *iuiView) figures(n *iui.Node) func() {
	was := v.wide
	v.wide = 0
	for _, k := range n.Kids {
		if k.Type == "Metric" {
			v.wide = max(v.wide, v.figureWidth(k))
		}
	}
	return func() { v.wide = was }
}

func (v *iuiView) figureWidth(n *iui.Node) float32 {
	w, _ := v.c.MeasureText(0, ui.Span{Text: iuiStr(n.Props, "shown"), Size: iuiFigure, Weight: 650})
	return w * 1.06 // its digits are drawn one width, a little over their own
}

func (v *iuiView) metric(n *iui.Node) {
	c, pal, p, t := v.c, v.pal, n.Props, v.c.Theme()
	ink := t.Text
	if tone := iuiStr(p, "tone"); tone != "" {
		ink = tagInk(t, pal, toneColor(c, pal, tone))
	}
	// A figure stands bare in a card; out of one it takes a card's ground.
	box := ui.Column(c).Key(n.Key).Gap(4).MinWidth(0).Grow(1).AlignSelf(ui.Stretch)
	if v.cards == 0 {
		box.Padding(16, 20).Radius(radXL).Border(1, pal.hairline).Background(pal.card)
	}
	size, room := iuiFigure, box.LayoutBounds().W
	if room == 0 {
		c.Invalidate() // its width is known from the next frame on
	} else {
		if v.cards == 0 {
			room -= 2 * 20
		}
		if wide := max(v.wide, v.figureWidth(n)); wide > room {
			size = max(iuiFigureMin, float32(math.Floor(float64(iuiFigure*room/wide))))
		}
	}
	box.Children(func() {
		if label := iuiStr(p, "label"); label != "" {
			ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		}
		// design-value: a figure is the headline of its block, as a dashboard's is
		ui.Text(c, iuiStr(p, "shown")).FontSize(size).FontWeight(650).LineHeight(1.2).FontFeatures("tnum").TextColor(ink).Selectable()
		if delta := iuiStr(p, "delta"); delta != "" {
			// A rise reads 正常 and a fall 有问题, unless the block says
			// otherwise with inverse, as for a cost. The sign becomes an
			// arrow; the block may also have written one.
			up, down := "done", "danger"
			if iuiOn(p, "inverse") {
				up, down = down, up
			}
			col, mark := t.TextMuted, (*ui.SVG)(nil)
			switch r, _ := utf8.DecodeRuneInString(delta); r {
			case '+', '\u25b2':
				col, mark = tagInk(t, pal, toneColor(c, pal, up)), icRise
			case '-', '\u2212', '\u25bc':
				col, mark = tagInk(t, pal, toneColor(c, pal, down)), icFall
			}
			ui.Row(c).Key("delta").Gap(4).AlignItems(ui.Center).MinWidth(0).Children(func() {
				if mark != nil {
					ui.Icon(c, mark).Size(12, 12).TextColor(col).Shrink(0)
				}
				// design-value: these are trimmed off what the block wrote; the arrow is drawn as an icon
				ui.Text(c, strings.TrimLeft(delta, "+-\u2212\u25b2\u25bc ")).FontSize(12.5).FontWeight(600).FontFeatures("tnum").TextColor(col).SingleLine().Ellipsis("…")
			})
		}
	})
}

// labelled is a control's label with a reading at its end.
func (v *iuiView) labelled(label, shown string) {
	if label == "" && shown == "" {
		return
	}
	t := v.c.Theme()
	ui.Row(v.c).Key("label").Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(v.c, label).FontSize(12.5).FontWeight(500).Grow(1).MinWidth(0)
		ui.Text(v.c, shown).FontSize(12.5).FontWeight(600).FontFeatures("tnum").TextColor(t.TextMuted).Shrink(0)
	})
}

func (v *iuiView) bar(frac float64, col ui.Color) {
	track := v.pal.hairline
	ui.Box(v.c).Key("bar").Height(8).AlignSelf(ui.Stretch).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, track, radS)
		if frac > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(radS*2, r.W*float32(min(frac, 1))), H: r.H}, col, radS)
		}
	})
}

func (v *iuiView) progress(n *iui.Node) {
	p := n.Props
	lo, hi := iuiNum(p, "min", 0), iuiNum(p, "max", 100)
	tone := iuiStr(p, "tone")
	if tone == "" {
		tone = "accent"
	}
	ui.Column(v.c).Key(n.Key).Gap(4).AlignSelf(ui.Stretch).Children(func() {
		v.labelled(iuiStr(p, "label"), iuiStr(p, "shown"))
		v.bar((iuiNum(p, "value", 0)-lo)/(hi-lo), toneColor(v.c, v.pal, tone))
	})
}

func (v *iuiView) tabs(n *iui.Node) {
	if len(n.Kids) == 0 {
		return
	}
	c := v.c
	labels := make([]string, len(n.Kids))
	for i, k := range n.Kids {
		if labels[i] = iuiStr(k.Props, "label"); labels[i] == "" {
			labels[i] = fmt.Sprint(i + 1)
		}
	}
	at := v.b.picked[n.Key]
	if at >= len(n.Kids) {
		at = 0
	}
	ui.Column(c).Key(n.Key).Gap(12).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
		if ui.Segmented(c, &at, labels...).AlignSelf(ui.Start).Changed() {
			v.b.picked[n.Key] = at
		}
		v.node(n.Kids[at])
	})
}

func (v *iuiView) details(n *iui.Node) {
	c, pal, p := v.c, v.pal, n.Props
	open, ok := v.b.folds[n.Key]
	if !ok {
		open = iuiOn(p, "open")
	}
	title := iuiStr(p, "title")
	ui.Column(c).Key(n.Key).Radius(radL).Border(1, pal.hairline).Background(pal.card).Clip().MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
		head := ui.Row(c).Key("head").Padding(8, 12).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(title).Transition(fade)
		if head.Hovered() {
			head.Background(pal.hover)
		}
		head.Children(func() {
			arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle).Shrink(0)
			turn := float32(-90)
			if open {
				turn = 0
			}
			arrow.Rotate(arrow.AnimateTo("turn", turn, ui.Snappy))
			ui.Text(c, title).FontSize(13).FontWeight(500).Grow(1).MinWidth(0)
		})
		if head.Clicked() {
			v.b.folds[n.Key] = !open
		}
		if open {
			ui.Column(c).Key("body").Padding(4, 16, 12).Gap(8).MinWidth(0).Children(func() { v.nodes(n.Kids) })
		}
	})
}

func (v *iuiView) timeline(n *iui.Node) {
	c, pal, t := v.c, v.pal, v.c.Theme()
	items := iuiList(n.Props, "items")
	ui.Column(c).Key(n.Key).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
		for i, it := range items {
			first, end := i == 0, i == len(items)-1
			ui.Row(c).Key(i).Gap(12).AlignItems(ui.Start).Padding(8, 0).Draw(func(p *ui.Painter, r ui.Rect) {
				top, bot := r.Y, r.Y+r.H
				if first {
					top += 18
				}
				if end {
					bot = r.Y + 18
				}
				if bot > top {
					p.Fill(ui.Rect{X: r.X + 4.25, Y: top, W: 1.5, H: bot - top}, pal.hairline, 0)
				}
			}).Children(func() {
				// design-value: 圆点: 半径是边长的一半
				ui.Box(c).Size(10, 10).Radius(5).Background(toneColor(c, pal, iuiStr(it, "tone"))).Margin(5, 0, 0).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, iuiStr(it, "title")).FontSize(13).FontWeight(500).Grow(1).MinWidth(0).Selectable()
						if at := iuiStr(it, "time"); at != "" {
							ui.Text(c, at).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).SingleLine().Shrink(0)
						}
					})
					if text := iuiStr(it, "text"); text != "" {
						ui.Text(c, text).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).Selectable()
					}
				})
			})
		}
	})
}

func (v *iuiView) table(n *iui.Node) {
	c, pal, t := v.c, v.pal, v.c.Theme()
	cols := iuiList(n.Props, "columns")
	raw, _ := n.Props["rows"].([]any)
	if len(cols) == 0 {
		return
	}
	type cell struct {
		value any
		text  string
	}
	rows := make([][]cell, 0, len(raw))
	for _, r := range raw {
		line := make([]cell, len(cols))
		cells, _ := r.([]any)
		for i := range min(len(cells), len(cols)) {
			if m, ok := cells[i].(map[string]any); ok {
				line[i] = cell{m["v"], iuiStr(m, "s")}
			}
		}
		rows = append(rows, line)
	}
	by := v.b.sorts[n.Key]
	if at := max(by, -by) - 1; at >= 0 && at < len(cols) {
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := rows[i][at], rows[j][at]
			if by < 0 {
				a, b = b, a
			}
			x, okx := a.value.(float64)
			y, oky := b.value.(float64)
			if okx && oky {
				return x < y
			}
			return a.text < b.text
		})
	}
	// A column is as wide as its words ask for, within reason.
	grow := make([]float32, len(cols))
	for i, col := range cols {
		w := 4
		for _, s := range append([]string{iuiStr(col, "label")}, func() (out []string) {
			for _, r := range rows {
				out = append(out, r[i].text)
			}
			return
		}()...) {
			k := 0
			for _, r := range s {
				if k++; r > 0x2e80 {
					k++
				}
			}
			w = max(w, k)
		}
		grow[i] = float32(min(w, 40))
	}
	align := func(el ui.Element, col map[string]any) {
		switch iuiStr(col, "align") {
		case "right":
			el.TextAlign(ui.End)
		case "center":
			el.TextAlign(ui.Center)
		}
	}
	ui.Column(c).Key(n.Key).Radius(radL).Border(1, pal.hairline).Background(pal.card).Clip().MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
		if title := iuiStr(n.Props, "title"); title != "" {
			ui.Text(c, title).FontSize(13.5).FontWeight(600).Padding(8, 12, 4)
		}
		ui.Row(c).Key("head").Padding(8, 12).Gap(12).Background(pal.code).Children(func() {
			for i, col := range cols {
				label := iuiStr(col, "label")
				mark := ""
				if by == i+1 {
					mark = " ↑"
				} else if by == -i-1 {
					mark = " ↓"
				}
				el := ui.Text(c, label+mark).Key(i).FontSize(12).FontWeight(600).TextColor(t.TextMuted).Grow(grow[i]).Basis(0).MinWidth(0).Cursor(ui.CursorPointer).Focusable().Label(label)
				align(el, col)
				if el.Clicked() {
					switch by {
					case i + 1:
						v.b.sorts[n.Key] = -i - 1
					case -i - 1:
						delete(v.b.sorts, n.Key)
					default:
						v.b.sorts[n.Key] = i + 1
					}
				}
			}
		})
		for ri, row := range rows {
			ui.Row(c).Key(ri).Padding(8, 12).Gap(12).AlignItems(ui.Start).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				for i, col := range cols {
					align(ui.Text(c, row[i].text).Key(i).FontSize(12.5).LineHeight(1.5).FontFeatures("tnum").Grow(grow[i]).Basis(0).MinWidth(0).Selectable(), col)
				}
			})
		}
	})
}

// control draws what the user sets. Its value is the block's: a change goes
// to onChange, and holds on screen until the block's code has answered.
func (v *iuiView) control(n *iui.Node) {
	c, pal, p := v.c, v.pal, n.Props
	label := iuiStr(p, "label")
	switch n.Type {
	case "Slider":
		lo, hi, step := iuiNum(p, "min", 0), iuiNum(p, "max", 100), iuiNum(p, "step", 1)
		cur := iuiHeld(v, n, min(max(iuiNum(p, "value", lo), lo), hi))
		was := cur
		ui.Column(c).Key(n.Key).Gap(4).AlignSelf(ui.Stretch).Children(func() {
			v.labelled(label, iuiStr(p, "shown"))
			if ui.Slider(c, &cur, lo, hi).Label(label).AlignSelf(ui.Stretch).Changed() {
				if step > 0 {
					cur = min(max(lo+math.Round((cur-lo)/step)*step, lo), hi)
					cur = math.Round(cur*1e6) / 1e6 // 0.1 steps read as they are
				}
				if cur != was {
					v.send(n, "onChange", cur)
				}
			}
		})
	case "NumberInput":
		cur := iuiHeld(v, n, iuiNum(p, "value", 0))
		v.line(n, label, func() {
			if ui.NumberInput(c, &cur, iuiNum(p, "min", -1e12), iuiNum(p, "max", 1e12), iuiNum(p, "step", 1)).Label(label).Width(144).Changed() {
				v.send(n, "onChange", cur)
			}
			if unit := iuiStr(p, "unit"); unit != "" {
				ui.Text(c, unit).FontSize(12.5).TextColor(c.Theme().TextMuted)
			}
		})
	case "Input":
		cur := iuiHeld(v, n, iuiStr(p, "value"))
		ui.Column(c).Key(n.Key).Gap(4).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			v.labelled(label, "")
			field := textField
			if iuiOn(p, "multiline") {
				field = areaField
			}
			el := field(c, pal, &cur, btnM, true).Label(label).AlignSelf(ui.Stretch)
			if hint := iuiStr(p, "placeholder"); hint != "" {
				el.Placeholder(hint)
			}
			if el.Changed() {
				v.send(n, "onChange", cur)
			}
		})
	case "Toggle":
		on := iuiHeld(v, n, iuiOn(p, "checked"))
		v.line(n, label, func() {
			if toggle(c, &on).Label(label).Changed() {
				v.send(n, "onChange", on)
			}
		})
	case "Checkbox":
		on := iuiHeld(v, n, iuiOn(p, "checked"))
		if ui.Checkbox(c.Key(n.Key), &on, label).Changed() {
			v.send(n, "onChange", on)
		}
	case "Select", "Segmented":
		opts := iuiList(p, "options")
		if len(opts) == 0 {
			return
		}
		labels := make([]string, len(opts))
		plain := make([]fieldOption, len(opts))
		at := int(iuiNum(p, "at", -1))
		for i, o := range opts {
			plain[i] = fieldOption{Value: fmt.Sprint(i), Label: iuiStr(o, "label")}
			if h, ok := v.b.held[n.Key]; ok && h == o["value"] {
				at = i
			}
		}
		copy(labels, optionLabels(plain))
		v.line(n, label, func() {
			was := at
			if n.Type == "Segmented" {
				ui.Segmented(c, &at, labels...).Label(label)
			} else {
				cur := ""
				if at >= 0 {
					cur = labels[at]
				}
				if ui.Select(c, &cur, labels).Label(label).Width(180).Changed() {
					for i, l := range labels {
						if l == cur {
							at = i
						}
					}
				}
			}
			if at != was && at >= 0 {
				v.send(n, "onChange", opts[at]["value"])
			}
		})
	}
}

// line is a control beside its label.
func (v *iuiView) line(n *iui.Node, label string, control func()) {
	ui.Row(v.c).Key(n.Key).Gap(12).Wrap().AlignItems(ui.Center).Children(func() {
		if label != "" {
			ui.Text(v.c, label).FontSize(13).FontWeight(500).MinWidth(0)
		}
		control()
	})
}

// svg is a drawing: its shapes as an image, its words over them, since the
// window's SVG has no text.
func (v *iuiView) svg(n *iui.Node) {
	c, pal, p, t := v.c, v.pal, n.Props, v.c.Theme()
	box, _ := p["box"].([]any)
	if len(box) != 4 {
		return
	}
	var vb [4]float32
	for i, x := range box {
		f, _ := x.(float64)
		vb[i] = float32(f)
	}
	hex := func(col ui.Color) string { return fmt.Sprintf("#%02x%02x%02x", col.R, col.G, col.B) }
	names := map[string]ui.Color{"--text": t.Text, "--muted": t.TextMuted, "--line": pal.hairline.Over(pal.content), "--surface": pal.card, "--background": pal.content}
	for _, tone := range []string{"accent", "running", "waiting", "done", "danger"} {
		names["--"+tone] = toneColor(c, pal, tone)
	}
	for i, col := range pal.chartColors {
		names[fmt.Sprintf("--chart-%d", i+1)] = col
	}
	pairs := []string{"currentColor", hex(t.Text)}
	for name, col := range names {
		pairs = append(pairs, "var("+name+")", hex(col))
	}
	paint := strings.NewReplacer(pairs...)
	src := paint.Replace(iuiStr(p, "markup"))
	img, ok := v.b.svgs[src]
	if !ok {
		if len(v.b.svgs) > 24 {
			clear(v.b.svgs)
		}
		img, _ = ui.ParseSVG([]byte(src))
		v.b.svgs[src] = img
	}
	if img == nil {
		return
	}
	words := iuiList(p, "words")
	el := ui.Box(c).Key(n.Key).AspectRatio(vb[2] / vb[3]).MinWidth(0).MaxWidth(max(vb[2], 640)).AlignSelf(ui.Stretch).Label(iuiStr(p, "label"))
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		k := min(r.W/vb[2], r.H/vb[3])
		at := ui.Rect{X: r.X + (r.W-vb[2]*k)/2, Y: r.Y + (r.H-vb[3]*k)/2, W: vb[2] * k, H: vb[3] * k}
		pt.Image(img, at, ui.Contain)
		for _, w := range words {
			size := float32(iuiNum(w, "size", 12)) * k
			sp := ui.Span{Text: iuiStr(w, "s"), Size: size, Color: t.Text}
			if col, ok := svgColor(paint.Replace(iuiStr(w, "fill"))); ok {
				sp.Color = col
			}
			if iuiOn(w, "bold") {
				sp.Weight = 600
			}
			width, height := pt.MeasureText(0, sp)
			x := at.X + (float32(iuiNum(w, "x", 0))-vb[0])*k
			y := at.Y + (float32(iuiNum(w, "y", 0))-vb[1])*k
			switch iuiStr(w, "anchor") {
			case "middle":
				x -= width / 2
			case "end":
				x -= width
			}
			// y is the words' baseline, or their middle when they say so.
			if iuiOn(w, "middle") {
				y -= height / 2
			} else {
				y -= height/2 + size*0.36
			}
			pt.RichText(x, y, 0, sp)
		}
	})
}

// svgColor reads the colors a drawing's words are commonly given.
func svgColor(s string) (ui.Color, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if named, ok := map[string]string{"white": "#ffffff", "black": "#000000", "red": "#ff0000", "gray": "#808080", "grey": "#808080", "blue": "#0000ff", "green": "#008000", "orange": "#ffa500"}[s]; ok {
		s = named
	}
	if len(s) != 4 && len(s) != 7 || s[0] != '#' || strings.Trim(s[1:], "0123456789abcdef") != "" {
		return ui.Color{}, false
	}
	return ui.Hex(s), true
}

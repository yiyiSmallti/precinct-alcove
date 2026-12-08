package shell

import (
	"math"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The marks of state, after the Precinct design system: each state has a
// shape of its own as well as a color, so that it reads without color
// too. Running turns, waiting on the user is a 藤黄 diamond, done and
// failed are solid rounds with a tick or a cross cut out of them, and
// what rests (stopped, queued, proposed) is a ring in 枯墨.

// mark is a state's mark.
type mark int

const (
	markRun  mark = iota // running
	markWait             // waiting on the user
	markDone             // done
	markFail             // failed
	markRest             // stopped, queued or not started: at rest
)

// The cuts of the done and failed marks, drawn in the paper's color.
var (
	icCutTick  = icon(`<path d="M7.4 12.4l3.2 3.2 6-6.6" stroke-width="3"/>`)
	icCutCross = icon(`<path d="M8.6 8.6l6.8 6.8M15.4 8.6l-6.8 6.8" stroke-width="3"/>`)
)

// markColor is a mark's color.
func markColor(c *ui.Context, pal *palette, m mark) ui.Color {
	switch m {
	case markRun:
		return pal.running
	case markWait:
		return pal.waiting
	case markDone:
		return pal.done
	case markFail:
		return c.Theme().Danger
	}
	return pal.subtle
}

// stateMark is a state's mark, 12 DIPs square.
func stateMark(c *ui.Context, pal *palette, m mark) {
	col := markColor(c, pal, m)
	box := ui.Row(c).Size(12, 12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
	switch m {
	case markRun:
		box.Children(func() { ui.Spinner(c).Size(11, 11).TextColor(col) })
	case markWait:
		box.Children(func() { ui.Box(c).Size(7.6, 7.6).Radius(1.4).Rotate(45).Background(col) })
	case markDone, markFail:
		cut := icCutTick
		if m == markFail {
			cut = icCutCross
		}
		box.Size(10.4, 10.4).Radius(5.2).Background(col).Margin(0.8).Children(func() {
			ui.Icon(c, cut).Size(12, 12).TextColor(pal.content).Shrink(0)
		})
	default:
		box.Children(func() { ui.Box(c).Size(8.8, 8.8).Radius(4.4).Border(1.5, col) })
	}
}

// status is a state's mark and a word: 运行中, 等你确认, 已完成.
func status(c *ui.Context, pal *palette, m mark, text string) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		stateMark(c, pal, m)
		ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted)
	})
}

// statusPill is a state as a word on a capsule tinted in its color, led
// by its mark.
func statusPill(c *ui.Context, pal *palette, m mark, text string) {
	col := markColor(c, pal, m)
	ink := col.Mix(c.Theme().Text, 0.25)
	ui.Row(c).Height(24).Padding(0, 10, 0, 7).Gap(6).AlignItems(ui.Center).Radius(12).Background(col.Alpha(0.12)).Shrink(0).Children(func() {
		stateMark(c, pal, m)
		ui.Text(c, text).FontSize(12).FontWeight(500).TextColor(ink).SingleLine()
	})
}

// wsTile is a workspace's initial on a rounded square of 笺: workspaces
// are squares, people are round.
func wsTile(c *ui.Context, pal *palette, text string, size float32) {
	ui.Column(c).Size(size, size).Radius(size * 0.3).Background(pal.avatar).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(size * 0.52).FontWeight(600).Font(pal.display).TextColor(c.Theme().TextMuted)
	})
}

// sparkMode is what Index is doing, as her 圆相 at the foot shows it:
// think, work (a tool runs), reply, wait (on the user), or rest.
type sparkMode int

const (
	sparkThink sparkMode = iota
	sparkWork
	sparkReply
	sparkWait
	sparkRest
)

// sparkOf is what Index is doing on a task in a mood: at work, the last
// thing going on, thinking, a tool, or the reply.
func sparkOf(tk *taskView, m mood) sparkMode {
	switch m {
	case moodAsking:
		return sparkWait
	case moodWorking:
		for i := len(tk.session.Entries) - 1; i >= 0; i-- {
			e := tk.session.Entries[i]
			switch {
			case e.Busy():
				return sparkWork
			case e.Kind == events.Reasoning && e.Streaming:
				return sparkThink
			case e.Kind == events.Assistant && e.Streaming:
				return sparkReply
			}
		}
		return sparkThink
	}
	return sparkRest
}

// sparkLevel is the effort intensity tasks run at (effortLevels), which
// Index's 圆相 follows: a fuller stroke, drawn faster, the more she thinks.
func (s *Shell) sparkLevel() (float32, string) {
	def := s.defaultCred()
	if def == nil {
		return 3, ""
	}
	m, _ := s.runModel(*def)
	stops := effortStops(m)
	i := indexOf(stops, s.runEffort(m))
	name := ""
	if len(stops) > 1 {
		name = effortName(stops[i])
	}
	return effortLevels(stops)[i], name
}

// What Index's 圆相 does at each intensity (as effortLevels: the
// service's default, off, then the least to the most thinking): how many
// ink motes its stroke has, how much of the circle the stroke spans, and
// how many turns it makes a second. More thinking is a longer, fuller
// stroke, drawn faster.
var (
	ensoCount = []float32{16, 12, 18, 24, 32}
	ensoSpan  = []float32{0.58, 0.5, 0.62, 0.74, 0.86}
	ensoTurns = []float32{0.32, 0.24, 0.4, 0.58, 0.82}
)

// ensoR is the radius of Index's 圆相, in DIPs; ensoBox the square it is
// drawn in, wider than the thread's column, centered on it.
const (
	ensoR   = 8.6
	ensoBox = 30
)

// indexLine is Index at the foot of a conversation while she is at work
// or waits on the user: her 圆相 on the thread's column, her name, and
// what is going on, with the thinking effort she runs at.
func (s *Shell) indexLine(c *ui.Context, pal *palette, v *wsView, tk *taskView, m mood) {
	t := c.Theme()
	mode := sparkOf(tk, m)
	lv, effort := s.sparkLevel()
	ink := t.Text.Mix(t.TextMuted, 0.2) // one ink, as the thread above it
	still := c.Preferences().ReduceMotion
	tip := "Index " + moodWord(v, tk, m)
	if effort != "" {
		tip += "，思考强度：" + effort
	}
	ui.Row(c).Key("index-line").Height(stepH).Gap(8).AlignItems(ui.Center).Children(func() {
		pad := float32(nodeD-ensoBox) / 2
		ui.Box(c).Size(ensoBox, ensoBox).Margin(0, pad, 0, pad).Shrink(0).Tooltip(tip).Draw(func(p *ui.Painter, r ui.Rect) {
			now := float32(0)
			if !still {
				now = effortSeconds(p.Now())
				p.AnimationFrameRate(30)
			}
			paintEnso(p, r, mode, lv, now, still, ink, pal.content)
		})
		ui.Row(c).Grow(1).MinWidth(0).Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, s.agentName()).FontSize(13).FontWeight(600).Shrink(0)
			now := moodWord(v, tk, m)
			if line := nowLine(v, tk, m); line != "" {
				now += " · " + line
			}
			ui.Text(c, now).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if effort != "" && mode != sparkWait {
				ui.Text(c, "思考 "+effort).FontSize(11.5).TextColor(pal.subtle).SingleLine().Shrink(0)
			}
		})
	})
}

// paintEnso paints Index's 圆相 in r at t seconds: a brush stroke of ink
// motes going round a circle, its head a dense round drop and its tail
// breaking up into dry-brush specks (飞白) that fade into the paper, over
// the faint trace of the whole circle. Working (a tool, the reply) the
// circle faces you and the stroke draws round it steadily; thinking it
// tilts back into an orbit, the motes on its far side smaller and paler;
// waiting on the user the stroke stops near closed and breathes. Each
// mote's place comes from its index, hashed, so nothing is kept between
// frames. Still (reduced motion), it is the stroke at rest, opening to
// the upper right.
func paintEnso(p *ui.Painter, r ui.Rect, mode sparkMode, lv, t float32, still bool, ink, paper ui.Color) {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	n := int(levelAt(ensoCount, lv) + 0.5)
	span := levelAt(ensoSpan, lv) * 2 * math.Pi
	head := -math.Pi/3 + t*levelAt(ensoTurns, lv)*2*math.Pi
	breath := float32(1)
	tilt := mode == sparkThink
	switch {
	case mode == sparkWait:
		// Stopped near closed, breathing once every 2.8 seconds.
		head, span = -math.Pi/3, 0.9*2*math.Pi
		if !still {
			breath = 0.5 + 0.5*cosf(t*2*math.Pi/2.8)
		}
	case still:
		head = -math.Pi / 3
	}
	sinT, cosT := sinf(-0.42), cosf(-0.42) // the orbit's tilt, thinking
	at := func(a, rr float32) (x, y, z float32) {
		ex, ey := cosf(a)*rr, sinf(a)*rr
		if !tilt {
			return cx + ex, cy + ey, 1
		}
		ey *= 0.46
		return cx + ex*cosT - ey*sinT, cy + ex*sinT + ey*cosT, 0.5 + 0.5*sinf(a)
	}

	// The trace of the whole circle, a breath of ink.
	const seg = 48
	trace := make([][2]float32, 0, seg+1)
	for i := 0; i <= seg; i++ {
		x, y, _ := at(float32(i)/seg*2*math.Pi, ensoR)
		trace = append(trace, [2]float32{x, y})
	}
	p.StrokePolyline(trace, 0.8, ink.Alpha(0.09))

	// The stroke's body: a solid line from the head, thinning as it
	// goes, drawn in short pieces so its width and ink can taper.
	body := span * 0.5
	const pieces = 22
	prevX, prevY, _ := at(head, ensoR)
	for i := 1; i <= pieces; i++ {
		u := float32(i) / pieces
		x, y, z := at(head-u*body, ensoR)
		w := 2.3 - 1.4*u
		a := 0.92 - 0.42*u
		if tilt {
			w *= 0.7 + 0.45*z
			a *= 0.45 + 0.55*z
		}
		p.StrokePolyline([][2]float32{{prevX, prevY}, {x, y}}, w, ink.Alpha(a*(0.55+0.45*breath)))
		prevX, prevY = x, y
	}
	// The tail: the stroke breaks into dry-brush specks that stray off the
	// circle and fade into the paper; the more effort, the more of them.
	for i := 0; i < n; i++ {
		u := (float32(i) + hash01(i, 4)*0.8) / float32(n) // along the tail, 0 to 1
		a := head - body - u*(span-body)
		rr := ensoR + (hash01(i, 1)-0.5)*3.2*u + 0.4*u
		if !still {
			rr += sinf(t*2.1+float32(i)*1.9) * 0.45 * u
		}
		x, y, z := at(a, rr)
		size := (0.9 - 0.5*u) * (0.75 + 0.5*hash01(i, 3))
		alpha := (0.62 - 0.52*u) * (0.7 + 0.3*hash01(i, 5))
		if tilt {
			size *= 0.7 + 0.45*z
			alpha *= 0.45 + 0.55*z
		}
		fillDot(p, x, y, max(size, 0.4), ink.Alpha(alpha*(0.55+0.45*breath)))
	}
	// The head: a round drop of ink, a breath of it soaking round.
	hx, hy, hz := at(head, ensoR)
	hs := float32(1.7)
	if tilt {
		hs *= 0.7 + 0.45*hz
	}
	glowAt(p, hx, hy, 5, ink.Alpha(0.12*breath))
	fillDot(p, hx, hy, hs, ink.Alpha(0.95))
	_ = paper
}

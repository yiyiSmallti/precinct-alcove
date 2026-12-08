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

// sparkMode is what Index is doing, as her ring at the foot shows it:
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
// Index's ring follows: it turns faster the more she thinks.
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

// ringTurns is, at each intensity (as effortLevels: the service's
// default, off, then the least to the most thinking), how many turns a
// second the light goes round Index's ring: faster the more she thinks.
var ringTurns = []float32{0.5, 0.4, 0.6, 0.85, 1.15}

// Index's ring: ringDots dots of one size, evenly spaced on a circle of
// ringR DIPs, about as tall as the line of text beside it.
const (
	ringDots = 10
	ringR    = 4.6
	ringDot  = 0.95
)

// indexLine is Index at the foot of a conversation while she is at work
// or waits on the user: her ring on the thread's column, her name, and
// what is going on, with the thinking effort she runs at.
func (s *Shell) indexLine(c *ui.Context, pal *palette, v *wsView, tk *taskView, m mood) {
	t := c.Theme()
	mode := sparkOf(tk, m)
	lv, effort := s.sparkLevel()
	ink := t.Text.Mix(t.TextMuted, 0.25) // one ink, as the thread above it
	still := c.Preferences().ReduceMotion
	tip := "Index " + moodWord(v, tk, m)
	if effort != "" {
		tip += "，思考强度：" + effort
	}
	ui.Row(c).Key("index-line").Height(stepH).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(nodeD, nodeD).Shrink(0).Tooltip(tip).Draw(func(p *ui.Painter, r ui.Rect) {
			now := float32(0)
			if !still {
				now = effortSeconds(p.Now())
				p.AnimationFrameRate(30)
			}
			paintRing(p, r, mode, lv, now, still, ink)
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

// paintRing paints Index's ring in r at t seconds. Its shape never
// changes, ringDots dots of one size on a circle; only their ink moves.
// Working (a tool, the reply), a light goes round it steadily, each dot
// fading behind it; thinking, the light goes round at half the pace while
// the whole ring breathes, slow and soft; waiting on the user, it stops
// and every dot breathes together. Still (reduced motion), the light
// rests at the top.
func paintRing(p *ui.Painter, r ui.Rect, mode sparkMode, lv, t float32, still bool, ink ui.Color) {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	turns := levelAt(ringTurns, lv)
	head := t * turns // in turns, the light's place
	lo, hi := float32(0.18), float32(0.95)
	switch {
	case still:
		head = 0
	case mode == sparkThink:
		head = t * turns * 0.5
		k := 0.5 + 0.5*cosf(t*2*math.Pi/2.4)
		lo, hi = 0.16+0.1*k, 0.5+0.45*k
	case mode == sparkWait:
		k := 0.5 + 0.5*cosf(t*2*math.Pi/2.8)
		for i := 0; i < ringDots; i++ {
			a := float32(i)/ringDots*2*math.Pi - math.Pi/2
			fillDot(p, cx+ringR*cosf(a), cy+ringR*sinf(a), ringDot, ink.Alpha(0.4+0.45*k))
		}
		return
	}
	for i := 0; i < ringDots; i++ {
		u := float32(i) / ringDots // the dot's place, in turns from the top
		// How far behind the light the dot is, in turns: 0 lit, near 1 dim.
		behind := float32(math.Mod(float64(head-u)+8, 1))
		k := float32(math.Pow(float64(1-behind), 1.6))
		a := u*2*math.Pi - math.Pi/2
		fillDot(p, cx+ringR*cosf(a), cy+ringR*sinf(a), ringDot, ink.Alpha(lo+(hi-lo)*k))
	}
}

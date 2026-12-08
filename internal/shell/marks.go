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

// sparkMode is what Index is doing, as her pulse at the foot shows it:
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
// Index's pulse follows: quicker the more she thinks.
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

// pulsePeriod is, at each intensity (as effortLevels), the seconds a
// wave takes to cross Index's three dots: slow at the default and off,
// quicker the more she thinks.
var pulsePeriod = []float32{1.9, 2.2, 1.7, 1.3, 0.95}

// indexLine is Index at the foot of a conversation while she is at work
// or waits on the user: her pulse on the thread's column, her name, and
// what is going on. The pulse is three dots a soft wave crosses, quicker
// the harder she thinks; waiting, it is the 藤黄 diamond, breathing. With
// reduced motion both are still.
func (s *Shell) indexLine(c *ui.Context, pal *palette, v *wsView, tk *taskView, m mood) {
	t := c.Theme()
	mode := sparkOf(tk, m)
	lv, effort := s.sparkLevel()
	col := t.TextMuted // one ink, as the thread of steps above it
	still := c.Preferences().ReduceMotion
	tip := "Index " + moodWord(v, tk, m)
	if effort != "" {
		tip += " · 思考强度：" + effort
	}
	ui.Row(c).Key("index-line").Height(stepH).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(nodeD, nodeD).Shrink(0).Tooltip(tip).Draw(func(p *ui.Painter, r ui.Rect) {
			now := float32(0)
			if !still {
				now = effortSeconds(p.Now())
				p.AnimationFrameRate(30)
			}
			if mode == sparkWait {
				paintWaitPulse(p, r, now, still, pal.waiting)
				return
			}
			paintPulse(p, r, levelAt(pulsePeriod, lv), now, still, col)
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

// paintPulse paints three dots across the middle of r, a wave of light
// crossing them every period seconds and resting a beat between; still,
// they stand lit from the first, dimmer on.
func paintPulse(p *ui.Painter, r ui.Rect, period, t float32, still bool, col ui.Color) {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	const gap, rad = 5.5, 1.9
	cycle := period * 1.6 // the wave, then a rest
	ph := float32(math.Mod(float64(t), float64(cycle))) / period
	for i := 0; i < 3; i++ {
		x := cx + float32(i-1)*gap
		a := []float32{0.95, 0.6, 0.35}[i]
		if !still {
			// Each dot lights as the wave's crest, at (i+0.5)/3 of the way,
			// passes it: a raised cosine a third of the way wide.
			d := (ph - (float32(i)+0.5)/3) * 3
			k := float32(0)
			if d > -1 && d < 1 {
				k = 0.5 + 0.5*cosf(d*math.Pi)
			}
			a = 0.28 + 0.72*k
			fillDot(p, x, cy-1.2*k, rad+0.35*k, col.Alpha(a))
			continue
		}
		fillDot(p, x, cy, rad, col.Alpha(a))
	}
}

// paintWaitPulse paints the waiting mark, the 藤黄 diamond, breathing
// slowly while she waits; still, it rests at full.
func paintWaitPulse(p *ui.Painter, r ui.Rect, t float32, still bool, col ui.Color) {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	k := float32(1)
	if !still {
		k = 0.5 + 0.5*cosf(t*2*math.Pi/2.6)
	}
	glowAt(p, cx, cy, 9, col.Alpha(0.18*k))
	d := float32(4.4)
	var path ui.Path
	path.MoveTo(cx, cy-d)
	path.LineTo(cx+d, cy)
	path.LineTo(cx, cy+d)
	path.LineTo(cx-d, cy)
	path.Close()
	p.FillPath(&path, col.Alpha(0.75+0.25*k))
}

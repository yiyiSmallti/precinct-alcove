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

// sparkMode is what Index's particles do: think (a small swirl, as the
// effort control's knob), work (a ring that swells), reply (a tilted ring
// turning faster), wait (a 藤黄 diamond, breathing), or rest (a still
// cluster).
type sparkMode int

const (
	sparkThink sparkMode = iota
	sparkWork
	sparkReply
	sparkWait
	sparkRest
)

// sparkOf is what Index's particles do on a task in a mood: at work they
// follow the last thing going on, thinking, a tool, or the reply.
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
// Index's particles follow: more and faster the more she thinks.
func (s *Shell) sparkLevel() float32 {
	def := s.defaultCred()
	if def == nil {
		return 3
	}
	m, _ := s.runModel(*def)
	stops := effortStops(m)
	return effortLevels(stops)[indexOf(stops, s.runEffort(m))]
}

// indexLine is Index at the foot of a conversation while she is at work
// or waits on the user: her particles, her name, and what is going on.
func (s *Shell) indexLine(c *ui.Context, pal *palette, v *wsView, tk *taskView, m mood) {
	t := c.Theme()
	mode, lv := sparkOf(tk, m), s.sparkLevel()
	col := markColor(c, pal, markRun).Mix(pal.subtle, levelAt(effortMute, lv))
	if mode == sparkWait {
		col = pal.waiting
	}
	glow := t.Accent
	if pal.inkAccent && !t.Dark {
		glow = ui.RGBA(0, 0, 0, 0.45)
	}
	still := c.Preferences().ReduceMotion
	ui.Row(c).Key("index-line").Gap(8).AlignItems(ui.Center).Margin(-4, 0, 0, -8).Children(func() {
		ui.Box(c).Size(32, 32).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
			now := float32(2.4)
			if !still {
				now = effortSeconds(p.Now())
				p.AnimationFrameRate(30)
			}
			paintSpark(p, r, mode, lv, now, col, glow.Alpha(0.7*levelAt(orbGlow, lv)), pal.content)
		})
		ui.Text(c, s.agentName()).FontSize(13).FontWeight(600).Shrink(0)
		now := moodWord(v, tk, m)
		if line := nowLine(v, tk, m); line != "" {
			now += " · " + line
		}
		ui.Text(c, now).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

// paintSpark paints Index's particles in r, a square, at t seconds: each
// particle's place comes from its index, hashed, as the effort control's
// do, so nothing is kept between frames.
func paintSpark(p *ui.Painter, r ui.Rect, mode sparkMode, lv, t float32, col, glow, paper ui.Color) {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	n := max(6, int(levelAt(orbCount, lv)+0.5))
	spin := levelAt(orbSpin, lv)
	phase := t * max(spin, 0.7)
	if mode == sparkThink {
		phase = t * spin
	}
	sinT, cosT := sinf(-0.38), cosf(-0.38) // the rings' tilt
	type particle struct{ x, y, z float32 }
	ps := make([]particle, n)
	for i := range ps {
		k := float32(i) / float32(n)
		var x, y, z float32 = 0, 0, 1
		switch mode {
		case sparkThink:
			rad, swirl := min(levelAt(orbRadius, lv), 12), clamp01(lv)
			rr := rad * (0.5 + 0.5*hash01(i, 2)) * (1 + 0.1*sinf(t*1.7+float32(i)))
			th := float32(math.Mod(float64(hash01(i, 1)*2*math.Pi+phase*(0.7+0.6*hash01(i, 3))), 2*math.Pi))
			ex, ey := cosf(th)*rr, sinf(th)*rr*0.42
			dx := (hash01(i, 6)-0.5)*11 + sinf(t*0.7+float32(i)*1.3)*1.8
			dy := (hash01(i, 7)-0.5)*9 + cosf(t*0.6+float32(i)*2.1)*1.5
			z = lerp(0.5, sinf(th)*0.5+0.5, swirl)
			x, y = lerp(dx, ex*cosT-ey*sinT, swirl), lerp(dy, ex*sinT+ey*cosT, swirl)
		case sparkWork:
			a, rr := k*2*math.Pi+phase, 9+sinf(t*3.6+float32(i)*0.9)*1.8
			x, y = rr*cosf(a), rr*sinf(a)
		case sparkReply:
			th := k*2*math.Pi + phase*1.6
			ex, ey := cosf(th)*9, sinf(th)*9*0.42
			z = sinf(th)*0.5 + 0.5
			x, y = ex*cosT-ey*sinT, ex*sinT+ey*cosT
		case sparkWait:
			d := 9 * (1 + 0.09*sinf(t*2.4))
			u := k * 4
			s := int(u)
			f := u - float32(s)
			q := [5][2]float32{{0, -d}, {d, 0}, {0, d}, {-d, 0}, {0, -d}}
			x, y = q[s][0]+(q[s+1][0]-q[s][0])*f, q[s][1]+(q[s+1][1]-q[s][1])*f
		default:
			a, rr := float32(i)*2.39996, 6.5*float32(math.Sqrt(float64((float32(i)+0.5)/float32(n))))
			x, y = rr*cosf(a), rr*sinf(a)
		}
		ps[i] = particle{cx + x, cy + y, z}
	}
	rest := mode == sparkRest || mode == sparkWait
	size := func(i int, z float32) float32 {
		if rest {
			return 1.25
		}
		return (0.7 + 0.8*hash01(i, 5)) * (0.75 + 0.5*z)
	}
	alpha := func(z float32, far bool) float32 {
		switch {
		case rest:
			return 0.9
		case far:
			return 0.25 + 0.6*z
		}
		return 0.35 + 0.65*z
	}
	if mode == sparkThink {
		glowAt(p, cx, cy, min(15, 5+levelAt(orbRadius, lv)), glow)
	}
	for i, q := range ps {
		if q.z < 0.5 {
			fillDot(p, q.x, q.y, size(i, q.z), col.Alpha(alpha(q.z, true)))
		}
	}
	if core := levelAt(orbCore, lv); mode == sparkThink && core > 0.1 {
		fillDot(p, cx, cy, core+1.4, paper.Alpha(0.9))
		fillDot(p, cx, cy, core, col)
	}
	for i, q := range ps {
		if q.z >= 0.5 {
			fillDot(p, q.x, q.y, size(i, q.z), col.Alpha(alpha(q.z, false)))
		}
	}
}

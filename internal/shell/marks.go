package shell

import (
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
// Index's ring follows: it moves a little faster the more she thinks.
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

// indexLine is Index at the foot of a conversation while she is at work
// or waits on the user: her ring (ring.go) on the thread's column, her name, and
// what is going on, with the thinking effort she runs at.
func (s *Shell) indexLine(c *ui.Context, pal *palette, v *wsView, tk *taskView, m mood) {
	t := c.Theme()
	mode := sparkOf(tk, m)
	lv, effort := s.sparkLevel()
	ink := t.Text // one ink, the text's
	still := c.Preferences().ReduceMotion
	tip := "Index " + moodWord(v, tk, m)
	if effort != "" {
		tip += "，思考强度：" + effort
	}
	ui.Row(c).Key("index-line").Height(stepH).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(nodeD, nodeD).Shrink(0).Tooltip(tip).Draw(func(p *ui.Painter, r ui.Rect) {
			f := ringFrame{size: ringSize, ink: ink, alpha: 1, still: true}
			slow := mode == sparkThink || mode == sparkWait
			if slow {
				f.alpha = ringThinkInk
			}
			if !still {
				rate := levelAt(ringRate, lv)
				if slow {
					rate *= ringThinkPace
				}
				f.real, f.motion = s.ring.tick(p.Now(), rate)
				f.rate = rate
				f.still = false
				p.AnimationFrameRate(30)
			}
			paintRing(p, r, f)
		})
		ui.Row(c).Grow(1).MinWidth(0).Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, s.agentName()).FontSize(13).FontWeight(600).Shrink(0)
			now := moodWord(v, tk, m)
			if line := nowLine(v, tk, m); line != "" {
				now += " · " + line
			}
			ui.Text(c, now).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if effort != "" && mode != sparkWait {
				ui.Text(c, "思考强度 "+effort).FontSize(11.5).TextColor(pal.subtle).SingleLine().Shrink(0)
			}
		})
	})
}

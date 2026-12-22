package shell

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/orb"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The thinking orb stands wherever a turn is at work, as the phone's does:
// before the live line while the model thinks, and before each step, command
// or subagent while it runs. It is a sphere of dots in grey ink, drawn by
// internal/orb, whose motion says the kind of work. It is drawn at
// orbSide, wider than the gutter's mark, centred on it.
const orbSide float32 = 18 // design-value: the 20 DIP orb a touch smaller, to sit in a 24 DIP row

// orbEpoch is the clock every orb reads, so two on screen keep in step.
var orbEpoch = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

// thinkingOrb draws an orb in state st in a box of the gutter's width,
// its drawing spilling evenly into the gaps around it. Where less motion
// is asked for it holds one frame.
func thinkingOrb(c *ui.Context, pal *palette, st orb.State) {
	still := c.Preferences().ReduceMotion || pal.reduceMotion
	dark := c.Theme().Dark
	var f orb.Frame
	path := new(ui.Path)
	ui.Box(c).Key("orb").Size(slotW, slotW).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		speed := orb.Speed(st, orb.Px20)
		t := orb.ReducedMotionT * speed
		if !still {
			t = p.Now().Sub(orbEpoch).Seconds() * speed
			p.AnimationFrameRate(orbFPS)
		}
		orb.FrameAt(st, orb.Px20, t, &f)
		z := orbSide / float32(orb.Px20.Value())
		ox, oy := r.X+(r.W-orbSide)/2, r.Y+(r.H-orbSide)/2
		at := func(x, y float64) (float32, float32) { return ox + float32(x)*z, oy + float32(y)*z }
		// Lines first, so the dots sit on their edges.
		for _, l := range f.Lines {
			x1, y1 := at(l.X1, l.Y1)
			x2, y2 := at(l.X2, l.Y2)
			p.StrokePath(path.Reset().MoveTo(x1, y1).LineTo(x2, y2), float32(l.W)*z, orbInk(l.White, l.A, dark))
		}
		for _, d := range f.Dots {
			x, y := at(d.X, d.Y)
			p.FillPath(path.Reset().Circle(x, y, float32(d.R)*z), orbInk(d.White, d.A, dark))
		}
	})
}

// orbFPS is how often a moving orb is drawn: its dots drift a pixel or
// less a frame at this rate.
const orbFPS float32 = 60

// orbInk is the grey a dot or line is drawn in, as the orb's own painter
// quantises it.
func orbInk(white, a float64, dark bool) ui.Color {
	g, alpha := orb.Ink(white, a, dark)
	return ui.Color{R: g, G: g, B: g, A: uint8(min(max(alpha, 0), 1)*255 + 0.5)}
}

// liveOrb is the orb's state for what a turn at work is doing now, read as
// nowLine reads its words: thinking has its own few (thinkOrb), a call has
// its tool's (toolOrb), and writing the reply composes.
func liveOrb(tk *taskView) orb.State {
	for i := len(tk.session.Entries) - 1; i >= 0; i-- {
		e := tk.session.Entries[i]
		switch {
		case e.Streaming && (e.Kind == events.Reasoning || e.Kind == events.Tool):
			return thinkOrb(tk)
		case e.Busy() && e.Agent == "":
			return toolOrb(e.ToolName)
		case e.Kind == events.Assistant && e.Streaming:
			return orb.Composing
		}
	}
	return thinkOrb(tk)
}

// thinkOrbs are the states thinking takes in turn: the ones no tool has.
var thinkOrbs = [...]orb.State{orb.Breathing, orb.Weaving, orb.Shaping, orb.Listening}

// thinkOrb is the state of the thinking going on now. Each stretch of it
// takes the next one, counted by the turn's calls before it, so its waits
// do not all look alike and none changes while it lasts. The phones count
// the same way.
func thinkOrb(tk *taskView) orb.State {
	n := 0
	for _, e := range tk.session.Entries {
		switch {
		case e.Kind == events.User:
			n = 0
		case e.Kind == events.Tool && !e.Streaming:
			n++
		}
	}
	return thinkOrbs[n%len(thinkOrbs)]
}

// toolOrb is the orb's state while a call of the named tool runs: reading
// and searching search, writing a file composes, a command solves, a
// subagent connects, anything else works.
func toolOrb(name string) orb.State {
	switch toolVerb(name) {
	case "读取文件", "查看目录", "搜索", "访问网页", "打开网页", "阅读页面", "读取 PDF 表单":
		return orb.Searching
	case "写入文件", "修改文件", "填写 PDF 表单":
		return orb.Composing
	case "运行命令":
		return orb.Solving
	case "子代理":
		return orb.Connecting
	}
	return orb.Working
}

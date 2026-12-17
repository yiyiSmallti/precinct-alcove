package shell

import (
	"github.com/egoist/mygo/ui"
)

// The marks of state, after the Precinct design system: each state has a
// shape of its own as well as a color, so that it reads without color
// too. Running turns. Waiting on the user is a 藤黄 diamond. Done and
// failed are rounds with a tick or a cross in them. A stopped task is a solid
// round of a plain grey with a bar cut out of it; one queued or not yet started is an
// empty ring of 枯墨: two rests, told apart by shape and by color, in a list
// and in a chart alike. No mark is a square, which would read as a box to
// tick or as the stop button.

// mark is a state's mark.
type mark int

const (
	markRun  mark = iota // running
	markWait             // waiting on the user
	markDone             // done
	markFail             // failed
	markRest             // queued, proposed or not started: at rest, to come
	markStop             // stopped by the user or by the program: at rest, over
)

// The done and failed marks: single centered SVGs (circle with check or cross)
// so the glyph never drifts off-center inside a smaller container.
var (
	icCutTick  = icon(`<circle cx="12" cy="12" r="9.5" stroke-width="2.2"/><path d="M8.2 12.2l2.5 2.5 5.1-5.4" stroke-width="2.2"/>`)
	icCutCross = icon(`<circle cx="12" cy="12" r="9.5" stroke-width="2.2"/><path d="M9 9l6 6M15 9l-6 6" stroke-width="2.2"/>`)
)

// markColor is a mark's color.
func markColor(c *ui.Context, pal *palette, m mark) ui.Color {
	return markColorOf(c.Theme(), pal, m)
}

// markColorOf is markColor without a build, for the checks the tests make.
func markColorOf(th *ui.Theme, pal *palette, m mark) ui.Color {
	switch m {
	case markRun:
		return pal.running
	case markWait:
		return pal.waiting
	case markDone:
		return pal.done
	case markFail:
		return th.Danger
	case markStop:
		return pal.stopped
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
		// design-value: 印记的菱形: 圆角跟着尺寸走
		box.Children(func() { ui.Box(c).Size(7.6, 7.6).Radius(1.4).Rotate(45).Background(col) })
	case markStop:
		box.Children(func() {
			// design-value: 印记的圆: 半径是边长的一半
			ui.Row(c).Size(11, 11).Radius(5.5).Background(col).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Box(c).Size(6, 1.8).Radius(0.9).Background(pal.content) // design-value: 圆里镂空的横条, 纸色
			})
		})
	case markDone, markFail:
		ic := icCutTick
		if m == markFail {
			ic = icCutCross
		}
		box.Children(func() {
			ui.Icon(c, ic).Size(12, 12).TextColor(col).Shrink(0)
		})
	default:
		// design-value: 印记的圆: 半径是边长的一半
		box.Children(func() { ui.Box(c).Size(8.8, 8.8).Radius(4.4).Border(1.5, col) })
	}
}

// stateMarkTip is a state's mark alone, with its word on hover: where a
// list shows the mark without the word, the pointer can still ask.
func stateMarkTip(c *ui.Context, pal *palette, m mark, word string) {
	if word == "" {
		word = markWord(m)
	}
	word = tx(word)
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Label(word).Tooltip(word).Children(func() {
		stateMark(c, pal, m)
	})
}

// status is a state's mark and a word: 运行中, 等你确认, 已完成.
func status(c *ui.Context, pal *palette, m mark, text string) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		stateMark(c, pal, m)
		ui.Text(c, tx(text)).FontSize(12).TextColor(c.Theme().TextMuted)
	})
}

package shell

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// The undo notice that stands in for asking first.

// undoWindow is how long an undoable removal waits before it is done.
const undoWindow = 6 * time.Second

// undoState is a removal done on screen and not yet for good: undo puts
// it back, commit carries it out.
type undoState struct {
	text         string
	undo, commit func()
}

// offerUndo shows text with 撤销 for undoWindow, then commits; an earlier
// removal still waiting is committed first.
func (s *Shell) offerUndo(text string, undo, commit func()) {
	if u := s.pendingUndo; u != nil {
		s.pendingUndo = nil
		u.commit()
	}
	u := &undoState{text: text, undo: undo, commit: commit}
	s.pendingUndo = u
	time.AfterFunc(undoWindow, func() {
		s.post(func() {
			if s.pendingUndo == u {
				s.pendingUndo = nil
				u.commit()
			}
		})
	})
}

// undoNow takes back the removal waiting.
func (s *Shell) undoNow() {
	if u := s.pendingUndo; u != nil {
		s.pendingUndo = nil
		u.undo()
	}
}

// commitUndo carries out the removal waiting at once (the notice closed).
func (s *Shell) commitUndo() {
	if u := s.pendingUndo; u != nil {
		s.pendingUndo = nil
		u.commit()
	}
}

// undoToast is the notice of a removal that can still be undone, with the
// design system's look of a notice: what was done, 撤销 in the accent, and
// a close that does it for good now. It sits at the top right, under the
// title bar: the bottom right is the composer's send button.
func (s *Shell) undoToast(c *ui.Context, pal *palette) {
	u := s.pendingUndo
	if u == nil {
		return
	}
	t := c.Theme()
	ui.Row(c).Key("undo").Absolute().Right(gutter + 16).Top(gutter + 72).Width(360).Gap(10).Padding(10, 8, 10, 14).AlignItems(ui.Center).
		Radius(12).Background(t.Background).Border(1, t.Border).Shadow(0, 12, 32, -6, ui.RGBA(0, 0, 0, 0.22)).
		Transition(ui.ElementTransition{Enter: &ui.Motion{Opacity: 0, Y: 14}}).Children(func() {
		ui.Icon(c, icCheck).Size(15, 15).TextColor(pal.done).Shrink(0)
		ui.Text(c, u.text).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		b := ui.Row(c).Height(28).Padding(0, 8).Radius(7).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label("撤销").Transition(fade)
		if b.Hovered() {
			b.Background(t.Accent.Alpha(0.1))
		}
		b.Children(func() { ui.Text(c, "撤销").FontSize(12.5).FontWeight(600).TextColor(pal.link) })
		if b.Clicked() {
			s.undoNow()
		}
		if smallIconButton(c, pal, icClose, "关闭").Clicked() {
			s.commitUndo()
		}
	})
}

// clipRunes cuts s to n characters, with … when it is cut.
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

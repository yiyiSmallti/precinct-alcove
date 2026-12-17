package shell

import (
	"fmt"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
)

type terminalTools struct {
	term                   *vterm.Terminal
	revision               int
	find, focus, focusTerm bool
	query                  string
	matchCase, regex       bool
	matches                []termMatch
	screen                 string
	current, nth, mark     int
	problem                string
	quick                  *quickDraft
	search                 termSearch
	held                   bool // the match wanted was selected in the last frame
	over, hidden           bool // the pointer is on the screen; and does not show, after typing
	pointer                [2]float32
	typed                  uint64
	files                  []string // what a clicked path may be, for the user to choose
}

// terminalGrid is a terminal's screen under its tools. live lets quick
// commands type into it; autofocus lets it take the keyboard, as the desk says.
func (s *Shell) terminalGrid(c *ui.Context, pal *palette, v *wsView, tk *taskView, term *vterm.Terminal, live, autofocus bool) {
	s.terminalGridSized(c, pal, v, tk, term, live, autofocus, 0, 0)
}

// terminalGridSized is terminalGrid with room for cols by rows cells, which
// scroll under the tools where the place is smaller; 0 takes what there is.
func (s *Shell) terminalGridSized(c *ui.Context, pal *palette, v *wsView, tk *taskView, term *vterm.Terminal, live, autofocus bool, cols, rows int) {
	a := &tk.termTools
	prefs := s.termPrefs()
	if a.term != term {
		*a = terminalTools{term: term, typed: prefs.typed.Load()}
	}
	if a.revision != prefs.revision {
		var o vterm.Options
		s.configureTerminal(&o)
		term.SetTheme(o.Theme, o.DarkTheme)
		term.SetFont(o.Font)
		term.SetCopyOnSelect(o.CopyOnSelect)
		term.SetScrollMultiplier(o.ScrollMultiplier)
		term.SetMinimumContrast(o.MinimumContrast)
		a.revision = prefs.revision
	}
	if text := prefs.copied.Swap(nil); text != nil {
		c.WriteClipboard(*text)
	}
	group := ui.Column(c).Key("terminal-grid").Grow(1).MinHeight(0)
	group.Children(func() {
		open := group.Shortcut(ui.Cmd, ui.KeyF)
		var marks func() termmarks.Set // nil without a command to go to
		if tk.term != nil && tk.term.term == term {
			if book := tk.term.marks; book.Len() > 0 {
				marks = func() termmarks.Set { set, _ := book.Set(); return set }
			}
		} else if hs := tk.hostScreen; hs != nil && hs.term == term && len(hs.marks.Marks) > 0 {
			marks = func() termmarks.Set { return hs.marks }
		}
		ui.Row(c).Gap(4).Padding(4, 0).AlignItems(ui.Center).Children(func() {
			if iconButton(c, pal, icSearch, withKey(tx("搜索终端"), "F"), a.find).Clicked() {
				open = true
			}
			if live {
				s.quickMenu(c, v, a)
			}
			ui.Spacer(c)
			if marks != nil {
				if smallButton(c, btnGhost, tx("上一命令")).Clicked() || group.Shortcut(ui.Cmd, ui.KeyUp) {
					a.jump(marks(), 1)
				}
				if smallButton(c, btnGhost, tx("下一命令")).Clicked() || group.Shortcut(ui.Cmd, ui.KeyDown) {
					a.jump(marks(), -1)
				}
			}
		})
		if open {
			if a.mark > 0 {
				a.query = ""
			}
			a.find, a.focus = true, true
			a.runSearch()
		}
		if a.poll() {
			c.AnimationFrame()
		}
		var before vterm.SearchStatus
		if a.find {
			a.searchBar(c, pal)
			before = term.SearchStatus()
		}
		screen := func() {
			el := vterm.View(c, term).Fill()
			if cols > 0 && rows > 0 {
				// Room for the cells of a monospace font of this size.
				p := prefs.active
				el.MinWidth(float32(cols)*p.Size*9/13 + 2*p.PadX + 4).MinHeight(float32(rows)*p.Size*18/13*p.Height + 2*p.PadY)
			}
			if a.focusTerm {
				el.Focus()
				a.focusTerm = false
			} else if autofocus && !a.find {
				v.desk.focusScreen(el, tk.meta.ID)
			}
			a.pointerPrefs(el, prefs, live && !a.find && a.quick == nil && len(a.files) == 0)
			if v.desk.inactiveScreen(tk.meta.ID) {
				el.Opacity(prefs.active.InactiveOpacity)
			}
		}
		if cols > 0 && rows > 0 {
			ui.ScrollBoth(c).Grow(1).MinHeight(0).Children(screen)
		} else {
			screen()
		}
		if a.find {
			a.selectOccurrence()
			if a.nth != 0 || term.SearchStatus() != before {
				c.AnimationFrame()
			}
			if group.Shortcut(0, ui.KeyEscape) {
				a.closeSearch()
			}
		}
		if a.quick != nil {
			s.terminalQuickDialog(c, pal, v, tk, a)
		}
		if len(a.files) > 0 {
			s.terminalFilesDialog(c, pal, v, a)
		}
	})
}

// pointerPrefs does what the preferences say of the pointer over the screen
// el: it takes the keyboard there, where takes allows it, and stays hidden
// from typing until it moves.
func (a *terminalTools) pointerPrefs(el ui.Element, prefs *terminalPreferences, takes bool) {
	over := el.Hovered()
	if prefs.active.HoverFocus && takes && over && !a.over && !el.Focused() {
		el.Focus()
	}
	a.over = over
	if !prefs.active.HideMouse {
		a.hidden, a.typed = false, prefs.typed.Load()
		return
	}
	x, y, _ := el.PointerPosition()
	if at := [2]float32{x, y}; at != a.pointer {
		a.pointer, a.hidden = at, false
	}
	if n := prefs.typed.Load(); n != a.typed {
		a.typed, a.hidden = n, true
	}
	if a.hidden {
		el.Cursor(ui.CursorNone)
	}
}

func (a *terminalTools) closeSearch() {
	a.term.EndSearch()
	a.focusTerm = true
	a.find = false
	a.cancelWork()
	if a.mark > 0 {
		a.query = "" // the command it showed must not outlive it
	}
	a.screen, a.matches, a.mark, a.nth = "", nil, 0, 0
}

func (a *terminalTools) step(delta int) {
	if !a.regex && !a.matchCase {
		a.nth = 0
		if delta > 0 {
			a.term.SearchNext()
		} else {
			a.term.SearchPrevious()
		}
	} else if n := len(a.matches); n > 0 {
		a.current = (a.current + delta + n) % n
		a.showMatch()
	}
}

func (a *terminalTools) searchBar(c *ui.Context, pal *palette) {
	ui.Row(c).Key("terminal-search").Gap(4).Padding(0, 0, 4).AlignItems(ui.Center).Children(func() {
		in := textField(c, pal, &a.query, btnM, true).Label(tx("搜索终端内容")).Placeholder(tx("搜索终端")).Grow(1).MinWidth(0)
		if a.focus {
			in.Focus().SetTextSelection(0, len([]rune(a.query)))
			a.focus = false
		}
		changed := in.Changed()
		for _, opt := range []struct {
			label, hint string
			on          *bool
		}{{"Aa", tx("区分大小写"), &a.matchCase}, {".*", tx("正则表达式"), &a.regex}} {
			style := btnGhost
			if *opt.on {
				style = btnSecondary
			}
			if smallButton(c, style, opt.label).Tooltip(opt.hint).Label(opt.hint).Clicked() {
				*opt.on = !*opt.on
				if a.mark > 0 {
					a.query = ""
				}
				changed = true
			}
		}
		if changed {
			a.runSearch()
		}
		st := a.term.SearchStatus()
		label := fmt.Sprintf("%d/%d", st.Selected, st.Total)
		if a.regex || a.matchCase {
			label = fmt.Sprintf("%d/%d", min(a.current+1, len(a.matches)), len(a.matches))
		}
		if a.working() || st.Searching {
			label = tx("搜索中")
		} else if a.problem != "" {
			label = a.problem
		}
		ui.Text(c, label).FontSize(12).TextColor(pal.subtle).SingleLine()
		if iconButton(c, pal, icChevron, tx("上一个匹配"), false).Rotate(180).Clicked() || in.Shortcut(ui.Shift, ui.KeyEnter) {
			a.step(-1)
		} else if in.Submitted() {
			a.step(1)
		}
		if iconButton(c, pal, icChevron, tx("下一个匹配"), false).Clicked() {
			a.step(1)
		}
		if iconButton(c, pal, icClose, tx("关闭终端搜索"), false).Clicked() {
			a.closeSearch()
		}
	})
}

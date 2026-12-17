package shell

import (
	"fmt"
	"regexp"
	"strings"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type terminalTools struct {
	term                   *vterm.Terminal
	revision               int
	cmd                    bool
	find, focus, focusTerm bool
	query                  string
	matchCase, regex       bool
	matches                [][]int
	screen                 string
	current, nth, mark     int
	problem                string
	quick                  *quickDraft
}

func (s *Shell) terminalGrid(c *ui.Context, pal *palette, v *wsView, tk *taskView, term *vterm.Terminal, live, autofocus bool) {
	a := &tk.termTools
	prefs := s.termPrefs()
	if a.term != term {
		*a = terminalTools{term: term}
	}
	if a.revision != prefs.revision {
		var o vterm.Options
		s.configureTerminal(&o)
		term.SetTheme(o.Theme, o.DarkTheme)
		term.SetFont(o.Font)
		term.SetCopyOnSelect(o.CopyOnSelect)
		a.revision = prefs.revision
	}
	group := ui.Column(c).Key("terminal-grid").Grow(1).MinHeight(0)
	group.Children(func() {
		open := group.Shortcut(ui.Cmd, ui.KeyF)
		var marks *markedConn
		if tk.term != nil && tk.term.term == term {
			marks = tk.term.marks
			a.cmd = tk.term.cmdShell
		}
		ui.Row(c).Gap(4).Padding(4, 0).AlignItems(ui.Center).Children(func() {
			if iconButton(c, pal, icSearch, withKey("搜索终端", "F"), a.find).Clicked() {
				open = true
			}
			if live {
				s.quickMenu(c, v, a)
			}
			ui.Spacer(c)
			if marks != nil {
				if line, _, _ := marks.target(1); line != "" {
					if smallButton(c, btnGhost, "上一命令").Clicked() || group.Shortcut(ui.Cmd, ui.KeyUp) {
						a.jump(marks, 1)
					}
					if smallButton(c, btnGhost, "下一命令").Clicked() || group.Shortcut(ui.Cmd, ui.KeyDown) {
						a.jump(marks, -1)
					}
				}
			}
		})
		if open {
			a.find, a.focus = true, true
			a.runSearch()
		}
		var before vterm.SearchStatus
		if a.find {
			a.searchBar(c, pal)
			before = term.SearchStatus()
		}
		el := vterm.View(c, term).Fill()
		if a.focusTerm {
			el.Focus()
			a.focusTerm = false
		} else if autofocus && !a.find {
			el.AutoFocus()
		}
		if a.find {
			a.selectOccurrence()
			if term.SearchStatus() != before {
				c.AnimationFrame()
			}
			if group.Shortcut(0, ui.KeyEscape) {
				a.closeSearch()
			}
		}
		if a.quick != nil {
			s.quickDialog(c, pal, v, a)
		}
	})
}

func (a *terminalTools) closeSearch() {
	a.term.EndSearch()
	a.focusTerm = true
	a.find = false
	a.screen, a.matches, a.mark, a.nth = "", nil, 0, 0
}

func (a *terminalTools) jump(m *markedConn, delta int) {
	line, nth, index := m.target(a.mark + delta)
	if line == "" {
		return
	}
	a.regex, a.matchCase, a.find = false, false, true
	a.query, a.mark, a.nth, a.problem = line, index, nth, ""
	a.matches, a.screen = nil, ""
	a.term.EndSearch()
	a.term.Search(line)
}

// A case-sensitive or regexp search first picks the exact substring and
// its occurrence in the rendered text. MyGo scrolls to that literal.
func (a *terminalTools) runSearch() {
	a.mark, a.nth, a.current = 0, 0, 0
	a.problem, a.matches, a.screen = "", nil, ""
	if !a.regex && !a.matchCase || a.query == "" {
		a.term.Search(a.query)
		return
	}
	a.term.EndSearch()
	pattern := a.query
	if !a.regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !a.matchCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile("(?m)" + pattern)
	if err != nil {
		a.problem = "表达式无效"
		return
	}
	a.screen = a.term.Text()
	for _, pair := range re.FindAllStringIndex(a.screen, 50001) {
		if pair[0] < pair[1] && !strings.Contains(a.screen[pair[0]:pair[1]], "\n") {
			a.matches = append(a.matches, pair)
		}
	}
	if len(a.matches) > 50000 {
		a.problem = "匹配过多"
		a.matches = nil
		return
	}
	a.showMatch()
}

func (a *terminalTools) showMatch() {
	if len(a.matches) == 0 {
		return
	}
	pair := a.matches[len(a.matches)-1-a.current]
	text := a.screen[pair[0]:pair[1]]
	a.nth = 1 + strings.Count(strings.ToLower(a.screen[pair[1]:]), strings.ToLower(text))
	a.term.Search(text)
}

func (a *terminalTools) selectOccurrence() {
	if a.nth == 0 {
		return
	}
	st := a.term.SearchStatus()
	if st.Searching {
		return
	}
	target := min(a.nth, st.Total)
	for range 64 {
		if st.Selected == target {
			a.nth = 0
			return
		}
		if st.Selected < target {
			a.term.SearchNext()
		} else {
			a.term.SearchPrevious()
		}
		st = a.term.SearchStatus()
	}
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
		in := textField(c, pal, &a.query, btnM, true).Label("搜索终端内容").Placeholder("搜索终端").Grow(1).MinWidth(0)
		if a.focus {
			in.Focus().SetTextSelection(0, len([]rune(a.query)))
			a.focus = false
		}
		changed := in.Changed()
		for _, opt := range []struct {
			label, hint string
			on          *bool
		}{{"Aa", "区分大小写", &a.matchCase}, {".*", "正则表达式", &a.regex}} {
			style := btnGhost
			if *opt.on {
				style = btnSecondary
			}
			if smallButton(c, style, opt.label).Tooltip(opt.hint).Label(opt.hint).Clicked() {
				*opt.on = !*opt.on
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
			if a.problem != "" {
				label = a.problem
			}
		} else if st.Searching {
			label = "搜索中"
		}
		ui.Text(c, label).FontSize(12).TextColor(pal.subtle).SingleLine()
		if iconButton(c, pal, icChevron, "上一个匹配", false).Rotate(180).Clicked() || in.Shortcut(ui.Shift, ui.KeyEnter) {
			a.step(-1)
		} else if in.Submitted() {
			a.step(1)
		}
		if iconButton(c, pal, icChevron, "下一个匹配", false).Clicked() {
			a.step(1)
		}
		if iconButton(c, pal, icClose, "关闭终端搜索", false).Clicked() {
			a.closeSearch()
		}
	})
}

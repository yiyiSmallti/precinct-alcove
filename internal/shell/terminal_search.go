package shell

import (
	"regexp"
	"strings"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
)

// Searches that MyGo's own does not do (case-sensitive, regular expressions)
// and the jumps between commands go through all of the terminal's text: up to
// 50000 rows. That happens off the UI thread, one at a time; what is asked
// meanwhile waits, and only the last of it runs.

// searchWork goes through text and returns what to do with what it found on
// the UI thread.
type searchWork func(text string) (apply func(a *terminalTools))

type termSearch struct {
	done  chan func(*terminalTools) // the running work's answer; nil when none runs
	next  func() func(*terminalTools)
	stale bool // the running work's answer is for a question no longer asked
}

// background runs w on the terminal's text as it is once w's turn comes.
func (a *terminalTools) background(w searchWork) {
	term := a.term
	a.queueWork(func() func(*terminalTools) { return w(term.Text()) })
}

func (a *terminalTools) queueWork(w func() func(*terminalTools)) {
	if a.search.done != nil {
		a.search.next, a.search.stale = w, true
		return
	}
	done := make(chan func(*terminalTools), 1)
	a.search = termSearch{done: done}
	go func() { done <- w() }()
}

// cancelWork drops what runs and waits.
func (a *terminalTools) cancelWork() {
	a.search.next, a.search.stale = nil, true
}

func (a *terminalTools) working() bool {
	return a.search.done != nil && (!a.search.stale || a.search.next != nil)
}

// poll takes the answer of finished work, and reports whether more is to
// come (UI thread, each frame).
func (a *terminalTools) poll() bool {
	b := &a.search
	if b.done == nil {
		return false
	}
	select {
	case apply := <-b.done:
		next, stale := b.next, b.stale
		a.search = termSearch{}
		if next != nil {
			a.queueWork(next)
		} else if !stale && apply != nil {
			apply(a)
		}
	default:
	}
	return a.search.done != nil
}

// termMatch is where a match of the last search is in the text it read.
type termMatch struct{ start, end int }

const maxMatches = 50000

// runSearch searches for the find bar's query as its options say.
func (a *terminalTools) runSearch() {
	a.mark, a.nth, a.current = 0, 0, 0
	a.problem, a.matches, a.screen = "", nil, ""
	a.cancelWork()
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
		a.problem = tx("表达式无效")
		return
	}
	a.background(func(text string) func(*terminalTools) {
		var found []termMatch
		for _, p := range re.FindAllStringIndex(text, maxMatches+1) {
			if p[0] < p[1] && strings.IndexByte(text[p[0]:p[1]], '\n') < 0 {
				found = append(found, termMatch{p[0], p[1]})
			}
		}
		if len(found) > maxMatches {
			return func(a *terminalTools) { a.problem = tx("匹配过多") }
		}
		if len(found) == 0 {
			return nil
		}
		last := found[len(found)-1]
		literal, nth := strings.Clone(text[last.start:last.end]), occurrence(text, last.start, last.end)
		return func(a *terminalTools) {
			a.matches, a.screen = found, text
			a.nth = nth
			a.term.Search(literal)
		}
	})
}

// showMatch selects the current match. MyGo searches for what it says, and
// selectOccurrence then picks it among those that say the same.
func (a *terminalTools) showMatch() {
	if len(a.matches) == 0 {
		return
	}
	m, text := a.matches[len(a.matches)-1-a.current], a.screen
	a.queueWork(func() func(*terminalTools) {
		literal, nth := strings.Clone(text[m.start:m.end]), occurrence(text, m.start, m.end)
		return func(a *terminalTools) {
			a.nth = nth
			a.term.Search(literal)
		}
	})
}

// occurrence is the place of text[start:end] among what says the same but
// for the case of ASCII letters, as MyGo searches, 1 the lowest.
func occurrence(text string, start, end int) int {
	return 1 + strings.Count(lowerASCII(text[end:]), lowerASCII(text[start:end]))
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// jump goes to the command delta places older than the one shown, reading
// what it says from the terminal as it is now.
func (a *terminalTools) jump(set termmarks.Set, delta int) {
	a.term.EndSearch()
	a.regex, a.matchCase, a.matches, a.screen = false, false, nil, ""
	a.nth, a.problem = 0, ""
	want := a.mark + delta
	a.mark = max(1, want)
	a.background(func(text string) func(*terminalTools) {
		rows := set.Find(text)
		if len(rows) == 0 {
			return func(a *terminalTools) {
				a.find, a.query, a.mark, a.problem = true, "", 0, tx("没有可跳转的命令")
			}
		}
		want = min(max(1, want), len(rows))
		row := rows[want-1]
		line, nth := strings.Clone(text[row.Start:row.End]), occurrence(text, row.Start, row.End)
		return func(a *terminalTools) {
			a.find, a.query, a.mark, a.nth = true, line, want, nth
			a.term.Search(line)
		}
	})
}

// forgetCommand closes a find bar that shows a command the terminal no longer
// holds, so that the bar does not keep what was cleared.
func (a *terminalTools) forgetCommand() {
	if a.mark > 0 {
		a.query = ""
		a.closeSearch()
	}
}

// cleared drops what was read from term before its user cleared it.
func (a *terminalTools) cleared(term *vterm.Terminal) {
	if a.term != term {
		return
	}
	a.cancelWork()
	if a.mark > 0 {
		a.query = ""
	}
	switch {
	case a.mark > 0:
		a.forgetCommand()
	case a.find:
		a.runSearch()
	}
	a.mark = 0
}

// selectOccurrence steps MyGo's search to the match wanted, for as long as a
// frame can spare.
func (a *terminalTools) selectOccurrence() {
	if a.nth == 0 && a.mark == 0 || a.working() {
		return
	}
	st := a.term.SearchStatus()
	if st.Searching {
		return
	}
	if st.Total == 0 {
		a.nth = 0
		a.forgetCommand()
	}
	if a.nth == 0 {
		return
	}
	target := min(a.nth, st.Total)
	for deadline := time.Now().Add(4 * time.Millisecond); ; {
		if st.Selected == target {
			// The find bar opening resizes the terminal, which lets go of
			// the match: done once it stays for a frame.
			if a.held {
				a.nth = 0
			}
			a.held = !a.held
			return
		}
		a.held = false
		if time.Now().After(deadline) {
			return
		}
		// Whichever way round is shorter: the search wraps.
		if (target-st.Selected+st.Total)%st.Total <= st.Total/2 {
			a.term.SearchNext()
		} else {
			a.term.SearchPrevious()
		}
		st = a.term.SearchStatus()
	}
}

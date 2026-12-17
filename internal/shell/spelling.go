package shell

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/publicweb"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/spell"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// writingAids is what checks words and reads web pages for the whole window.
type writingAids struct {
	openSpell func() (spell.System, error) // nil for the system's own
	checker   *spell.Checker
	noSpell   bool // the system has none that works here

	once  sync.Once
	web   *publicweb.Previews
	fetch func(ctx context.Context, url string) ([]byte, error) // of schemas, in tests
	// noSchema are those the user would not download.
	noSchema map[string]bool
	links    linkCards
}

// spellPause is how long typing stops before the words are checked.
const spellPause = 300 * time.Millisecond

// maxSpelled is the largest file whose words are checked as it changes.
const maxSpelled = 512 << 10

func spellSource() string { return tx("拼写") }

// spelling is the checker of words, nil while they are not checked.
func (s *Shell) spelling() *spell.Checker {
	w := &s.writing
	if !s.ownSettings().Editor.SpellCheck || w.noSpell {
		return nil
	}
	if w.checker == nil {
		open := w.openSpell
		if open == nil {
			open = spell.Open
		}
		sys, err := open()
		if err != nil {
			w.noSpell = true
			s.notice = tx("没法检查拼写：") + describe(err)
			return nil
		}
		w.checker = spell.NewChecker(sys)
	}
	return w.checker
}

// spellPost runs what the checker found under the frame's lock.
func (s *Shell) spellPost(fn func()) {
	if s.Post == nil {
		fn()
		return
	}
	s.post(fn)
}

// spellRun is one text's checking as it changes.
type spellRun struct {
	text    string
	gen     int
	known   bool // words are those of text
	busy    bool
	changed time.Time
	words   []spell.Range
}

// keep checks text once it rests, and reports whether words are its own now.
func (r *spellRun) keep(c *ui.Context, s *Shell, ck *spell.Checker, text string) bool {
	if r.known && r.text == text && r.gen == ck.Generation() {
		return true
	}
	if r.text != text {
		if r.known { // the first time at once, then as typing rests
			r.changed = c.Now()
		}
		r.text, r.known = text, false
	}
	if r.busy {
		return false
	}
	if wait := spellPause - c.Now().Sub(r.changed); wait > 0 && !r.changed.IsZero() {
		c.After(wait)
		return false
	}
	r.busy = true
	gen := ck.Generation()
	ck.Check(text, s.spellPost, func(words []spell.Range, err error) {
		r.busy = false
		if err != nil {
			s.writing.noSpell = true
			s.notice = tx("没法检查拼写：") + describe(err)
			return
		}
		if r.text == text {
			r.words, r.gen, r.known = words, gen, true
		}
	})
	return r.known && r.text == text
}

// misspelledAt is the word of words that holds byte at, its ends included.
func misspelledAt(words []spell.Range, at int) (spell.Range, bool) {
	for _, w := range words {
		if w.Start <= at && at <= w.End {
			return w, true
		}
	}
	return spell.Range{}, false
}

// wordMenu is the top of a menu on a misspelled word. The same suggestions
// stay for the word: a menu is built again for what was chosen in it.
type wordMenu struct {
	word string
	list []string
}

func (w *wordMenu) build(s *Shell, m *ui.Menu, ck *spell.Checker, word string, replace func(string)) {
	if w.word != word {
		w.word, w.list = word, ck.Suggest(word)
	}
	for _, to := range w.list {
		if m.Item(to).Chosen() {
			replace(to)
		}
	}
	if len(w.list) == 0 {
		m.Item(tx("没有拼写建议")).Disabled(true)
	}
	m.Separator()
	say := func(err error) {
		if err != nil {
			s.notice = tx("没有记住这个词：") + describe(err)
		}
	}
	if m.Item(tx("加入词典")).Chosen() {
		say(ck.Learn(word))
	}
	if m.Item(tx("忽略这个词")).Chosen() {
		say(ck.Ignore(word))
	}
	m.Separator()
}

// editSpell is the spelling of a Markdown file being edited.
type editSpell struct {
	run   spellRun
	at    uint64 // the version run.text is of, plus one
	text  string
	shown bool
	// What is marked: the version, the checker's generation, and the word
	// left alone while it is being typed.
	marked struct {
		version uint64
		gen     int
		skip    spell.Range
	}
	first uint64 // the version the edit began with, plus one
	menu  wordMenu
}

func (s *Shell) spellEdit(c *ui.Context, fp *filePreviewState, e *fileEdit) {
	if fp.meta.Kind != filepreview.KindMarkdown || e.long || e.buf.Len() > maxSpelled {
		return
	}
	ck := s.spelling()
	if ck == nil {
		return
	}
	sp := &e.spell
	version := e.buf.Version()
	if sp.first == 0 {
		sp.first = version + 1
	}
	if sp.at != version+1 {
		sp.at, sp.text = version+1, e.buf.String()
	}
	if !sp.run.keep(c, s, ck, sp.text) {
		return
	}
	var skip spell.Range
	if e.st.Focused() && sp.first != version+1 {
		if w, ok := misspelledAt(sp.run.words, e.st.Cursor()); ok && e.st.Cursor() == w.End {
			skip = w
		}
	}
	want := sp.marked
	want.version, want.gen, want.skip = version, sp.run.gen, skip
	if sp.shown && want == sp.marked {
		return
	}
	sp.shown, sp.marked = true, want
	var ds []editor.Diagnostic
	for _, w := range sp.run.words {
		if w != skip {
			ds = append(ds, editor.Diagnostic{Start: w.Start, End: w.End, Severity: editor.SeverityInfo, Source: spellSource(),
				Message: tx("可能拼错了，点右键看建议")})
		}
	}
	setDiagnosticsOf(e.st, spellSource(), version, ds)
}

// spellMenu puts the suggestions for the misspelled word at the caret, where
// a right click puts it, on top of the editor's own items.
func (s *Shell) spellMenu(m *ui.Menu, e *fileEdit) {
	ck := s.writing.checker
	if ck == nil || !e.spell.shown {
		return
	}
	at := e.st.Cursor()
	for _, d := range e.st.Diagnostics() {
		if d.Source != spellSource() || at < d.Start || at > d.End {
			continue
		}
		word := e.buf.Snapshot().Slice(d.Start, d.End)
		m.Separator()
		e.spell.menu.build(s, m, ck, word, func(to string) {
			e.buf.Edit(editor.Edit{Start: d.Start, End: d.End, Text: to})
			e.autofocus = true
		})
		return
	}
}

// areaSpell is the spelling of a chat box.
type areaSpell struct {
	run    spellRun
	lines  ui.TextLines
	scroll ui.ScrollState

	menu wordMenu
}

// spellArea underlines the misspelled words of a chat box, and offers others
// for them in its menu.
func (s *Shell) spellArea(c *ui.Context, pal *palette, area ui.Element, input *string, ed *chatEditor) {
	ck := s.spelling()
	if ck == nil {
		return
	}
	sp := &ed.spell
	text := *input
	area.TrackLines(&sp.lines).TrackScroll(&sp.scroll)
	if text == "" || !sp.run.keep(c, s, ck, text) {
		return
	}
	words := sp.run.words
	if len(words) == 0 {
		return
	}
	_, caret := area.TextSelection()
	at := len(string([]rune(text)[:min(caret, utf8.RuneCountInString(text))]))
	var ranges []ui.TextRange
	if pal.chat.markdown {
		ranges = markdownRanges(pal, c.Theme().Accent, text)
	}
	for _, m := range mentionSpans([]rune(text)) {
		ranges = append(ranges, ui.TextRange{Start: m[0], End: m[1], Weight: 600})
	}
	ink := c.Theme().Danger
	area.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if *input != text {
			return
		}
		for _, w := range words {
			if w.End == at && area.Focused() {
				continue // still being typed
			}
			for _, u := range areaWordRects(p, &sp.lines, text, w, ranges) {
				y := r.Y + u.Y + u.H - sp.scroll.Y
				if y > r.Y && y <= r.Y+r.H+1 {
					squiggle(p, r.X+u.X, y-2, u.W, ink)
				}
			}
		}
	})
	area.ContextMenu(func(m *ui.Menu) {
		_, caret := area.TextSelection()
		at := len(string([]rune(text)[:min(caret, utf8.RuneCountInString(text))]))
		if w, ok := misspelledAt(words, at); ok && *input == text {
			sp.menu.build(s, m, ck, text[w.Start:w.End], func(to string) {
				ed.caret, ed.setCaret = utf8.RuneCountInString(text[:w.Start]+to), true
				setDraft(input, text[:w.Start]+to+text[w.End:])
			})
		}
		m.EditItems()
	})
}

// areaWordRects is where a word shows in a text area, from the top left of
// its content: in more than one place when it wraps.
func areaWordRects(p *ui.Painter, lines *ui.TextLines, text string, w spell.Range, ranges []ui.TextRange) []ui.Rect {
	line := strings.Count(text[:w.Start], "\n")
	if line >= lines.Count() {
		return nil
	}
	head := strings.LastIndexByte(text[:w.Start], '\n') + 1
	first := utf8.RuneCountInString(text[:head])
	from := utf8.RuneCountInString(text[head:w.Start])
	to := from + utf8.RuneCountInString(text[w.Start:w.End])
	rest, _, _ := strings.Cut(text[head:], "\n")
	rs := []rune(rest)
	rows := lines.Rows(line)
	high := (lines.Top(line+1) - lines.Top(line)) / float32(len(rows))
	width := func(a, b int) float32 {
		if b <= a {
			return 0
		}
		n, _ := p.MeasureText(0, styledSpans(rs[a:b], first+a, ranges)...)
		return n
	}
	var out []ui.Rect
	for i, start := range rows {
		end := len(rs)
		if i+1 < len(rows) {
			end = rows[i+1]
		}
		a, b := max(from, start), min(to, end)
		if a >= b {
			continue
		}
		// From the word's end back: the spaces before it, at the end of a
		// measured text, would count for nothing.
		w := width(a, b)
		out = append(out, ui.Rect{X: width(start, b) - w, Y: lines.Top(line) + float32(i)*high, W: w, H: high})
	}
	return out
}

// styledSpans is rs, which starts at rune at of a chat box, with the weights
// ranges give it: bold words are wider.
func styledSpans(rs []rune, at int, ranges []ui.TextRange) []ui.Span {
	weight := func(i int) int {
		w := 0
		for _, r := range ranges {
			if r.Weight != 0 && r.Start <= i && i < r.End {
				w = r.Weight
			}
		}
		return w
	}
	var out []ui.Span
	from, was := 0, weight(at)
	for i := 1; i <= len(rs); i++ {
		if i < len(rs) && weight(at+i) == was {
			continue
		}
		out = append(out, ui.Span{Text: string(rs[from:i]), Size: composerFont, Weight: was})
		if i < len(rs) {
			from, was = i, weight(at+i)
		}
	}
	return out
}

// squiggle draws the wavy line under a misspelled word.
func squiggle(p *ui.Painter, x, y, w float32, ink ui.Color) {
	const half, up = 2, 1.5
	var path ui.Path
	path.MoveTo(x, y+up)
	for i := 0; float32(i)*half < w; i++ {
		dy := float32(0)
		if i%2 == 1 {
			dy = up
		}
		path.LineTo(min(x+float32(i+1)*half, x+w), y+dy)
	}
	p.StrokePath(&path, 1, ink)
}

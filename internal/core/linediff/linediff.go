// Package linediff compares two texts a line at a time, as a diff shows
// them: the lines both have, the ones only the old text has, the ones only
// the new one has, the number each carries on either side, and the words
// that changed within a line that was edited.
package linediff

import (
	"strconv"
	"strings"
	"unicode"
)

// Kind is what a line of a diff is.
type Kind uint8

const (
	// Same is a line both texts have.
	Same Kind = iota
	// Del is a line only the old text has.
	Del
	// Add is a line only the new text has.
	Add
	// Gap stands for lines a unified diff left out between two hunks.
	Gap
)

// Span is a run of a line's text, marked when it is one of the runs that
// changed: what a word-level diff highlights within an edited line.
type Span struct {
	Text    string
	Changed bool
}

// Line is one line of a diff: its kind, its number in the old text and in
// the new one (0 where it has none), its text, the runs that changed when
// it was paired with the line that replaced it, and, for a Gap, the lines
// it stands for.
type Line struct {
	Kind    Kind
	Old     int
	New     int
	Text    string
	Spans   []Span
	Omitted int
}

// Number is the line's number as a reader counts it: the new text's, else
// the old one's; 0 for a gap.
func (l Line) Number() int {
	if l.New > 0 {
		return l.New
	}
	return l.Old
}

// Count is how many lines a diff adds and how many it removes.
func Count(lines []Line) (added, removed int) {
	for _, l := range lines {
		switch l.Kind {
		case Add:
			added++
		case Del:
			removed++
		}
	}
	return added, removed
}

// Counts is Count of the diff of two texts.
func Counts(oldText, newText string) (added, removed int) {
	return Count(Lines(oldText, newText))
}

// Lines diffs two texts by line: the lines both have and those each has
// alone, in the order they read, with the numbers they carry on either
// side. Lines that changed and line up with the ones that replaced them
// carry the runs of their text that differ.
func Lines(oldText, newText string) []Line {
	a, b := split(oldText), split(newText)
	ops := script(a, b)
	out := make([]Line, 0, len(ops))
	oldN, newN := 1, 1
	for _, op := range ops {
		switch op.kind {
		case sameOp:
			out = append(out, Line{Kind: Same, Old: oldN, New: newN, Text: a[op.ai]})
			oldN++
			newN++
		case delOp:
			out = append(out, Line{Kind: Del, Old: oldN, Text: a[op.ai]})
			oldN++
		case addOp:
			out = append(out, Line{Kind: Add, New: newN, Text: b[op.bi]})
			newN++
		}
	}
	pair(out)
	return out
}

// Patch reads a unified diff into its lines, the changed ones carrying the
// numbers their hunk headers give them and the runs of them that differ
// from the line they replaced. A gap between two hunks stands for the
// lines the diff left out.
func Patch(text string) []Line {
	var out []Line
	var dels, adds []int // the runs of the hunk being read, by index
	flush := func() {
		pairRuns(out, dels, adds)
		dels, adds = dels[:0], adds[:0]
	}
	oldN, newN, prevOld := 0, 0, 0
	started := false
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			flush()
			a, c, ok := hunkStart(l)
			if !ok {
				continue
			}
			if started && a > prevOld {
				out = append(out, Line{Kind: Gap, Omitted: a - prevOld})
			}
			oldN, newN, started = a, c, true
		case !started:
			// The diff's headers name the file, which its own head does.
			continue
		case strings.HasPrefix(l, `\`):
			// "\ No newline at end of file" is the line before it, read again.
			continue
		case strings.HasPrefix(l, "+"):
			adds = append(adds, len(out))
			out = append(out, Line{Kind: Add, New: newN, Text: l[1:]})
			newN++
		case strings.HasPrefix(l, "-"):
			dels = append(dels, len(out))
			out = append(out, Line{Kind: Del, Old: oldN, Text: l[1:]})
			oldN++
		case strings.HasPrefix(l, " "):
			flush()
			out = append(out, Line{Kind: Same, Old: oldN, New: newN, Text: l[1:]})
			oldN++
			newN++
		}
		prevOld = oldN
	}
	flush()
	return out
}

// hunkStart reads a hunk header's first line on either side: @@ -a,b +c,d @@.
func hunkStart(l string) (oldStart, newStart int, ok bool) {
	f := strings.Fields(l)
	if len(f) < 3 {
		return 0, 0, false
	}
	atoi := func(s string) int {
		s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
		s, _, _ = strings.Cut(s, ",")
		n, _ := strconv.Atoi(s)
		return n
	}
	return atoi(f[1]), atoi(f[2]), true
}

// Hunk is a run of a diff's lines to show: its changed lines with the lines
// around them, and how many unchanged lines came before it.
type Hunk struct {
	From, To int
	Skip     int
}

// Hunks cuts a diff into the runs a page shows: each change with context
// lines around it, and the count of the unchanged lines left out before it.
// Two changes closer together than their context share one hunk; a context
// of 0 or less shows the lines as they are, without leaving any out.
func Hunks(lines []Line, context int) []Hunk {
	if context < 0 {
		context = 0
	}
	var out []Hunk
	end := 0 // the line past the last hunk
	for i := 0; i < len(lines); {
		if lines[i].Kind == Same || lines[i].Kind == Gap {
			i++
			continue
		}
		last := i
		for j := i + 1; j < len(lines); j++ {
			if lines[j].Kind == Same || lines[j].Kind == Gap {
				continue
			}
			if j-last-1 > 2*context {
				break
			}
			last = j
		}
		from := max(0, i-context)
		if from < end {
			from = end
		}
		to := min(len(lines), last+1+context)
		out = append(out, Hunk{From: from, To: to, Skip: from - end})
		end = to
		i = to
	}
	return out
}

// The lines of two texts, compared as the shortest run of removals and
// additions that turns one into the other.
const (
	sameOp int8 = iota
	delOp
	addOp
)

type editOp struct {
	kind   int8
	ai, bi int
}

// maxLines is as many lines as one side of a diff is compared line by line.
// Past it a step's change is counted rather than compared: it costs a frame
// to compare, and a step's preview would show a rewrite as one anyway.
const maxLines = 800

// maxEditPath is as long a run of edits as a diff walks before it takes the
// texts as rewritten.
const maxEditPath = 400

func split(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// script is the shortest run of removals and additions that turns a into b,
// line by line (Myers): the lines both keep, those a loses and those b
// gains. Texts too long to walk are one rewritten: a's lines go, b's come.
func script(a, b []string) []editOp {
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	ops := make([]editOp, 0, len(a)+len(b))
	for i := 0; i < head; i++ {
		ops = append(ops, editOp{sameOp, i, i})
	}
	ops = append(ops, walk(a[head:len(a)-tail], b[head:len(b)-tail], head)...)
	for i := 0; i < tail; i++ {
		ops = append(ops, editOp{sameOp, len(a) - tail + i, len(b) - tail + i})
	}
	return ops
}

// walk diffs the middle of two texts, past the lines they share at either
// end, its indexes moved by off.
func walk(a, b []string, off int) []editOp {
	n, m := len(a), len(b)
	if n == 0 || m == 0 || n > maxLines || m > maxLines {
		ops := make([]editOp, 0, n+m)
		for i := range a {
			ops = append(ops, editOp{delOp, off + i, 0})
		}
		for i := range b {
			ops = append(ops, editOp{addOp, 0, off + i})
		}
		return ops
	}
	// v[k] is the furthest x reached on the diagonal k = x - y, and trace
	// keeps v as each d began, to walk the path back by.
	offset := n + m
	v := make([]int, 2*(n+m)+3)
	var trace [][]int
	depth := -1
	for d := 0; d <= n+m && d <= maxEditPath && depth < 0; d++ {
		trace = append(trace, append([]int(nil), v...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				depth = d
				break
			}
		}
	}
	if depth < 0 {
		ops := make([]editOp, 0, n+m)
		for i := range a {
			ops = append(ops, editOp{delOp, off + i, 0})
		}
		for i := range b {
			ops = append(ops, editOp{addOp, 0, off + i})
		}
		return ops
	}
	var rev []editOp
	x, y := n, m
	for d := len(trace) - 1; d >= 0; d-- {
		kv := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && kv[offset+k-1] < kv[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := kv[offset+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, editOp{sameOp, off + x - 1, off + y - 1})
			x--
			y--
		}
		if d > 0 {
			if x == prevX {
				rev = append(rev, editOp{addOp, 0, off + y - 1})
			} else {
				rev = append(rev, editOp{delOp, off + x - 1, 0})
			}
		}
		x, y = prevX, prevY
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// pair marks, on each run of removed lines and the run of added lines that
// follows it, the runs of their text that differ, when the runs are of one
// length: the words that changed within a line the diff replaced.
func pair(lines []Line) {
	for i := 0; i < len(lines); {
		if lines[i].Kind != Del {
			i++
			continue
		}
		dels, adds := i, i
		for adds < len(lines) && lines[adds].Kind == Del {
			adds++
		}
		end := adds
		for end < len(lines) && lines[end].Kind == Add {
			end++
		}
		pairRuns(lines, indexes(dels, adds), indexes(adds, end))
		i = end
	}
}

func indexes(from, to int) []int {
	out := make([]int, 0, to-from)
	for i := from; i < to; i++ {
		out = append(out, i)
	}
	return out
}

// pairRuns gives each removed line of a run and the added line that took
// its place their changed runs, when the runs are of one length.
func pairRuns(lines []Line, dels, adds []int) {
	if len(dels) == 0 || len(dels) != len(adds) {
		return
	}
	for i := range dels {
		lines[dels[i]].Spans, lines[adds[i]].Spans = wordSpans(lines[dels[i]].Text, lines[adds[i]].Text)
	}
}

// maxWordCells is as many tokens of two lines as a word-level diff
// compares: past it the whole line reads as changed.
const maxWordCells = 20000

// wordSpans marks the runs of two lines that differ, word by word, on
// both: a line the diff paired with the one that replaced it shows which
// of its words changed. A word is a run of letters and digits; every other
// character, a CJK one included, is a word of its own.
func wordSpans(x, y string) (xs, ys []Span) {
	return tokenSpans(x, y, tokens(x), tokens(y))
}

func tokenSpans(x, y string, tx, ty []string) ([]Span, []Span) {
	if len(tx)*len(ty) > maxWordCells {
		return []Span{{Text: x, Changed: true}}, []Span{{Text: y, Changed: true}}
	}
	// keep[i*w+j] is the longest run of tokens tx[i:] and ty[j:] share.
	w := len(ty) + 1
	keep := make([]int32, (len(tx)+1)*w)
	for i := len(tx) - 1; i >= 0; i-- {
		for j := len(ty) - 1; j >= 0; j-- {
			if tx[i] == ty[j] {
				keep[i*w+j] = keep[(i+1)*w+j+1] + 1
			} else if a, b := keep[(i+1)*w+j], keep[i*w+j+1]; a >= b {
				keep[i*w+j] = a
			} else {
				keep[i*w+j] = b
			}
		}
	}
	okX, okY := make([]bool, len(tx)), make([]bool, len(ty))
	for i, j := 0, 0; i < len(tx) && j < len(ty); {
		switch {
		case tx[i] == ty[j]:
			okX[i], okY[j] = true, true
			i++
			j++
		case keep[(i+1)*w+j] >= keep[i*w+j+1]:
			i++
		default:
			j++
		}
	}
	return runs(tx, okX), runs(ty, okY)
}

// tokens cuts a line into its words: a run of letters and digits, or any
// other character on its own.
func tokens(s string) []string {
	var out []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
			word.Reset()
		}
	}
	for _, r := range s {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			word.WriteRune(r)
			continue
		}
		flush()
		out = append(out, string(r))
	}
	flush()
	return out
}

// runs groups a line's words into the runs both keep and those that
// changed.
func runs(words []string, same []bool) []Span {
	var out []Span
	for i := 0; i < len(words); {
		j := i + 1
		for j < len(words) && same[j] == same[i] {
			j++
		}
		out = append(out, Span{Text: strings.Join(words[i:j], ""), Changed: !same[i]})
		i = j
	}
	return out
}

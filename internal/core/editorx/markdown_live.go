package editorx

import (
	"strings"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// 所见即所得（实时预览）把 Markdown 文本切成一块块：光标所在的那块显示源码、
// 照常编辑，其它块显示渲染后的样子。块只是原文里的一段字节，编辑只替换那一
// 段，块外的字节（空行、没改的块）原样不动，所以保存回去不会重排格式。

// LiveKind is how a block of the live view shows.
type LiveKind uint8

const (
	// LiveMarkdown shows rendered.
	LiveMarkdown LiveKind = iota
	// LiveRaw shows as its source: front matter, and lines no block holds,
	// as link reference definitions.
	LiveRaw
	// LiveTask is a task list item: a check box that toggles in place, and
	// its text rendered.
	LiveTask
)

// LiveBlock is a block of a Markdown text: whole lines, [Start, End) in
// bytes, End before the newline of its last line.
type LiveBlock struct {
	Start, End int
	Kind       LiveKind
	// Checked and Box are a task's state and the offset of the byte in
	// its [ ], a space or an x.
	Checked bool
	Box     int
	// Body is where a task's text starts, after its [ ] and the space.
	Body int
}

// LiveBlocks cuts src into the blocks the live view shows: the top-level
// blocks, a list's items each on its own, so that one item is edited
// while the others show rendered. Every line that is not blank is in a
// block, and the blocks are in order and apart.
func LiveBlocks(src string) []LiveBlock {
	var out []LiveBlock
	off := 0
	if fm := frontMatterEnd(src); fm > 0 {
		out = append(out, LiveBlock{Start: 0, End: lineEnd(src, fm-1), Kind: LiveRaw})
		off = fm
	}
	rest := src[off:]
	d := parser.Parse(rest)
	var parsed []LiveBlock
	for j := range d.Children(0) {
		b := d.Block(j)
		if b.Kind != parser.List {
			parsed = append(parsed, lineSpan(rest, b.Start, b.End, off))
			continue
		}
		for k := range d.Children(j) {
			it := d.Block(k)
			lb := lineSpan(rest, it.Start, it.End, off)
			if it.Task != parser.NoTask {
				if box, body, ok := taskBox(src, lb.Start, lb.End); ok {
					lb.Kind, lb.Box, lb.Body, lb.Checked = LiveTask, box, body, it.Task == parser.Checked
				}
			}
			parsed = append(parsed, lb)
		}
	}
	// What the parser holds of two blocks on one line is one block; and
	// lines no block holds (a definition, the underline of a heading the
	// parser ends before) join the block right above them or, after a
	// blank line, make one of their own.
	pos := off
	if len(out) > 0 {
		pos = lineAfter(src, out[0].End)
	}
	add := func(b LiveBlock) {
		if n := len(out); n > 0 && b.Start <= out[n-1].End {
			if b.End > out[n-1].End {
				out[n-1].End = b.End
				out[n-1].Kind = demote(out[n-1].Kind)
			}
			return
		}
		out = append(out, b)
	}
	gap := func(to int) {
		for pos < to {
			e := lineEnd(src, pos)
			if strings.TrimSpace(src[pos:e]) != "" {
				if n := len(out); n > 0 && lineAfter(src, out[n-1].End) == pos {
					out[n-1].End = e
					out[n-1].Kind = demote(out[n-1].Kind)
				} else {
					out = append(out, LiveBlock{Start: pos, End: e, Kind: LiveRaw})
				}
			}
			pos = lineAfter(src, e)
		}
	}
	for _, b := range parsed {
		if b.Start < pos {
			b.Start = min(pos, b.End)
		}
		gap(b.Start)
		add(b)
		pos = max(pos, lineAfter(src, b.End))
	}
	gap(len(src))
	return out
}

// demote is the kind of a block that took in more lines: a task's text no
// longer stands alone beside its box.
func demote(k LiveKind) LiveKind {
	if k == LiveTask {
		return LiveMarkdown
	}
	return k
}

// frontMatterEnd is where YAML front matter that opens src ends, after the
// newline of its closing line, or 0.
func frontMatterEnd(src string) int {
	first := lineEnd(src, 0)
	if strings.TrimRight(src[:first], " \t\r") != "---" {
		return 0
	}
	for p := lineAfter(src, first); p < len(src); {
		e := lineEnd(src, p)
		switch strings.TrimRight(src[p:e], " \t\r") {
		case "---", "...":
			return lineAfter(src, e)
		}
		p = lineAfter(src, e)
	}
	return 0
}

// lineSpan is the whole lines of rest[start:end], in src's offsets.
func lineSpan(rest string, start, end, off int) LiveBlock {
	end = max(end, start+1)
	s := strings.LastIndexByte(rest[:start], '\n') + 1
	return LiveBlock{Start: s + off, End: lineEnd(rest, min(end, len(rest))-1) + off}
}

// lineEnd is the end of the line at p, before its newline (and the \r of
// a \r\n).
func lineEnd(src string, p int) int {
	p = max(p, 0)
	if p >= len(src) {
		return len(src)
	}
	e := len(src)
	if i := strings.IndexByte(src[p:], '\n'); i >= 0 {
		e = p + i
	}
	if e > p && src[e-1] == '\r' {
		e--
	}
	return e
}

// lineAfter is the start of the line after the one ending at e.
func lineAfter(src string, e int) int {
	if e < len(src) && src[e] == '\r' {
		e++
	}
	if e < len(src) && src[e] == '\n' {
		e++
	}
	return e
}

// taskBox finds the [ ] of the task item in src[start:end].
func taskBox(src string, start, end int) (box, body int, ok bool) {
	line := src[start:lineEnd(src, start)]
	m := reListMark.FindStringIndex(line)
	if m == nil {
		return 0, 0, false
	}
	i := strings.IndexByte(line[:m[1]], '[')
	if i < 0 {
		return 0, 0, false
	}
	return start + i + 1, start + m[1], start+m[1] <= end
}

// LiveTaskText is what a task item shows beside its check box: its text
// without the marker and box, its other lines out of the item's indent.
func LiveTaskText(src string, b LiveBlock) string {
	if b.Kind != LiveTask {
		return src[b.Start:b.End]
	}
	first := lineEnd(src, b.Start)
	text := src[b.Body:first]
	// The item's content is indented past its marker, as "- ".
	indent := strings.IndexByte(src[b.Start:b.Box], '[')
	for p := lineAfter(src, first); p < b.End; {
		e := lineEnd(src, p)
		line := src[p:e]
		n := 0
		for n < indent && n < len(line) && line[n] == ' ' {
			n++
		}
		text += "\n" + line[n:]
		p = lineAfter(src, e)
	}
	return text
}

// ToggleTask is the edit that checks or unchecks the task b: one byte.
func ToggleTask(src string, b LiveBlock) (start, end int, text string) {
	if b.Kind != LiveTask || b.Box >= len(src) {
		return 0, 0, ""
	}
	mark := " "
	if src[b.Box] == ' ' {
		mark = "x"
	}
	return b.Box, b.Box + 1, mark
}

// LiveBlockAt is the index of the block that holds offset p, or the first
// after it; len(blocks) when none is.
func LiveBlockAt(blocks []LiveBlock, p int) int {
	for i, b := range blocks {
		if p <= b.End {
			return i
		}
	}
	return len(blocks)
}

// LiveReferences is the link reference definitions of src, one to a line,
// for a block shown alone to resolve [text][label] as the whole text does.
func LiveReferences(src string) string {
	if !strings.Contains(src, "]:") {
		return ""
	}
	var b strings.Builder
	for line := range strings.Lines(src) {
		t := strings.TrimLeft(line, " ")
		if len(line)-len(t) > 3 || !strings.HasPrefix(t, "[") || strings.HasPrefix(t, "[^") {
			continue
		}
		if i := strings.Index(t, "]:"); i > 1 {
			b.WriteString(strings.TrimRight(t, "\r\n"))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

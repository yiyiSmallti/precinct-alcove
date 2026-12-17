package worktree

import "strings"

// ConflictBlock holds byte offsets into the unmodified editor buffer. Slicing
// the original also keeps CRLF, trailing whitespace and missing final newlines.
type ConflictBlock struct {
	Start, End, Line   int
	Mine, Base, Theirs string
}

// ConflictBlocks accepts merge, diff3 and zdiff3 output. Malformed blocks
// are for manual repair only. The flag also catches orphaned marker lines.
func ConflictBlocks(text string) (blocks []ConflictBlock, markers bool) {
	return ConflictFile{}.Blocks(text)
}

// Blocks uses the file's Git attribute, including widths below seven.
// Keep recognizing longer markers (e.g. nested merges). A bare line of
// equals signs outside a block is also a valid Markdown heading.
func (f ConflictFile) Blocks(text string) (blocks []ConflictBlock, markers bool) {
	minWidth := f.markerSize
	if minWidth <= 0 {
		minWidth = 7
	}
	var b ConflictBlock
	var width, body, incoming int
	for pos, line := 0, 1; pos < len(text); line++ {
		raw, _, more := strings.Cut(text[pos:], "\n")
		start := pos
		pos += len(raw)
		if more {
			pos++
		}
		raw = strings.TrimSuffix(raw, "\r")
		if len(raw) < minWidth || !strings.ContainsRune("<|=>", rune(raw[0])) {
			continue
		}
		n := 1
		for n < len(raw) && raw[n] == raw[0] {
			n++
		}
		if n < minWidth || raw[0] == '=' && n != width || (n < len(raw) && (raw[0] == '=' || raw[n] != ' ' && raw[n] != '\t')) {
			continue
		}
		markers = true
		if raw[0] == '<' {
			b = ConflictBlock{Start: start, Line: line}
			width, body, incoming = n, pos, 0
			continue
		}
		if n != width {
			continue
		}
		switch raw[0] {
		case '|':
			if incoming != 0 {
				width = 0
				continue
			}
			b.Mine = text[body:start]
			body = pos
			// A diff3 block may have an empty current side.
			incoming = -1
		case '=':
			if incoming > 0 {
				width = 0
				continue
			}
			if incoming < 0 {
				b.Base = text[body:start]
			} else {
				b.Mine = text[body:start]
			}
			incoming = pos
		case '>':
			if incoming > 0 {
				b.Theirs, b.End = text[incoming:start], pos
				blocks = append(blocks, b)
			}
			width = 0
		}
	}
	return blocks, markers
}

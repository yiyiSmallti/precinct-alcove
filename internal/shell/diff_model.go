package shell

import (
	"bytes"
	"fmt"
	"image"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/textenc"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

const autoDiffLines = 10000

type diffSource struct {
	lines   []string
	states  []uint64
	lexer   editor.Tokenizer
	width   int
	newline bool
}

func sourceLines(name string, data []byte) diffSource {
	var s diffSource
	if len(data) == 0 {
		return s
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	s.newline = strings.HasSuffix(text, "\n")
	s.lines = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if lang := editor.LanguageFor(name); lang != nil && lang.Tokenizer != nil {
		s.lexer = lang.Tokenizer
		s.states = make([]uint64, len(s.lines))
	}
	var state uint64
	var scratch []editor.Token
	for i, line := range s.lines {
		w := 0
		for _, ch := range diffDisplayLine(line) {
			switch {
			case ch == '\t':
				w += 4
			case ch > 255:
				w += 2
			default:
				w++
			}
		}
		s.width = max(s.width, w)
		if s.lexer != nil && len(line) <= diffLineBytes {
			s.states[i] = state
			scratch, state = s.lexer.Tokenize(line, state, scratch[:0])
		}
	}
	return s
}

// Keep the original text for display and comments. Each comparison key
// includes its terminator so blank lines and a missing final LF survive.
func (s diffSource) keys(trim bool) *editor.Buffer {
	var b strings.Builder
	for i, line := range s.lines {
		if i != 0 {
			b.WriteByte('\n')
		}
		if trim {
			line = strings.TrimSpace(line)
		}
		b.WriteString(line)
		if i == len(s.lines)-1 && !s.newline {
			b.WriteByte('!')
		} else {
			b.WriteByte('.')
		}
	}
	return editor.NewBuffer(b.String())
}

type diffContent struct {
	old, cur                 diffSource
	exact, trimmed           []editor.DiffHunk
	pictures                 [2]*ui.Bitmap
	picture, binary, limited bool
	// foreign is set when a side is not UTF-8: how it reads is up to the
	// encoding chosen.
	foreign bool
	err     string
}

func isDiffImage(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".gif", ".png", ".webp", ".bmp":
		return true
	}
	return false
}

func readDiffContent(v *worktree.Viewer, i int) *diffContent {
	return loadDiffContent(v, i, true, "")
}

// A nil result is a request for an explicit load, never a failed read.
func loadDiffContent(v *worktree.Viewer, i int, force bool, enc string) *diffContent {
	f := v.Files[i]
	p := &diffContent{picture: isDiffImage(f.Path) || isDiffImage(f.OldPath), binary: f.Binary}
	if p.binary && !p.picture {
		// Git calls UTF-16 text binary too.
		if p.foreign = true; enc == "" {
			return p
		}
	}
	read := v.ReadSmall
	if force {
		read = v.Read
	}
	a, b, err := read(i)
	if err != nil && p.binary && !p.picture {
		return p
	}
	if err == worktree.ErrViewerLarge {
		return nil
	}
	if err != nil {
		p.err = tx(err.Error())
		return p
	}
	if p.picture {
		for j, data := range [][]byte{a, b} {
			if len(data) == 0 {
				continue
			}
			cfg, _, e := image.DecodeConfig(bytes.NewReader(data))
			if e != nil || int64(cfg.Width)*int64(cfg.Height) > 24_000_000 {
				continue
			}
			p.pictures[j], _ = ui.DecodeBitmap(data)
		}
		if p.pictures[0] != nil || p.pictures[1] != nil {
			return p
		}
		p.picture = false
	}
	if f.Binary || !textenc.IsUTF8(a) || !textenc.IsUTF8(b) {
		p.foreign = true
		var ok bool
		if a, b, ok = textenc.DecodePair(a, b, enc); !ok {
			p.binary = true
			return p
		}
		p.binary = false
	}
	if diffTextTooLarge(a, b) {
		p.err = tx("改动前后合计超过 600 万字符，无法预览")
		p.limited = true
		return p
	}
	if bytes.Count(a, []byte{'\n'})+bytes.Count(b, []byte{'\n'}) > 600000 {
		p.err = tx("文件超过 60 万行，无法预览")
		p.limited = true
		return p
	}
	p.old, p.cur = sourceLines(f.Path, a), sourceLines(f.Path, b)
	compare := func(trim bool) []editor.DiffHunk {
		if len(a) == 0 || len(b) == 0 {
			if len(a)+len(b) == 0 {
				return nil
			}
			return []editor.DiffHunk{{OldEnd: len(p.old.lines), NewEnd: len(p.cur.lines)}}
		}
		d := editor.DiffState{Old: p.old.keys(trim), New: p.cur.keys(trim)}
		return d.Hunks()
	}
	p.exact, p.trimmed = compare(false), compare(true)
	return p
}

type diffPart struct {
	data                               *diffContent
	large                              bool
	loading, collapsed, viewed, manual bool
	start                              int
	open                               map[int]bool
}

type diffRowKind uint8

const (
	diffHeader diffRowKind = iota
	diffInfo
	diffContext
	diffChange
	diffHidden
)

// A row's coordinates are one-based. A zero is the empty half of
// a replacement, never a file line.
type diffRow struct {
	file int
	kind diffRowKind
	a, b int
	// pair is the opposite line for an inline replacement, or the gap size.
	pair int
}

func (p *diffPart) rows(file int, prefs diffPrefs) ([]diffRow, []int) {
	data := p.data
	if p.collapsed {
		return nil, nil
	}
	if data == nil || data.err != "" || data.binary || data.picture {
		return []diffRow{{file: file, kind: diffInfo}}, nil
	}
	changes := data.trimmed
	if prefs.Spaces {
		changes = data.exact
	}
	if len(changes) == 0 && (len(data.cur.lines) == 0 || prefs.Fold) {
		return []diffRow{{file: file, kind: diffInfo}}, nil
	}
	size := len(data.old.lines) + len(data.cur.lines)
	if prefs.Fold {
		size = min(size, len(changes)*10)
	}
	rows := make([]diffRow, 0, size)
	var jumps []int
	a, b := 0, 0
	context := func(to int, last bool) {
		left, right := 0, 0
		if a > 0 || b > 0 {
			left = diffCtx
		}
		if !last {
			right = diffCtx
		}
		count := to - a - left - right
		for a < to {
			if prefs.Fold && count > 0 && a == to-right-count && !p.open[a+1] {
				rows = append(rows, diffRow{file, diffHidden, a + 1, b + 1, count})
				a += count
				b += count
				continue
			}
			a++
			b++
			rows = append(rows, diffRow{file, diffContext, a, b, 0})
		}
	}
	for _, h := range changes {
		context(h.OldStart, false)
		jumps = append(jumps, len(rows))
		if prefs.Split {
			for a < h.OldEnd || b < h.NewEnd {
				r := diffRow{file: file, kind: diffChange}
				if a < h.OldEnd {
					a++
					r.a = a
				}
				if b < h.NewEnd {
					b++
					r.b = b
				}
				rows = append(rows, r)
			}
		} else {
			for a < h.OldEnd {
				a++
				pair := h.NewStart + a - h.OldStart
				if pair > h.NewEnd {
					pair = 0
				}
				rows = append(rows, diffRow{file, diffChange, a, 0, pair})
			}
			for b < h.NewEnd {
				b++
				pair := h.OldStart + b - h.NewStart
				if pair > h.OldEnd {
					pair = 0
				}
				rows = append(rows, diffRow{file, diffChange, 0, b, pair})
			}
		}
	}
	context(len(data.old.lines), true)
	return rows, jumps
}

func diffFileTitle(f worktree.FileDiff) string {
	if f.OldPath != "" {
		return fmt.Sprintf("%s → %s", f.OldPath, f.Path)
	}
	return f.Path
}

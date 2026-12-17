package spell

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Mask is text with everything that is not prose blanked: code blocks and
// spans, links, HTML, paths, names of code, numbers and ideographs. It keeps
// the line breaks and the length in bytes, so that what is found in it is at
// the same place in text.
func Mask(text string) string {
	out := []byte(text)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	fence := ""
	list, blankBefore, indented := false, true, false
	front := strings.HasPrefix(text, "---\n") && strings.Contains(text[3:], "\n---")
	eachLine(text, func(at int, line string) {
		trimmed := strings.TrimSpace(line)
		was := blankBefore
		blankBefore = trimmed == ""
		switch {
		case front:
			front = at == 0 || trimmed != "---"
			blank(at, at+len(line))
			return
		case fence != "":
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			blank(at, at+len(line))
			return
		case strings.HasPrefix(trimmed, "```"), strings.HasPrefix(trimmed, "~~~"):
			n := len(trimmed) - len(strings.TrimLeft(trimmed, trimmed[:1]))
			fence = trimmed[:n]
			blank(at, at+len(line))
			return
		case trimmed == "":
			return
		}
		deep := strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
		if !deep {
			list = listItem(trimmed) || list && line[0] == ' '
		}
		if indented = deep && !list && (was || indented); indented {
			blank(at, at+len(line))
			return
		}
		maskLine(line, func(from, to int) { blank(at+from, at+to) })
	})
	return string(out)
}

func listItem(line string) bool {
	if len(line) > 1 && strings.ContainsRune("-*+", rune(line[0])) && line[1] == ' ' {
		return true
	}
	n := 0
	for n < len(line) && line[n] >= '0' && line[n] <= '9' {
		n++
	}
	return n > 0 && n+1 < len(line) && (line[n] == '.' || line[n] == ')') && line[n+1] == ' '
}

func maskLine(line string, blank func(from, to int)) {
	b := []byte(line)
	cut := func(from, to int) {
		blank(from, to)
		for i := from; i < to; i++ {
			b[i] = ' '
		}
	}
	// A link's definition: [name]: address
	if strings.HasPrefix(line, "[") {
		if i := strings.Index(line, "]:"); i > 0 {
			cut(0, len(line))
			return
		}
	}
	for i := 0; i < len(b); {
		switch b[i] {
		case '`':
			n := 1
			for i+n < len(b) && b[i+n] == '`' {
				n++
			}
			end := closing(string(b), i+n, n)
			if end < 0 {
				i += n
				continue
			}
			cut(i, end)
			i = end
		case ']':
			// [words](address) and [words][name]: only the words are prose.
			if i+1 < len(b) && (b[i+1] == '(' || b[i+1] == '[') {
				if end := bracketEnd(string(b), i+1); end > 0 {
					cut(i+1, end)
					i = end
					continue
				}
			}
			i++
		case '<':
			if end := strings.IndexByte(string(b[i:]), '>'); end > 1 && b[i+1] != ' ' {
				cut(i, i+end+1)
				i += end + 1
				continue
			}
			i++
		case '@':
			// A mention: @「文件 a/b.md」
			rest := string(b[i+1:])
			if strings.HasPrefix(rest, "「") {
				if end := strings.Index(rest, "」"); end > 0 {
					to := i + 1 + end + len("」")
					cut(i, to)
					i = to
					continue
				}
			}
			i++
		default:
			i++
		}
	}
	// What is left, by the runs between spaces and ideographs.
	s := string(b)
	start := -1
	run := func(end int) {
		if start >= 0 {
			maskRun(s[start:end], start, blank)
			start = -1
		}
	}
	for i, r := range s {
		if unicode.IsSpace(r) || r == utf8.RuneError || ideograph(r) || r > 0x2e80 && unicode.IsPunct(r) {
			run(i)
			if !unicode.IsSpace(r) {
				_, n := utf8.DecodeRuneInString(s[i:])
				blank(i, i+n)
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	run(len(s))
}

// maskRun blanks a run without spaces unless it reads as words.
func maskRun(s string, at int, blank func(from, to int)) {
	core := strings.TrimFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("/\\@_#$~", r)
	})
	if strings.ContainsAny(core, "/\\@_#$~=<>{}[]|:.0123456789") {
		blank(at, at+len(s))
		return
	}
	for _, w := range words(s) {
		word := s[w.Start:w.End]
		if utf8.RuneCountInString(word) < 2 || codeName(word) {
			blank(at+w.Start, at+w.End)
		}
	}
}

// codeName is a word written as code or an abbreviation is: fooBar, HTTP.
func codeName(w string) bool {
	upper, lower := 0, 0
	for i, r := range w {
		switch {
		case unicode.IsUpper(r):
			if upper++; i > 0 && lower > 0 {
				return true
			}
		case unicode.IsLower(r):
			if lower++; upper > 1 {
				return true
			}
		}
	}
	return lower == 0 && upper > 0
}

// closing is where the run of n backticks from from on ends, or -1.
func closing(s string, from, n int) int {
	for i := from; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		k := i
		for k < len(s) && s[k] == '`' {
			k++
		}
		if k-i == n {
			return k
		}
		i = k
	}
	return -1
}

// bracketEnd is the end of the bracket that opens at at, or -1.
func bracketEnd(s string, at int) int {
	open, shut, depth := s[at], byte(')'), 0
	if open == '[' {
		shut = ']'
	}
	for i := at; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case open:
			depth++
		case shut:
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

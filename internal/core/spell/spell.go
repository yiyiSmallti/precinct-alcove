// Package spell finds misspelled words with the system's own spell checker:
// NSSpellChecker on macOS, ISpellChecker on Windows. Nothing leaves the
// computer, and the user's own dictionary is the system's.
package spell

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
)

// System is the system's checker. Its methods are called on the UI thread.
type System interface {
	// Check finds the misspelled words of text, in UTF-16 units, and gives
	// them to done from any goroutine.
	Check(text string, done func([]Unit, error))
	// Suggest lists what word may have meant, best first.
	Suggest(word string) []string
	// Learn adds word to the user's dictionary; Ignore skips it until the
	// app quits.
	Learn(word string) error
	Ignore(word string) error
}

// Unit is a range in UTF-16 units.
type Unit struct{ Start, Len int }

// Range is a range of bytes.
type Range struct{ Start, End int }

// maxRequest is how much text goes to the system at once.
const maxRequest = 32 << 10

// Checker checks texts a line at a time and remembers the lines it has
// checked, so that typing in a long file only checks the line typed in. Use
// it on the UI thread.
type Checker struct {
	sys   System
	lines map[string][]Range // a line with only its words left → its mistakes
	gen   int
}

func NewChecker(sys System) *Checker {
	return &Checker{sys: sys, lines: map[string][]Range{}}
}

// maxLines bounds the lines remembered.
const maxLines = 50_000

// Check finds the misspelled words of text outside its code and links. done
// runs through post, on the UI thread; at once when every line is known.
func (c *Checker) Check(text string, post func(func()), done func([]Range, error)) {
	masked := Mask(text)
	var batches []string
	var b strings.Builder
	asked := map[string]bool{}
	eachLine(masked, func(_ int, line string) {
		if _, ok := c.lines[line]; ok || asked[line] || strings.TrimSpace(line) == "" {
			return
		}
		asked[line] = true
		if b.Len() > 0 && b.Len()+len(line) > maxRequest {
			batches = append(batches, b.String())
			b.Reset()
		}
		b.WriteString(line)
		b.WriteByte('\n')
	})
	if b.Len() > 0 {
		batches = append(batches, b.String())
	}
	c.next(batches, post, func(err error) {
		if err != nil {
			done(nil, err)
			return
		}
		var out []Range
		eachLine(masked, func(at int, line string) {
			for _, r := range c.lines[line] {
				out = append(out, Range{at + r.Start, at + r.End})
			}
		})
		done(out, nil)
	})
}

func (c *Checker) next(batches []string, post func(func()), done func(error)) {
	if len(batches) == 0 {
		done(nil)
		return
	}
	text, gen := batches[0], c.gen
	c.sys.Check(text, func(units []Unit, err error) {
		post(func() {
			if err != nil {
				done(err)
				return
			}
			if gen == c.gen {
				c.keep(text, units)
			}
			c.next(batches[1:], post, done)
		})
	})
}

// keep remembers the mistakes of text by line.
func (c *Checker) keep(text string, units []Unit) {
	if len(c.lines) > maxLines {
		clear(c.lines)
	}
	wrong := bytesOf(text, units)
	eachLine(text, func(at int, line string) {
		if line == "" {
			return
		}
		var found []Range
		for _, w := range words(line) {
			// They come in order: the first that ends after the word starts.
			i := sort.Search(len(wrong), func(i int) bool { return wrong[i].End > at+w.Start })
			if i < len(wrong) && wrong[i].Start < at+w.End {
				found = append(found, w)
			}
		}
		c.lines[line] = found
	})
}

// Suggest lists what word may have meant, at most eight.
func (c *Checker) Suggest(word string) []string {
	out := c.sys.Suggest(word)
	return out[:min(len(out), 8)]
}

// Learn adds word to the user's dictionary.
func (c *Checker) Learn(word string) error { return c.forget(c.sys.Learn(word)) }

// Ignore skips word until the app quits.
func (c *Checker) Ignore(word string) error { return c.forget(c.sys.Ignore(word)) }

// forget drops what was found, as a word's answer changed.
func (c *Checker) forget(err error) error {
	c.gen++
	clear(c.lines)
	return err
}

// Generation changes when texts need checking again.
func (c *Checker) Generation() int { return c.gen }

func eachLine(text string, fn func(at int, line string)) {
	for at := 0; at <= len(text); {
		n := strings.IndexByte(text[at:], '\n')
		if n < 0 {
			fn(at, text[at:])
			return
		}
		fn(at, text[at:at+n])
		at += n + 1
	}
}

// bytesOf turns sorted ranges of UTF-16 units of text into ranges of bytes.
func bytesOf(text string, units []Unit) []Range {
	out := make([]Range, 0, len(units))
	marks := make([]int, 0, 2*len(units))
	for _, u := range units {
		marks = append(marks, u.Start, u.Start+u.Len)
	}
	at, k := 0, 0
	var bytes []int
	for i, r := range text {
		for k < len(marks) && marks[k] <= at {
			bytes = append(bytes, i)
			k++
		}
		at += utf16.RuneLen(r)
	}
	for ; k < len(marks); k++ {
		bytes = append(bytes, len(text))
	}
	for i := 0; i+1 < len(bytes); i += 2 {
		out = append(out, Range{bytes[i], bytes[i+1]})
	}
	return out
}

// words are the words of a line that Mask left in it.
func words(line string) []Range {
	var out []Range
	start := -1
	for i, r := range line {
		if inWord(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, trimQuotes(line, Range{start, i}))
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, trimQuotes(line, Range{start, len(line)}))
	}
	return out
}

func inWord(r rune) bool {
	return r == '\'' || r == '’' || unicode.IsLetter(r) && !ideograph(r) || unicode.IsMark(r)
}

func trimQuotes(s string, r Range) Range {
	w := s[r.Start:r.End]
	r.Start += len(w) - len(strings.TrimLeft(w, "'’"))
	r.End -= len(w) - len(strings.TrimRight(w, "'’"))
	r.End = max(r.End, r.Start)
	return r
}

// ideograph is a script written without spaces, which spelling does not cover.
func ideograph(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar, unicode.Bopomofo)
}

// noNUL keeps a NUL from ending the string early on its way to the system.
func noNUL(s string) string { return strings.ReplaceAll(s, "\x00", " ") }

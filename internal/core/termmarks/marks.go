// Package termmarks remembers which rows of a terminal are commands a shell
// ran (OSC 133;C) without keeping what they say. A command may hold a
// password: clearing the terminal, or the scrollback letting go of it, must
// leave nothing to bring it back. So a mark is a salted digest, and the
// commands themselves are only ever read from what the terminal still holds.
package termmarks

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
)

const (
	maxMarks = 512
	maxLine  = 2048 // bytes of a command's row
)

// Mark is the digest of the last Len bytes of a command's row.
type Mark struct {
	Sum string `json:"sum"`
	Len int    `json:"len"`
	// Prompted marks a command without its prompt: some prompt is before
	// it on its row, or the row is output that says the same.
	Prompted bool `json:"prompted,omitempty"`
}

// Set is a terminal's marks, as a resident host gives them to a window.
type Set struct {
	Salt  []byte `json:"salt,omitempty"`
	Marks []Mark `json:"marks"`
}

func (s Set) sum(text string) string {
	h := sha256.New()
	h.Write(s.Salt)
	h.Write([]byte(text))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// Span is a row of a text, as byte offsets.
type Span struct{ Start, End int }

// Find returns the rows of text that are marked commands, the newest (the
// lowest) first.
func (s Set) Find(text string) []Span {
	if len(s.Marks) == 0 {
		return nil
	}
	byLen := map[int]map[string]bool{} // each length's digests, and whether all need a prompt
	var lens []int
	for _, m := range s.Marks {
		if m.Len <= 0 {
			continue
		}
		if byLen[m.Len] == nil {
			byLen[m.Len] = map[string]bool{}
			lens = append(lens, m.Len)
		}
		prev, seen := byLen[m.Len][m.Sum]
		byLen[m.Len][m.Sum] = m.Prompted && (prev || !seen)
	}
	var out []Span
	for end := len(text); end >= 0; {
		start := strings.LastIndexByte(text[:end], '\n') + 1
		line := strings.TrimSpace(text[start:end])
		if line != "" && len(line) <= maxLine*2 {
			at := start + strings.Index(text[start:end], line)
			for _, n := range lens {
				if n > len(line) {
					continue
				}
				before := line[:len(line)-n]
				prompted, ok := byLen[n][s.sum(line[len(line)-n:])]
				if ok && (before == "" && !prompted || before != "" && !wordEnd(before)) {
					out = append(out, Span{at, at + len(line)})
					break
				}
			}
		}
		end = start - 1
	}
	return out
}

// wordEnd reports whether a word goes on past s, so that what follows is the
// tail of a longer word rather than a command after a prompt.
func wordEnd(s string) bool {
	c := s[len(s)-1]
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// Book collects a running terminal's marks. Its methods are safe on any
// goroutine; a nil Book has none.
type Book struct {
	mu      sync.Mutex
	set     Set
	version uint64
}

// Add marks row, a command's, or with prompted only the command on it.
func (b *Book) Add(row string, prompted bool) {
	row = strings.TrimSpace(row)
	if b == nil || row == "" || len(row) > maxLine {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.set.Salt == nil {
		b.set.Salt = make([]byte, 16)
		rand.Read(b.set.Salt)
	}
	m := Mark{b.set.sum(row), len(row), prompted}
	// Once each: the rows are found by what they say, however often it ran.
	b.set.Marks = slices.DeleteFunc(b.set.Marks, func(o Mark) bool { return o == m })
	if len(b.set.Marks) == maxMarks {
		b.set.Marks = slices.Delete(b.set.Marks, 0, 1)
	}
	b.set.Marks = append(b.set.Marks, m)
	b.version++
}

// Clear forgets every mark.
func (b *Book) Clear() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.set.Marks) > 0 {
		b.set = Set{}
		b.version++
	}
}

// Replace takes the marks of the terminal this one mirrors.
func (b *Book) Replace(s Set) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.set = Set{slices.Clone(s.Salt), slices.Clone(s.Marks)}
	b.version++
}

// Set returns a copy of the marks, and a number that changes with them.
func (b *Book) Set() (Set, uint64) {
	if b == nil {
		return Set{}, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return Set{slices.Clone(b.set.Salt), slices.Clone(b.set.Marks)}, b.version
}

// Len is how many marks there are.
func (b *Book) Len() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.set.Marks)
}

// Version is the number Set returns, without the marks.
func (b *Book) Version() uint64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.version
}

// The notifications (OSC 777) by which a shell on Windows reports a command.
// MyGo's pseudo-console keeps the program's output to itself there, so that
// OSC 133 is not to be seen, but passes these on.
const (
	// TitleCommand comes with the command's text, in base64.
	TitleCommand = "alcove-command"
	// TitleHistory comes with a row of bash's history, in base64.
	TitleHistory = "alcove-history"
)

// Notify takes a notification that reports a command, and tells whether it
// was one.
func (b *Book) Notify(title, body string) bool {
	if title != TitleCommand && title != TitleHistory {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil {
		return true
	}
	text := strings.TrimSpace(string(raw))
	if title == TitleHistory {
		// "  12  cmd", or "  12* cmd" for an entry that was edited.
		rest := strings.TrimLeft(text, "0123456789")
		if rest == text {
			return true
		}
		text = strings.TrimSpace(strings.TrimPrefix(rest, "*"))
	}
	// Its last row is the one its output comes under.
	b.Add(text[strings.LastIndexByte(text, '\n')+1:], true)
	return true
}

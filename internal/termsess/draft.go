package termsess

import (
	"bytes"
	"sync"
	"unicode/utf8"
)

// Draft tells from what is written to an agent's terminal whether its input
// holds something nobody sent yet: text pasted in and entered by Alcove on
// its own would go out together with it. In doubt it says there is one; the
// user's Enter or Ctrl+C settles it. The zero value is an empty input. Safe
// from any goroutine.
type Draft struct {
	mu    sync.Mutex
	n     int    // characters typed since the input was empty
	words bool   // some besides the keys that answer a dialog
	moved bool   // the cursor, or the input came from elsewhere: n is no count
	slash bool   // the last one was a backslash: Enter adds a line
	paste bool   // within a bracketed paste
	rest  []byte // an escape sequence cut off at the end of a write
}

// Held reports whether the input holds something.
func (d *Draft) Held() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.moved || d.words && d.n > 0
}

func (d *Draft) clear() { d.n, d.words, d.moved, d.slash = 0, false, false, false }

// typed counts a character. Digits, y and n alone answer a dialog, which
// takes them without Enter: they are no draft until more follows.
func (d *Draft) typed(r rune) {
	d.n++
	d.words = d.words || !(r >= '0' && r <= '9' || r == 'y' || r == 'n')
	d.slash = r == '\\'
}

// Write takes what is written to the program: keys, pastes, and the
// terminal's own answers and reports, which are no input.
func (d *Draft) Write(p []byte) (int, error) {
	if d == nil {
		return len(p), nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	data := append(d.rest, p...)
	d.rest = nil
	for len(data) > 0 {
		if data[0] == 0x1b && len(data) > 1 {
			n := d.escape(data)
			if n == 0 {
				if len(data) < 4<<10 { // else it is no sequence
					d.rest = bytes.Clone(data)
				}
				break
			}
			data = data[n:]
			continue
		}
		r, n := utf8.DecodeRune(data)
		if r == utf8.RuneError && n == 1 && !utf8.FullRune(data) {
			d.rest = bytes.Clone(data)
			break
		}
		data = data[n:]
		switch {
		case d.paste:
			d.n++
			d.words = true
		case r == '\r':
			if d.slash {
				d.slash = false
			} else {
				d.clear()
			}
		case r == 0x03: // Ctrl+C
			d.clear()
		case r == 0x7f || r == 0x08:
			d.back()
		case r == 0x15: // Ctrl+U: the line
			if !d.moved {
				d.clear()
			}
		case r == '\t' || r == 0x10 || r == 0x0e || r == 0x12 || r == 0x19:
			d.moved = true // a suggestion, the history or what was cut
		case r >= ' ':
			d.typed(r)
		}
	}
	return len(p), nil
}

func (d *Draft) back() {
	d.slash = false
	if d.n--; d.n <= 0 && !d.moved {
		d.clear()
	}
	d.n = max(d.n, 0)
}

// escape takes the sequence data starts with and returns its length, 0 when
// the rest of it is still to come.
func (d *Draft) escape(data []byte) int {
	switch data[1] {
	case ']', 'P', '_', '^', 'X': // a string, up to BEL or ST
		for i := 2; i < len(data); i++ {
			if data[i] == 0x07 {
				return i + 1
			}
			if data[i] == 0x1b && i+1 < len(data) && data[i+1] == '\\' {
				return i + 2
			}
		}
		return 0
	case 'O':
		if len(data) < 3 {
			return 0
		}
		d.arrow(data[2])
		return 3
	case '[':
	case '\r': // Alt+Enter: a line more
		d.moved = true
		return 2
	case 0x1b:
		return 1
	default:
		return 2 // Alt and a key
	}
	i := 2
	for i < len(data) && (data[i] < 0x40 || data[i] > 0x7e) {
		i++
	}
	if i == len(data) {
		return 0
	}
	args, final := data[2:i], data[i]
	switch {
	case final == 'M' && len(args) == 0: // a click, its place in three bytes
		if len(data) < i+4 {
			return 0
		}
		return i + 4
	case final == '~' && string(args) == "200":
		d.paste = true
	case final == '~' && string(args) == "201":
		d.paste = false
	case final == 'u' && !d.paste:
		d.key(args)
	case !d.paste:
		d.arrow(final)
	}
	return i + 1
}

// arrow: up and down bring the history back, right takes a suggestion.
func (d *Draft) arrow(final byte) {
	if final >= 'A' && final <= 'C' || final == 'D' && d.n > 0 {
		d.moved = true
	}
}

// key is a key as the kitty protocol writes it: code;modifiers:event.
func (d *Draft) key(args []byte) {
	code, rest, _ := bytes.Cut(args, []byte(";"))
	code, _, _ = bytes.Cut(code, []byte(":"))
	rest, _, _ = bytes.Cut(rest, []byte(";"))
	mods, event, _ := bytes.Cut(rest, []byte(":"))
	if len(code) == 0 || code[0] == '?' || string(event) == "3" {
		return // an answer, or a key let go
	}
	c, m := number(code), max(number(mods)-1, 0)&^(64|128) // the locks
	switch ctrl := m == 4; {
	case c == 13 && m == 0:
		d.clear()
	case c == 13:
		d.moved = true // a line more
	case ctrl && c == 'c':
		d.clear()
	case ctrl && c == 'u':
		if !d.moved {
			d.clear()
		}
	case c == 127 || c == 8:
		d.back()
	case c == 9 && m == 0 || ctrl && (c == 'p' || c == 'n' || c == 'r' || c == 'y'):
		d.moved = true
	case c >= ' ' && c < 57344 && m <= 1: // beyond are the function keys
		d.typed(rune(c))
	}
}

func number(b []byte) int {
	n := 0
	for _, c := range b {
		if c < '0' || c > '9' || n > 1<<21 {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

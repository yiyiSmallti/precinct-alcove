package termmarks

// Scanner goes through a program's output for what changes a Book, whatever
// pieces it comes in.
type Scanner struct {
	start, erase, reset int // how much of each sequence was seen
	payload, esc        bool
}

const (
	commandStart = "\x1b]133;C"
	eraseHistory = "\x1b[3J"
	resetScreen  = "\x1bc"
)

func advance(seq string, at int, ch byte) (int, bool) {
	if ch == seq[at] {
		at++
		if at == len(seq) {
			return 0, true
		}
		return at, false
	}
	if ch == seq[0] {
		return 1, false
	}
	return 0, false
}

// Next scans b up to the end of the first command start in it: n is how much
// of b that is, all of it without one, and started tells there was one. With
// cleared, what was before in the terminal was erased within b[:n].
func (s *Scanner) Next(b []byte) (n int, started, cleared bool) {
	for i, ch := range b {
		if s.payload {
			if ch == 7 || s.esc && ch == '\\' {
				s.payload, s.esc = false, false
				return i + 1, true, cleared
			}
			s.esc = ch == 27
			continue
		}
		var hit bool
		if s.erase, hit = advance(eraseHistory, s.erase, ch); hit {
			cleared = true
		}
		if s.reset, hit = advance(resetScreen, s.reset, ch); hit {
			cleared = true
		}
		if s.start, hit = advance(commandStart, s.start, ch); hit {
			s.payload, s.erase, s.reset = true, 0, 0
		}
	}
	return len(b), false, cleared
}

package shell

import (
	"strings"
	"sync"
	"sync/atomic"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
)

// MyGo doesn't expose the viewport offset. Split the stream at command
// starts so the emulator has rendered the command but none of its output.
// Remember only the rendered line, never keystrokes or the raw OSC payload.
type markedConn struct {
	*progstatus.Conn
	term    atomic.Pointer[vterm.Terminal]
	pending []byte
	err     error
	scan    oscStarts
	capture bool
	mu      sync.Mutex
	lines   []string
}

type oscStarts struct {
	prefix  int
	payload bool
	esc     bool
}

func (s *oscStarts) split(b []byte) (int, bool) {
	const start = "\x1b]133;C"
	for i, ch := range b {
		if s.payload {
			if ch == 7 || s.esc && ch == '\\' {
				*s = oscStarts{}
				return i + 1, true
			}
			s.esc = ch == 27
			continue
		}
		if ch == start[s.prefix] {
			s.prefix++
			if s.prefix == len(start) {
				s.prefix = 0
				s.payload = true
			}
		} else {
			s.prefix = 0
			if ch == 27 {
				s.prefix = 1
			}
		}
	}
	return len(b), false
}

func (m *markedConn) Read(b []byte) (int, error) {
	if m.capture {
		if t := m.term.Load(); t != nil {
			screen := strings.TrimRight(t.Text(), " \r\n\t")
			line := strings.TrimSpace(screen[strings.LastIndexByte(screen, '\n')+1:])
			if line != "" && len(line) <= 2048 {
				m.mu.Lock()
				if len(m.lines) == 512 {
					m.lines = m.lines[1:]
				}
				m.lines = append(m.lines, strings.Clone(line))
				m.mu.Unlock()
			}
		}
		m.capture = false
	}
	var n int
	if len(m.pending) > 0 {
		n = copy(b, m.pending)
		m.pending = m.pending[n:]
	} else {
		n, m.err = m.Conn.Read(b)
	}
	stop, mark := m.scan.split(b[:n])
	if mark {
		m.capture = true
		if stop < n {
			m.pending = append(append([]byte(nil), b[stop:n]...), m.pending...)
		}
	}
	if len(m.pending) > 0 {
		return stop, nil
	}
	return stop, m.err
}

func (m *markedConn) target(offset int) (string, int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := len(m.lines)
	if count == 0 {
		return "", 0, 0
	}
	offset = min(max(1, offset), count)
	line := m.lines[count-offset]
	nth := 1
	for _, later := range m.lines[count-offset+1:] {
		nth += strings.Count(strings.ToLower(later), strings.ToLower(line))
	}
	return line, nth, offset
}

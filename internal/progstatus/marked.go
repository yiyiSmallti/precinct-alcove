package progstatus

import (
	"strings"
	"sync/atomic"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
)

// MarkedConn marks the commands of a program's terminal in Book. MyGo does
// not tell where a sequence came in its screen, so the stream is split at
// command starts (OSC 133;C): the terminal has then drawn the command and
// none of its output.
type MarkedConn struct {
	*Conn
	Book    *termmarks.Book
	term    atomic.Pointer[vterm.Terminal]
	pending []byte
	err     error
	scan    termmarks.Scanner
	capture bool
}

// Attach sets the terminal that shows the Conn.
func (m *MarkedConn) Attach(t *vterm.Terminal) { m.term.Store(t) }

func (m *MarkedConn) Read(b []byte) (int, error) {
	if m.capture {
		if t := m.term.Load(); t != nil {
			screen := strings.TrimRight(t.Text(), " \r\n\t")
			m.Book.Add(screen[strings.LastIndexByte(screen, '\n')+1:], false)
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
	stop, started, cleared := m.scan.Next(b[:n])
	if cleared {
		m.Book.Clear()
	}
	if started {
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

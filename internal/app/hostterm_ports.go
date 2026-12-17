package app

import (
	"os"
	"sync"
	"sync/atomic"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/ports"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
)

// maxHostTermURLs is how many addresses are kept for a terminal.
const maxHostTermURLs = 32

// What numbers the terminals and addresses of this process's host.
var (
	hostPortsEpoch = randomEpoch()
	hostPortsSeq   atomic.Int64
)

// hostTermPorts is what a host terminal tells the port panel: its program's
// process and the addresses it printed, newest last.
type hostTermPorts struct {
	run int64
	pid func() int // nil where the program's process is not known (Windows)

	mu   sync.Mutex
	buf  ports.PtyBuffer
	urls []mesh.TerminalURL
}

// newHostTermPorts reads conn's output, when the program runs on one; call
// it before the terminal starts reading. Without one, watch reads the screen.
func newHostTermPorts(conn *progstatus.Conn) *hostTermPorts {
	p := &hostTermPorts{run: hostPortsSeq.Add(1)}
	if conn != nil {
		p.pid = conn.Pid
		conn.SetOnOutput(p.output)
	}
	return p
}

func (p *hostTermPorts) watch(term *vterm.Terminal) {
	if p.pid == nil {
		go ports.WatchScreen(term.Done(), term.Text, func(found string) { p.output([]byte(found)) })
	}
}

func (p *hostTermPorts) output(chunk []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range ports.ExtractURLCandidates(p.buf.Ingest(string(chunk))) {
		// The origin alone: a path or query may hold a sign-in token.
		origin := u.Scheme + "://" + u.Host
		for i, known := range p.urls {
			if known.URL == origin {
				p.urls = append(p.urls[:i], p.urls[i+1:]...)
				break
			}
		}
		p.urls = append(p.urls, mesh.TerminalURL{Seq: hostPortsSeq.Add(1), URL: origin})
		if over := len(p.urls) - maxHostTermURLs; over > 0 {
			p.urls = append(p.urls[:0], p.urls[over:]...)
		}
	}
}

// TerminalPorts is what the running sessions tell the port panel.
func (h *HostTerminals) TerminalPorts() mesh.TerminalPorts {
	out := mesh.TerminalPorts{Epoch: hostPortsEpoch, HostPID: os.Getpid(), Terminals: []mesh.TerminalPortInfo{}}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range h.sessions {
		if t.ports == nil || t.exiting || t.exited {
			continue
		}
		info := mesh.TerminalPortInfo{WorkspaceID: t.ws, SessionID: t.id, Run: t.ports.run}
		if t.ports.pid != nil {
			info.PID = t.ports.pid()
		}
		t.ports.mu.Lock()
		info.URLs = append(info.URLs, t.ports.urls...)
		t.ports.mu.Unlock()
		out.Terminals = append(out.Terminals, info)
	}
	return out
}

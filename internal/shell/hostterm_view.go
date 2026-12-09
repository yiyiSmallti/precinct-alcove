package shell

import (
	"context"
	"io"
	"sync"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// The screen of a terminal session the resident host runs, in a window
// attached to it (ADR 0017 第 2 期): a terminal here shows the host's mirror
// frames (remote.terminal.watch, then remote.terminal.frame) and sends what
// is typed to the host (remote.terminal.input). The program and its
// terminal stay in the host.

// hostScreen is one session's view of the host's screen.
type hostScreen struct {
	term  *vterm.Terminal
	conn  *frameConn
	watch uint64
	cols  int
	rows  int
	err   string
}

// frameConn is the view terminal's Conn: frames from the host come out of
// Read, keys typed go to the host.
type frameConn struct {
	mu     sync.Mutex
	frames chan []byte
	rest   []byte
	send   func([]byte)
	closed chan struct{}
	once   sync.Once
}

func (c *frameConn) feed(b []byte) {
	select {
	case c.frames <- b:
	case <-c.closed:
	}
}

func (c *frameConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.rest) > 0 {
		n := copy(p, c.rest)
		c.rest = c.rest[n:]
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()
	select {
	case b := <-c.frames:
		n := copy(p, b)
		c.mu.Lock()
		c.rest = append(c.rest, b[n:]...)
		c.mu.Unlock()
		return n, nil
	case <-c.closed:
		return 0, io.EOF
	}
}

func (c *frameConn) Write(p []byte) (int, error) {
	c.send(append([]byte(nil), p...))
	return len(p), nil
}

func (c *frameConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

// showsHost reports whether the window shows this computer's resident
// host. The caller holds s.mu.
func (s *Shell) showsHost() bool {
	return s.hostID != "" && s.remote.activeID == s.hostID
}

// hostScreenFor is the host session's screen, watched from the first time
// it is shown. The caller holds s.mu.
func (s *Shell) hostScreenFor(v *wsView, tk *taskView) *hostScreen {
	if tk.hostScreen != nil {
		return tk.hostScreen
	}
	wsID, sid, hostID := v.ws.ID, tk.meta.ID, s.hostID
	conn := &frameConn{frames: make(chan []byte, 256), closed: make(chan struct{})}
	conn.send = func(b []byte) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if rc, err := s.App.Mesh.Connect(ctx, hostID); err == nil {
				rc.Call(ctx, mesh.MethodTerminalInput, mesh.TerminalInputRequest{WorkspaceID: wsID, SessionID: sid, Data: b}, nil)
			}
		}()
	}
	hs := &hostScreen{conn: conn}
	term, err := vterm.New(vterm.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		hs.err = err.Error()
	}
	hs.term = term
	tk.hostScreen = hs
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rc, err := s.App.Mesh.Connect(ctx, hostID)
		var resp mesh.TerminalWatchResponse
		if err == nil {
			err = rc.Call(ctx, mesh.MethodTerminalWatch, mesh.TerminalWatchRequest{WorkspaceID: wsID, SessionID: sid, Watch: true}, &resp)
		}
		s.post(func() {
			if err != nil {
				hs.err = describe(err)
				return
			}
			hs.watch = resp.Watch
			s.hostFrame(hs, resp.Cols, resp.Rows, resp.Data)
		})
	}()
	return hs
}

// hostFrame shows one frame of the host's screen (UI thread).
func (s *Shell) hostFrame(hs *hostScreen, cols, rows int, data []byte) {
	if hs.term == nil {
		return
	}
	if cols > 0 && rows > 0 && (cols != hs.cols || rows != hs.rows) {
		hs.cols, hs.rows = cols, rows
		hs.term.Resize(cols, rows)
	}
	if len(data) > 0 {
		go hs.conn.feed(data)
	}
}

// hostTerminalView is a host session's screen in place of its conversation.
func (s *Shell) hostTerminalView(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	hs := s.hostScreenFor(v, tk)
	titleBar(c, pal, func() {
		ui.Text(c, tk.meta.Title).FontSize(14).Bold().SingleLine().MinWidth(0)
	}, func() {
		ui.Text(c, "在常驻宿主上运行").FontSize(12).TextColor(pal.subtle)
	}, func() {})
	if hs.err != "" {
		ui.Text(c, "看不到宿主上的终端："+hs.err).FontSize(12.5).TextColor(c.Theme().Danger).Padding(12, 16)
		return
	}
	if hs.term == nil {
		return
	}
	ui.Column(c).Key("hostterm:"+tk.meta.ID).Grow(1).MinHeight(0).Padding(6, 8).Children(func() {
		vterm.View(c, hs.term).Fill().AutoFocus()
	})
}

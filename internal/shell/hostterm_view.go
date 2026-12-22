package shell

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The screen of a terminal session the resident host runs, in a window
// attached to it (ADR 0017 第 2 期): a terminal here shows the host's mirror
// frames (remote.terminal.watch, then remote.terminal.frame) and sends what
// is typed to the host (remote.terminal.input). The program and its
// terminal stay in the host.

// hostScreen is one session's view of the host's screen.
type hostScreen struct {
	wsID, sid string
	term      *vterm.Terminal
	conn      *frameConn
	watch     uint64
	cols      int
	rows      int
	err       string
	client    *mesh.RemoteClient // the connection the watch is on
	marks     termmarks.Set      // the commands the host's shell ran
	closed    bool               // discarded: a watch answered after is cancelled
	// early holds frames of a watch whose answer has not come yet: the host
	// streams before it answers, and frames build on each other.
	early map[uint64][]mesh.TerminalFramePush
}

// close ends the screen: its terminal and Conn (their goroutines end), and
// the host's watch, told so on the connection it was made on.
func (hs *hostScreen) close() {
	hs.closed = true
	hs.conn.Close()
	if hs.term != nil {
		hs.term.Close()
	}
	if rc, gen := hs.client, hs.watch; rc != nil && gen != 0 {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rc.Call(ctx, mesh.MethodTerminalWatch, mesh.TerminalWatchRequest{WorkspaceID: hs.wsID, SessionID: hs.sid, Watch: false, Gen: gen}, nil)
		}()
	}
}

// closeHostScreens closes the host screens of views being discarded.
func closeHostScreens(views map[string]*wsView) {
	for _, v := range views {
		for _, tk := range v.tasks {
			if tk.hostScreen != nil {
				tk.hostScreen.close()
				tk.hostScreen = nil
			}
		}
	}
}

// hostFramePush shows a pushed frame of watch p.Watch, or keeps it until
// that watch is the one shown (UI thread).
func (s *Shell) hostFramePush(hs *hostScreen, p mesh.TerminalFramePush) {
	switch {
	case p.Watch == 0 || p.Watch == hs.watch:
		hs.mark(p.Commands)
		s.hostFrame(hs, p.Cols, p.Rows, p.Data)
	case p.Watch > hs.watch:
		if hs.early == nil {
			hs.early = map[uint64][]mesh.TerminalFramePush{}
		}
		hs.early[p.Watch] = append(hs.early[p.Watch], p)
	}
}

// frameConn is the view terminal's Conn: frames from the host come out of
// Read, keys typed go to the host.
type frameConn struct {
	mu     sync.Mutex
	out    []byte        // frames received, in order, not read yet
	more   chan struct{} // signalled when out grows
	keys   chan []byte   // typed keys, sent to the host in order by one goroutine
	send   func([]byte)
	closed chan struct{}
	once   sync.Once
}

func newFrameConn(send func([]byte)) *frameConn {
	c := &frameConn{more: make(chan struct{}, 1), keys: make(chan []byte, 1024), send: send, closed: make(chan struct{})}
	go func() {
		for {
			select {
			case b := <-c.keys:
				c.send(b) // one at a time: keys reach the host as typed
			case <-c.closed:
				return
			}
		}
	}()
	return c
}

// feed queues a frame after those before it (UI thread, never blocks).
func (c *frameConn) feed(b []byte) {
	c.mu.Lock()
	c.out = append(c.out, b...)
	c.mu.Unlock()
	select {
	case c.more <- struct{}{}:
	default:
	}
}

func (c *frameConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.out) > 0 {
			n := copy(p, c.out)
			c.out = c.out[n:]
			c.mu.Unlock()
			return n, nil
		}
		c.mu.Unlock()
		select {
		case <-c.more:
		case <-c.closed:
			return 0, io.EOF
		}
	}
}

func (c *frameConn) Write(p []byte) (int, error) {
	select {
	case c.keys <- append([]byte(nil), p...):
	case <-c.closed:
		return 0, io.EOF
	}
	return len(p), nil
}

func (c *frameConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

// resumeHostTerminal opens again a session the resident host ran: claude
// and codex go on with their agent session (UI thread).
func (s *Shell) resumeHostTerminal(v *wsView, tk *taskView) {
	if !s.canControlDesktop() {
		return
	}
	wsID, sid, hostID := v.ws.ID, tk.meta.ID, s.remote.activeID
	if tk.hostScreen != nil {
		tk.hostScreen.close()
		tk.hostScreen = nil
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rc, err := s.App.Mesh.Connect(ctx, hostID)
		if err == nil {
			err = rc.Call(ctx, mesh.MethodTerminalResume, mesh.TerminalInputRequest{WorkspaceID: wsID, SessionID: sid}, nil)
		}
		s.post(func() {
			if s.remote.activeID != hostID || s.views[wsID] != v {
				return
			}
			if err != nil {
				if vv := s.views[wsID]; vv != nil {
					vv.err = tx("在宿主上继续终端会话失败：") + describe(err)
				}
				return
			}
			// The screen of the program just started, not of the one that ended.
			if vv := s.views[wsID]; vv != nil {
				if tk := vv.tasks[sid]; tk != nil && tk.hostScreen != nil {
					tk.hostScreen.close()
					tk.hostScreen = nil
				}
			}
			s.refreshActiveRemote()
		})
	}()
}

// showsHost reports whether the window shows this computer's resident
// host. The caller holds s.mu.
func (s *Shell) showsHost() bool {
	return s.hostID != "" && s.remote.activeID == s.hostID
}

// hostScreenFor is the host session's screen, watched from the first time
// it is shown. The caller holds s.mu.
func (s *Shell) hostScreenFor(v *wsView, tk *taskView) *hostScreen {
	if hs := tk.hostScreen; hs != nil {
		// A new connection to the host (it or the window reconnected):
		// the old watch ended with the old one; watch again.
		if hs.client != s.remote.activeClient && hs.term != nil {
			s.watchHost(v, tk, hs)
		}
		return hs
	}
	wsID, sid, rc := v.ws.ID, tk.meta.ID, s.remote.activeClient
	control := s.canControlDesktop()
	conn := newFrameConn(func(b []byte) {
		if !control || !clientAlive(rc) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := rc.Call(ctx, mesh.MethodTerminalInput, mesh.TerminalInputRequest{WorkspaceID: wsID, SessionID: sid, Data: b}, nil); err != nil {
			s.post(func() {
				if s.remote.activeClient == rc {
					s.notice = tx("终端输入失败：") + describe(err)
				}
			})
		}
	})
	hs := &hostScreen{conn: conn, wsID: wsID, sid: sid}
	opts := vterm.Options{Conn: conn, ResizeByConn: true}
	started := s.configureTerminal(&opts)
	opts.OpenLink = func(link string) bool { return s.terminalLink(v, tk, hs.term, link) }
	opts.OnClear = func(vterm.Clear) bool {
		if control {
			s.clearHostTerminal(tk, hs)
		}
		return true // the host clears its terminal; its frames show that
	}
	term, err := vterm.New(opts)
	if err != nil {
		hs.err = tx(err.Error())
	}
	started(term)
	hs.term = term
	tk.hostScreen = hs
	s.watchHost(v, tk, hs)
	return hs
}

// watchHost asks the host for the session's screen on the current
// connection. The caller holds s.mu.
func (s *Shell) watchHost(v *wsView, tk *taskView, hs *hostScreen) {
	wsID, sid, rc := v.ws.ID, tk.meta.ID, s.remote.activeClient
	hs.client = rc
	if rc == nil {
		hs.err = tx("正在重新连接")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var resp mesh.TerminalWatchResponse
		err := rc.Call(ctx, mesh.MethodTerminalWatch, mesh.TerminalWatchRequest{WorkspaceID: wsID, SessionID: sid, Watch: true}, &resp)
		s.post(func() {
			if err != nil {
				hs.err = describe(err)
				return
			}
			// Discarded while its watch was asked for: cancel that watch.
			if hs.closed {
				gen := resp.Watch
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					rc.Call(ctx, mesh.MethodTerminalWatch, mesh.TerminalWatchRequest{WorkspaceID: wsID, SessionID: sid, Watch: false, Gen: gen}, nil)
				}()
				return
			}
			hs.watch, hs.err, hs.marks = resp.Watch, "", termmarks.Set{}
			hs.mark(resp.Commands)
			s.hostFrame(hs, resp.Cols, resp.Rows, resp.Data)
			for _, p := range hs.early[resp.Watch] {
				hs.mark(p.Commands)
				s.hostFrame(hs, p.Cols, p.Rows, p.Data)
			}
			for w := range hs.early {
				if w <= resp.Watch {
					delete(hs.early, w)
				}
			}
		})
	}()
}

// mark takes the host's command marks, nil when they stayed as they were
// (UI thread).
func (hs *hostScreen) mark(set *termmarks.Set) {
	if set != nil {
		hs.marks = *set
	}
}

// clearHostTerminal has the host clear the session's terminal. Clearing only
// the mirror here would bring everything back with the next watch. The caller
// holds s.mu.
func (s *Shell) clearHostTerminal(tk *taskView, hs *hostScreen) {
	rc := hs.client
	if !clientAlive(rc) {
		s.notice = tx("清空终端失败：连接已断开")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := rc.Call(ctx, mesh.MethodTerminalInput, mesh.TerminalInputRequest{WorkspaceID: hs.wsID, SessionID: hs.sid, Clear: true}, nil)
		s.post(func() {
			if err != nil {
				s.notice = tx("清空终端失败：") + describe(err)
				return
			}
			tk.termTools.cleared(hs.term)
		})
	}()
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
		hs.conn.feed(data)
	}
}

// hostTerminalView is a host session's screen in place of its conversation.
func (s *Shell) hostTerminalView(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	hs := s.hostScreenFor(v, tk)
	meta := tk.meta.Terminal
	mark := func() { headIcon(c, icTerminal) }
	if meta != nil && meta.Program != termsess.Shell {
		mark = func() { s.agentFace(c, meta.Program, headFace) }
	}
	sub := s.wsName(v.ws) + " · " + s.remote.activeName
	if meta != nil && meta.Program != "" && meta.Program != termsess.Shell {
		sub = s.wsName(v.ws) + " · " + termsess.Title(meta.Program) + tx(" · 终端会话")
	}
	sw := s.sheetW(c)
	wideActions := sw >= 860
	narrowHeader := sw < 680
	pageHeader(c, pal, head{mark: mark, title: tk.meta.Title, status: func() {
		if sw >= 760 {
			headMeta(c, pal, sub)
		}
		if n := s.prLink(v, tk); n > 0 && sw >= 860 {
			tag(c, pal, fmt.Sprintf("PR #%d", n))
		}
	}, actions: func() {
		if meta != nil && termsess.Rich(meta.Program) {
			termViewSwitch(c, pal, true, narrowHeader, func(toTerminal bool) {
				if !toTerminal {
					tk.hostScreenOn = false
				}
			})
		}
		s.newAgentChatButton(c, v, tk)
		if wideActions {
			s.switchAgentButton(c, pal, v, tk)
		}
		if meta != nil && meta.Exited && s.canControlDesktop() && button(c, btnSecondary, tx("继续")).Clicked() {
			s.resumeHostTerminal(v, tk)
		}
		s.sideToggleButton(c, pal, v)
		more := iconButton(c, pal, icMore, tx("更多"), false)
		more.PopoverMenuButton(func(mn *ui.Menu) {
			s.switchMenu(mn, v, tk)
		})
	}})
	s.sideColumn(c, pal, v, tk, func() {
		switch {
		case s.terminalInSide(v, tk):
			s.terminalOverview(c, pal, v, tk)
		case hs.err != "":
			ui.Text(c, tx("看不到宿主上的终端：")+hs.err).FontSize(12.5).TextColor(c.Theme().Danger).Padding(12, 16)
		case hs.term != nil:
			ui.Column(c).Key("hostterm:"+tk.meta.ID).Grow(1).MinHeight(0).Padding(4, 8).Children(func() {
				s.terminalGrid(c, pal, v, tk, hs.term, meta != nil && !meta.Exited && s.canControlDesktop(), true)
			})
		}
	})
}

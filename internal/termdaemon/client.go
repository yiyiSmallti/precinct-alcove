package termdaemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

const Flag = "--terminal-daemon"
const timeout = 5 * time.Second

type Manager struct {
	Data, Version string
	mu            sync.Mutex
}

type client struct {
	net.Conn
	rpc *jsonrpc.Conn
}

func (m *Manager) connect() (*client, error) {
	var ep endpoint
	if err := fsutil.ReadJSON(endpointPath(m.Data), &ep); err != nil {
		return nil, err
	}
	if ep.Socket == "" || ep.Token == "" {
		return nil, os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	nc, err := dial(ctx, ep.Socket)
	if err != nil {
		return nil, err
	}
	c := &client{nc, jsonrpc.New(nc, nc, nil)}
	go c.rpc.Serve(context.Background())
	err = c.rpc.Call(ctx, "host.hello", hostipc.Hello{Protocol: protocol + "/" + major, Token: ep.Token, PID: os.Getpid()}, nil)
	if err != nil {
		nc.Close()
		return nil, err
	}
	return c, nil
}

func (c *client) call(method string, in, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return c.rpc.Call(ctx, method, in, out)
}

func (m *Manager) Status() (Status, error) {
	var st Status
	c, err := m.connect()
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	defer c.Close()
	err = c.call("status", nil, &st)
	return st, err
}

// Only spawn when absent. A protocol rejection is an occupied endpoint,
// never permission to tear down an owner or relaunch its programs.
func (m *Manager) Ensure() (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.Status()
	var rpcErr *jsonrpc.Error
	if st.PID != 0 || errors.As(err, &rpcErr) {
		return st, err
	}
	exe, err := os.Executable()
	if err != nil {
		return st, err
	}
	cmd := exec.Command(exe, Flag, m.Data, m.Version)
	if err = detach(cmd); err != nil {
		return st, err
	}
	if err = cmd.Start(); err != nil {
		return st, err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case e := <-ended:
			if st, err = m.Status(); st.PID != 0 {
				return st, err
			}
			return st, fmt.Errorf("守护进程提前退出（%v）", e)
		case <-time.After(40 * time.Millisecond):
			if st, err = m.Status(); st.PID != 0 {
				return st, err
			}
		}
	}
	return st, errors.New("等待终端守护进程启动超时")
}

func (m *Manager) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.connect()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	err = c.call("shutdown", nil, nil)
	c.Close()
	if err != nil {
		return err
	}
	for range 100 {
		if _, err := os.Stat(endpointPath(m.Data)); os.IsNotExist(err) {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("等待终端守护进程退出超时")
}

// Link is a MyGo Conn. Detach before closing the terminal to keep it
// alive. An explicit Close otherwise signals the PTY and Exited waits for
// the actual process, so handover cannot start a second writer.
type Link struct {
	*client
	Info Info
	done chan struct{}
	code atomic.Int64
	end  sync.Once
}

func (m *Manager) Open(ws string, l termsess.Launch, attach bool) (*Link, error) {
	c, err := m.connect()
	if err != nil {
		return nil, err
	}
	link := &Link{client: c, done: make(chan struct{})}
	link.code.Store(-1)
	if err = c.call("open", openRequest{ws, l, attach}, &link.Info); err != nil {
		c.Close()
		return nil, err
	}
	return link, nil
}

func (l *Link) Exited() <-chan struct{} { return l.done }
func (l *Link) ExitCode() int           { return int(l.code.Load()) }

func (l *Link) Detach() { l.end.Do(func() { l.client.Close() }) }
func (l *Link) Close() error {
	go l.End()
	return nil
}
func (l *Link) End() {
	l.end.Do(func() {
		var code int
		if err := l.call("end", nil, &code); err == nil {
			l.code.Store(int64(code))
		}
		l.client.Close()
	})
}

func (l *Link) notify(method string, p any) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return l.rpc.Notify(ctx, method, p)
}
func (l *Link) Write(p []byte) (int, error) {
	if err := l.notify("input", p); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (l *Link) ResizePixels(cols, rows, w, h int) error {
	return l.notify("size", size{cols, rows, w, h})
}
func (l *Link) UseTheme(theme *vterm.Theme) error { return l.notify("theme", theme) }
func (l *Link) Clear(vterm.Clear) bool            { go l.notify("clear", nil); return true }

// Feed a whole ordered sequence, resizing at its frame boundary. The
// terminal reader receives EOF only after the last frame was consumed.
func (l *Link) Read([]byte) (int, error) { <-l.done; return 0, io.EOF }
func (l *Link) Follow(t *vterm.Terminal, opts vterm.Options, report func(progstatus.Report)) {
	defer close(l.done)
	defer l.client.Close()
	for {
		var f frame
		if err := l.rpc.Call(context.Background(), "next", nil, &f); err != nil {
			return
		}
		if f.Cols > 0 && f.Rows > 0 {
			t.Resize(f.Cols, f.Rows)
		}
		if len(f.Data) > 0 {
			t.Feed(f.Data)
		}
		if f.Bell && opts.OnBell != nil {
			opts.OnBell()
		}
		if f.Notice != [2]string{} && opts.OnNotify != nil {
			opts.OnNotify(f.Notice[0], f.Notice[1])
		}
		if f.Report != nil && report != nil {
			report(*f.Report)
		}
		if f.Exited && !f.More {
			l.code.Store(int64(f.Code))
			return
		}
	}
}

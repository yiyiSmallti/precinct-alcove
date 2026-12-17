package termdaemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

const Flag = "--terminal-daemon"
const TaskFlag = "--task-daemon"
const timeout = 5 * time.Second

type Manager struct {
	Data, Version string
	Tasks         bool
	mu            sync.Mutex
}

type client struct {
	net.Conn
	rpc *jsonrpc.Conn
}

func (m *Manager) connect() (*client, error) {
	return m.connectHandler(nil)
}

func (m *Manager) connectHandler(handler jsonrpc.Handler) (*client, error) {
	var ep endpoint
	b, err := os.ReadFile(endpointPath(m.Data))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &ep); err != nil {
		return nil, err
	}
	if ep.Socket == "" || ep.Token == "" {
		return nil, errors.New("守护进程连接信息不完整")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	nc, err := dial(ctx, ep.Socket)
	if endpointGone(err) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	c := &client{nc, jsonrpc.New(nc, nc, handler)}
	// What the peer asked ends with the connection it asked on.
	served, gone := context.WithCancel(context.Background())
	go func() { c.rpc.Serve(served); gone() }()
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
	if st.PID != 0 || err != nil {
		return st, err
	}
	exe, err := os.Executable()
	if err != nil {
		return st, err
	}
	flag := Flag
	if m.Tasks {
		flag = TaskFlag
	}
	cmd := exec.Command(exe, flag, m.Data, m.Version)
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
	if m.Tasks {
		// Allow the runtime's graceful shutdown interval and tree cleanup.
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err = c.rpc.Call(ctx, "shutdown", nil, nil)
	} else {
		err = c.call("shutdown", nil, nil)
	}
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
	// Marks, set before Follow, takes the commands the program's shell ran.
	Marks *termmarks.Book
	// Output, set before Follow, sees the program's output as frames come.
	Output  func([]byte)
	done    chan struct{}
	code    atomic.Int64
	end     sync.Once
	gone    chan struct{}
	receipt sync.Once
	pid     atomic.Int64
	known   sync.Once
	started chan struct{}
}

func (m *Manager) Open(ws string, l termsess.Launch, attach bool) (*Link, error) {
	return m.OpenWithOrigin(ws, l, attach, nil)
}

func (m *Manager) OpenWithOrigin(ws string, l termsess.Launch, attach bool, origin *Origin) (*Link, error) {
	return m.open(openRequest{Workspace: ws, Launch: l, Attach: attach, Origin: origin})
}

// OpenProgram starts l's program as p says it runs.
func (m *Manager) OpenProgram(ws string, l termsess.Launch, p Program, origin *Origin) (*Link, error) {
	return m.open(openRequest{Workspace: ws, Launch: l, Program: p, Origin: origin})
}

func (m *Manager) open(r openRequest) (*Link, error) {
	c, err := m.connect()
	if err != nil {
		return nil, err
	}
	link := &Link{client: c, done: make(chan struct{}), gone: make(chan struct{}), started: make(chan struct{})}
	link.code.Store(-1)
	if err = c.call("open", r, &link.Info); err != nil {
		c.Close()
		return nil, err
	}
	return link, nil
}

func (l *Link) Exited() <-chan struct{} { return l.gone }
func (l *Link) ExitCode() int           { return int(l.code.Load()) }

// Started is closed once the program's process is known, or will not be: the
// link ended first, as it does with an owner that does not tell it.
func (l *Link) Started() <-chan struct{} { return l.started }

// Pid is the program's process id, 0 while it is not known.
func (l *Link) Pid() int { return int(l.pid.Load()) }

func (l *Link) tellPID(pid int) {
	l.known.Do(func() { l.pid.Store(int64(pid)); close(l.started) })
}

// A broken mirror is not proof that the PTY exited.
func (l *Link) ConfirmedExit() bool {
	select {
	case <-l.gone:
		return true
	default:
		return false
	}
}
func (l *Link) confirm(code int) {
	l.receipt.Do(func() { l.code.Store(int64(code)); close(l.gone) })
}

func (l *Link) Detach() { l.end.Do(func() { l.client.Close() }) }
func (l *Link) Close() error {
	go l.End()
	return nil
}
func (l *Link) End() {
	l.end.Do(func() {
		var code int
		if err := l.call("end", nil, &code); err == nil {
			l.confirm(code)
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
	defer l.tellPID(0)
	dir := ""
	for {
		var f frame
		if err := l.rpc.Call(context.Background(), "next", nil, &f); err != nil {
			return
		}
		if f.Cols > 0 && f.Rows > 0 {
			t.Resize(f.Cols, f.Rows)
		}
		if len(f.Data) > 0 {
			if l.Output != nil {
				l.Output(f.Data)
			}
			t.Feed(f.Data)
		}
		if f.Dir != "" {
			dir = f.Dir
		}
		// Frames carry no working directory, and one that starts the
		// terminal over drops it.
		if dir != "" && t.Dir() != dir {
			t.Feed(dirReport(dir))
		}
		if f.Marks != nil {
			l.Marks.Replace(*f.Marks)
		}
		if f.PID > 0 {
			l.tellPID(f.PID)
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
			l.confirm(f.Code)
			return
		}
	}
}

// dirReport is the OSC 7 by which a shell reports dir.
func dirReport(dir string) []byte {
	if !strings.HasPrefix(dir, "/") {
		return []byte("\x1b]7;" + dir + "\x1b\\") // a Windows path, reported as it is
	}
	return []byte("\x1b]7;" + (&url.URL{Scheme: "file", Path: dir}).String() + "\x1b\\")
}

// TaskConnection uses the same private transport and authentication as
// terminals, but a separate owner so restarting a PTY cannot kill a task.
func (m *Manager) TaskConnection(start bool, h jsonrpc.Handler) (io.Closer, *jsonrpc.Conn, error) {
	if start {
		if _, err := m.Ensure(); err != nil {
			return nil, nil, err
		}
	}
	c, err := m.connectHandler(h)
	if err != nil {
		return nil, nil, err
	}
	return c, c.rpc, nil
}

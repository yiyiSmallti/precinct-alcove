package progstatus

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termimage"
	"github.com/yiyiSmallti/precinct-alcove/internal/pty"
)

// Supported reports whether Conn runs programs here: macOS and Linux. On
// Windows terminal sessions keep MyGo's own pseudo-console.
const Supported = runtime.GOOS == "darwin" || runtime.GOOS == "linux"

// Conn runs a program in a pseudo-terminal for a MyGo terminal, as its
// Options.Conn, reading the program's OSC 7501 on the way: reports go to
// OnReport, support queries are answered. Like MyGo's own, the program
// starts once the view gives the screen's size, or after half a second at
// 80×24.
type Conn struct {
	launch   pty.Options
	onReport func(Report)
	onOutput func([]byte)

	once    sync.Once
	started chan struct{}
	timer   *time.Timer
	mu      sync.Mutex
	p       *pty.PTY
	err     error
	closed  bool
	scan    Scanner
	code    atomic.Int64

	// images turns iTerm2's and Sixel's images in the output into the
	// terminal's own (termimage); out is what it gave that Read has yet to
	// return, buf what Read reads into, readErr the end of the output.
	images  termimage.Filter
	out     []byte
	buf     []byte
	readErr error
}

// NewConn prepares command (the user's login shell when empty) in dir with
// env added to Alcove's; onReport gets each status report, on the reading
// goroutine.
func NewConn(command []string, dir string, env []string, onReport func(Report)) (*Conn, error) {
	path, args, err := program(command)
	if err != nil {
		return nil, err
	}
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	c := &Conn{launch: pty.Options{Path: path, Args: args, Dir: dir, Env: environment(env)}, onReport: onReport, started: make(chan struct{})}
	c.mu.Lock() // the timer's own start reads c.timer
	defer c.mu.Unlock()
	c.timer = time.AfterFunc(500*time.Millisecond, func() { c.start(80, 24, 0, 0) })
	return c, nil
}

func (c *Conn) start(cols, rows, w, h int) {
	c.once.Do(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		defer close(c.started)
		c.timer.Stop()
		if c.closed {
			c.err = io.EOF
			return
		}
		o := c.launch
		o.Cols, o.Rows, o.Width, o.Height = cols, rows, w, h
		c.p, c.err = pty.Start(o)
		if c.err != nil {
			c.code.Store(-1)
		}
	})
}

// ResizePixels is the size the view fits: the first one starts the
// program at it.
func (c *Conn) ResizePixels(cols, rows, cellW, cellH int) error {
	c.images.SetSize(cols, rows, cellW, cellH)
	c.start(cols, rows, cols*cellW, rows*cellH)
	<-c.started
	if c.err != nil {
		return c.err
	}
	return c.p.Resize(cols, rows, cols*cellW, rows*cellH)
}

// Read is the program's output, with images in the forms the terminal
// shows (termimage.Filter).
func (c *Conn) Read(b []byte) (int, error) {
	<-c.started
	if c.err != nil {
		return 0, c.err
	}
	for len(c.out) == 0 {
		if c.readErr != nil {
			return 0, c.readErr
		}
		if c.buf == nil {
			c.buf = make([]byte, 64<<10)
		}
		n, err := c.read(c.buf)
		if n > 0 {
			out, answers := c.images.Translate(c.buf[:n])
			c.out = out
			if len(answers) > 0 {
				c.p.Write(answers)
			}
		}
		c.readErr = err
	}
	n := copy(b, c.out)
	if c.out = c.out[n:]; len(c.out) == 0 {
		c.out = nil
	}
	return n, nil
}

// read is the program's output as it wrote it, its status reports read.
func (c *Conn) read(b []byte) (int, error) {
	n, err := c.p.Read(b)
	if n > 0 {
		c.mu.Lock()
		onOutput := c.onOutput
		c.mu.Unlock()
		if onOutput != nil {
			chunk := append([]byte(nil), b[:n]...)
			onOutput(chunk)
		}
		for _, ev := range c.scan.Scan(b[:n]) {
			switch {
			case ev.Query:
				c.p.Write(ev.Answer)
			case ev.Report != nil && c.onReport != nil:
				c.onReport(*ev.Report)
			}
		}
	}
	if errors.Is(err, io.EOF) {
		// The exit code is known once the program exited, which it does
		// as its terminal closes.
		select {
		case <-c.p.Exited():
			code, _ := c.p.Wait()
			c.code.Store(int64(code))
		case <-time.After(time.Second):
		}
	}
	return n, err
}

// SetOnOutput calls fn with a copy of each chunk the program writes, on the
// reading goroutine.
func (c *Conn) SetOnOutput(fn func([]byte)) {
	c.mu.Lock()
	c.onOutput = fn
	c.mu.Unlock()
}

// Started is closed once the program started, or was kept from starting.
func (c *Conn) Started() <-chan struct{} { return c.started }

// Pid is the program's process id, 0 before it started.
func (c *Conn) Pid() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.p == nil {
		return 0
	}
	return c.p.Pid()
}

// Write types into the program, and the terminal's answers to its
// queries, which say what images it takes (termimage.Filter.Reply).
func (c *Conn) Write(b []byte) (int, error) {
	<-c.started
	if c.err != nil {
		return 0, c.err
	}
	if _, err := c.p.Write(c.images.Reply(b)); err != nil {
		return 0, err
	}
	return len(b), nil
}

// killAfter is how long a hung-up program has to exit before it is killed.
const killAfter = 2 * time.Second

// Close hangs up the program (SIGHUP), or keeps it from starting. A
// program that ignores the hang-up is killed, with its process group,
// after a moment, as MyGo's terminal does with the programs it starts.
func (c *Conn) Close() error {
	c.mu.Lock()
	c.closed = true
	p := c.p
	c.mu.Unlock()
	c.start(0, 0, 0, 0) // releases readers of a program that never started
	if p == nil {
		return nil
	}
	err := p.Close()
	go func() {
		select {
		case <-p.Exited():
		case <-time.After(killAfter):
			p.Kill()
		}
	}()
	return err
}

// Exited is closed once the program exited, or at once when it never
// started. Its output ending (Read's EOF) does not say so: a program that
// ignores the hang-up outlives its terminal.
func (c *Conn) Exited() <-chan struct{} {
	<-c.started
	c.mu.Lock()
	p := c.p
	c.mu.Unlock()
	if p == nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	return p.Exited()
}

// ExitCode is the program's exit code once it exited: 128 plus the signal
// for one a signal ended, -1 for one that did not start. Read once the
// process exited (Exited), it is that exit's, however late it came after
// the terminal's end.
func (c *Conn) ExitCode() int {
	c.mu.Lock()
	p := c.p
	c.mu.Unlock()
	if p != nil {
		select {
		case <-p.Exited():
			code, _ := p.Wait()
			c.code.Store(int64(code))
		default:
		}
	}
	return int(c.code.Load())
}

// program returns the program to run and its arguments, with args[0] its
// name: the user's shell as a login shell ("-zsh") when cmd is empty, as
// MyGo's terminal does.
func program(cmd []string) (string, []string, error) {
	if len(cmd) > 0 {
		path, err := exec.LookPath(cmd[0])
		return path, cmd, err
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		}
	}
	return shell, []string{"-" + filepath.Base(shell)}, nil
}

// environment is this process's environment with the terminal's variables
// and extra, as MyGo's terminal sets them.
func environment(extra []string) []string {
	env := os.Environ()
	set := func(kv string) {
		k, _, _ := strings.Cut(kv, "=")
		for i, e := range env {
			if strings.HasPrefix(e, k+"=") {
				env[i] = kv
				return
			}
		}
		env = append(env, kv)
	}
	set("TERM=xterm-256color")
	set("COLORTERM=truecolor")
	if os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		set("LANG=en_US.UTF-8")
	}
	for _, kv := range extra {
		set(kv)
	}
	return env
}

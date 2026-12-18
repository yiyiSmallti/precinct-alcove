// Package termdaemon keeps local PTYs and their emulators outside the window
// process. Each authenticated connection owns at most one mirror, never a PTY.
package termdaemon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termimage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Wire versions are independent of desktop releases. Keep /1 additive so
// an upgrade can adopt an existing owner without replacing its process.
const protocol = "alcove-terminal"
const major = "1"

type endpoint struct{ Socket, Token string }

func endpointPath(data string) string { return filepath.Join(data, "terminal-daemon", "endpoint.json") }

type Status struct {
	PID      int
	Version  string
	Sessions map[string]Info
}

// Origin is the boundary before the program was started, not the
// transcript length when a new viewer connects. Nil on older owners.
type Origin struct {
	Transcript string
	Until      int64
	Base       string
}

type Info struct {
	Origin             *Origin
	Workspace, Program string
	Started, Ended     time.Time
	Exited             bool
	Code               int
}

// Program is how the window has a launch run: the user's shell and its
// integration, and the scrollback to keep. An owner that does not know it,
// or is not given it, runs the launch as it is.
type Program struct {
	Command, Env []string
	Scrollback   int
}

type openRequest struct {
	Workspace string
	Launch    termsess.Launch
	Program   Program
	Attach    bool
	Origin    *Origin
}

type size struct{ Cols, Rows, W, H int }
type frame struct {
	Cols, Rows int
	Data       []byte
	More       bool
	Report     *progstatus.Report
	Bell       bool
	Notice     [2]string
	Dir        string         // the shell's working directory, when it changed
	Marks      *termmarks.Set // the commands it ran, when they changed
	PID        int            // the program's process, once it started
	Exited     bool
	Code       int
}

type daemon struct {
	tasks         TaskOwner
	data, version string
	mu            sync.Mutex
	sessions      map[string]*session
	views         map[*hostipc.Attachment]*view
	stopping      bool
	shutdown      chan struct{}
}

type session struct {
	id      string
	info    Info // under daemon.mu
	term    *vterm.Terminal
	process *progstatus.Conn
	marks   termmarks.Book
	done    chan struct{}
	// Serialize size changes with the corresponding frame header.
	screen sync.Mutex
	events sync.Mutex
	report *progstatus.Report
	bell   bool
	notice [2]string
}

type view struct {
	s      *session
	mirror *vterm.Mirror
	mu     sync.Mutex
	rest   []byte
	dir    string // what the window was last told
	marks  uint64
	pid    int
	wake   chan struct{}
}

// Serve is called with an exclusive OS lock for this data directory.
// A fresh private name per generation means even a late close can only
// unlink its own socket. Only the lock holder publishes endpoint.json.
func Serve(data, version string) error {
	return ServeWith(data, version, nil)
}

type TaskOwner interface {
	hostipc.Handler
	StopAll()
}

func ServeWith(data, version string, tasks TaskOwner) error {
	d := &daemon{tasks: tasks, data: data, version: version, sessions: make(map[string]*session), views: make(map[*hostipc.Attachment]*view), shutdown: make(chan struct{})}
	srv := &hostipc.Server{Protocol: protocol, Majors: []string{major}, Reusable: true, Handler: d}
	name, cleanup, err := socketName()
	if err != nil {
		return err
	}
	defer cleanup()
	if err = srv.Listen(name); err != nil {
		return err
	}
	defer srv.Close()
	ep := endpoint{srv.Endpoint(), srv.Issue(rand.Text())}
	if err = fsutil.WriteJSON(endpointPath(data), ep, 0600); err != nil {
		return err
	}
	defer os.Remove(endpointPath(data))
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(context.Background()) }()
	select {
	case err := <-failed:
		return err
	case <-d.shutdown:
		return nil
	}
}

func (d *daemon) OnAttach(*hostipc.Attachment) {}
func (d *daemon) OnDetach(a *hostipc.Attachment) {
	if d.tasks != nil {
		d.tasks.OnDetach(a)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if v := d.views[a]; v != nil {
		delete(d.views, a)
		v.mirror.Close()
		d.reap(v.s)
	}
}

// An exited terminal stays readable through the last frame. Its history
// is on disk before the final mirror goes away.
func (d *daemon) reap(s *session) {
	if !s.info.Exited {
		return
	}
	for _, v := range d.views {
		if v.s == s {
			return
		}
	}
	s.term.Close()
	// Keep only the exit receipt for a window that was away. In particular
	// do not retain the process environment, command line or emulator.
	if d.sessions[s.id] == s {
		d.sessions[s.id] = &session{info: s.info}
	}
}

func (d *daemon) Notify(a *hostipc.Attachment, method string, p json.RawMessage) {
	if d.tasks != nil {
		d.tasks.Notify(a, method, p)
		return
	}
	d.mu.Lock()
	v := d.views[a]
	d.mu.Unlock()
	if v == nil {
		return
	}
	s := v.s
	switch method {
	case "input":
		var b []byte
		if json.Unmarshal(p, &b) == nil {
			s.term.Send(b)
		}
	case "size":
		var z size
		if json.Unmarshal(p, &z) == nil && z.Cols > 0 && z.Rows > 0 && z.Cols <= 4096 && z.Rows <= 4096 && z.Cols*z.Rows <= 2000000 {
			s.screen.Lock()
			s.term.ResizePixels(z.Cols, z.Rows, z.W, z.H)
			s.screen.Unlock()
		}
	case "theme":
		var theme vterm.Theme
		if json.Unmarshal(p, &theme) == nil {
			s.term.UseTheme(&theme)
		}
	case "clear":
		if s.term.ClearScreen() {
			s.marks.Clear()
		}
	}
	select {
	case v.wake <- struct{}{}:
	default:
	}
}

func (d *daemon) Request(ctx context.Context, a *hostipc.Attachment, method string, p json.RawMessage) (any, error) {
	d.mu.Lock()
	if d.stopping && method != "next" {
		d.mu.Unlock()
		return nil, errors.New("终端守护进程正在退出")
	}
	if d.tasks != nil && method != "status" && method != "shutdown" {
		d.mu.Unlock()
		return d.tasks.Request(ctx, a, method, p)
	}
	switch method {
	case "status":
		defer d.mu.Unlock()
		st := Status{os.Getpid(), d.version, make(map[string]Info)}
		for id, s := range d.sessions {
			st.Sessions[id] = s.info
		}
		return st, nil
	case "open":
		defer d.mu.Unlock()
		var r openRequest
		if err := json.Unmarshal(p, &r); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return d.open(a, r)
	case "shutdown":
		d.stopping = true
		var live []*session
		for _, s := range d.sessions {
			if !s.info.Exited {
				live = append(live, s)
			}
		}
		d.mu.Unlock()
		if d.tasks != nil {
			d.tasks.StopAll()
		}
		for _, s := range live {
			go func() { d.saveHistory(s); s.term.Close() }()
		}
		for _, s := range live {
			<-s.done
		}
		// Let the caller read the acknowledgement before we exit.
		go func() {
			select {
			case <-a.Conn.Done():
			case <-time.After(2 * time.Second):
			}
			close(d.shutdown)
		}()
		return true, nil
	}
	v := d.views[a]
	d.mu.Unlock()
	if v == nil {
		return nil, errors.New("尚未连接终端")
	}
	switch method {
	case "next":
		return v.next(ctx)
	case "end":
		v.s.term.Close()
		<-v.s.done
		return v.s.info.Code, nil
	}
	return nil, errors.New("不支持的终端操作")
}

func (d *daemon) open(a *hostipc.Attachment, r openRequest) (Info, error) {
	l := r.Launch
	id := l.ID
	if !filepath.IsLocal(id) || filepath.Base(id) != id || !strings.HasPrefix(id, "term-") || d.views[a] != nil {
		return Info{}, errors.New("终端标识无效")
	}
	s := d.sessions[id]
	if r.Attach {
		if s == nil || s.info.Exited || s.info.Workspace != r.Workspace || s.info.Program != l.Program {
			return Info{}, errors.New("原终端已结束或与任务不匹配")
		}
	} else {
		if s != nil && !s.info.Exited {
			return Info{}, errors.New("这个终端仍在后台运行")
		}
		s = &session{id: id, info: Info{Origin: r.Origin, Workspace: r.Workspace, Program: l.Program, Started: time.Now()}, done: make(chan struct{})}
		if err := s.start(l, r.Program); err != nil {
			return Info{}, err
		}
		d.sessions[id] = s
		go d.wait(s)
	}
	m, err := s.term.NewMirror()
	if err != nil {
		return Info{}, err
	}
	d.views[a] = &view{s: s, mirror: m, wake: make(chan struct{}, 1)}
	return s.info, nil
}

func (s *session) start(l termsess.Launch, p Program) error {
	if len(p.Command) == 0 {
		p.Command, p.Env = l.Command(), l.Env()
	}
	opts := vterm.Options{Command: p.Command, Dir: l.Dir, Env: p.Env, Scrollback: p.Scrollback, ImageLimit: termimage.StorageLimit,
		OnBell: func() { s.events.Lock(); s.bell = true; s.events.Unlock() },
		OnNotify: func(title, body string) {
			if s.marks.Notify(title, body) {
				return
			}
			s.events.Lock()
			s.notice = [2]string{title, body}
			s.events.Unlock()
		}}
	var err error
	var marked *progstatus.MarkedConn
	if progstatus.Supported {
		s.process, err = progstatus.NewConn(opts.Command, opts.Dir, opts.Env, func(r progstatus.Report) { s.events.Lock(); s.report = &r; s.events.Unlock() })
		if err != nil {
			return err
		}
		marked = &progstatus.MarkedConn{Conn: s.process, Book: &s.marks}
		opts.Conn = marked
	}
	s.term, err = vterm.New(opts)
	if err != nil {
		if opts.Conn != nil {
			opts.Conn.Close()
		}
		return err
	}
	if marked != nil {
		marked.Attach(s.term)
	}
	return nil
}

func (d *daemon) wait(s *session) {
	<-s.term.Done()
	code := s.term.ExitCode()
	if s.process != nil {
		<-s.process.Exited()
		code = s.process.ExitCode()
	}
	d.saveHistory(s)
	d.mu.Lock()
	s.info.Code, s.info.Exited, s.info.Ended = code, true, time.Now()
	close(s.done)
	d.reap(s)
	d.mu.Unlock()
}

func (d *daemon) saveHistory(s *session) {
	b := s.term.History()
	if len(b) == 0 {
		b = s.term.Snapshot()
	}
	if len(b) > 0 {
		_ = fsutil.WriteFile(filepath.Join(d.data, "terminals", s.id, termsess.HistoryName), b, 0600)
	}
}

// One outstanding pull provides backpressure. A slow or absent client
// never blocks PTY reads. Large scrollbacks stay below jsonrpc.MaxLine.
func (v *view) next(ctx context.Context) (frame, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s := v.s
	var f frame
	for delay := 20 * time.Millisecond; len(v.rest) == 0; delay = min(delay*2, 160*time.Millisecond) {
		select {
		case <-ctx.Done():
			return f, ctx.Err()
		case <-s.done:
			f.Exited = true
			f.Code = s.info.Code
		case <-v.wake:
			delay = 10 * time.Millisecond
		case <-time.After(delay):
		}
		s.screen.Lock()
		f.Cols, f.Rows = s.term.Size()
		v.rest, _ = v.mirror.Frame()
		s.screen.Unlock()
		s.events.Lock()
		f.Report, f.Bell, f.Notice = s.report, s.bell, s.notice
		s.report, s.bell, s.notice = nil, false, [2]string{}
		s.events.Unlock()
		if dir := s.term.Dir(); dir != v.dir {
			f.Dir, v.dir = dir, dir
		}
		if s.marks.Version() != v.marks {
			var set termmarks.Set
			set, v.marks = s.marks.Set()
			f.Marks = &set
		}
		if s.process != nil && v.pid == 0 {
			v.pid = s.process.Pid()
			f.PID = v.pid
		}
		if f.Dir != "" || f.Marks != nil || f.PID != 0 || f.Exited || f.Report != nil || f.Bell || f.Notice != [2]string{} {
			break
		}
	}
	n := min(len(v.rest), 2<<20)
	f.Data, v.rest = v.rest[:n], v.rest[n:]
	f.More = len(v.rest) > 0
	return f, nil
}

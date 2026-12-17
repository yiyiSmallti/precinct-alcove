// Package lsp asks the language servers installed on this computer about
// code: where a name is defined, where it is used, what it is, and what a
// file declares. A server starts with the first question about a project and
// stops when none came for a while.
package lsp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

const (
	defaultIdle = 10 * time.Minute
	// maxServers is how many run at once: each may hold a project's worth
	// of memory, and every task's copy of a project needs its own.
	maxServers = 6
	// A server that ended by itself maxCrashes times within crashSpan is not
	// started again until the user asks.
	maxCrashes = 3
	crashSpan  = 10 * time.Minute
)

var (
	// ErrUnsupported is a question the server does not answer.
	ErrUnsupported = errors.New("这个语言服务不支持这项查找")
	// ErrStopped is a server that kept ending by itself.
	ErrStopped = errors.New("语言服务反复退出，已停止")
	errClosed  = errors.New("语言服务已关闭")
)

// Config is how a Manager runs its servers.
type Config struct {
	Env     []string
	Idle    time.Duration // 0: the default
	Changed func()        // a server's State changed; called from any goroutine
}

type key struct{ bin, root string }

func (t Target) key() key { return key{t.Bin, filepath.Clean(t.Root)} }

type crashes struct {
	at  []time.Time
	why string
}

// Manager runs the servers.
type Manager struct {
	cfg Config

	mu       sync.Mutex
	sessions map[key]*session
	crashed  map[key]*crashes
	closed   bool
	stopping sync.WaitGroup
}

// NewManager returns a Manager with no server running.
func NewManager(cfg Config) *Manager {
	if cfg.Idle == 0 {
		cfg.Idle = defaultIdle
	}
	if cfg.Changed == nil {
		cfg.Changed = func() {}
	}
	return &Manager{cfg: cfg, sessions: map[key]*session{}, crashed: map[key]*crashes{}}
}

// State is what a target's server is doing.
type State int

const (
	Off State = iota
	Starting
	Indexing
	Ready
	Stopped // it kept ending by itself
)

// State returns the state of t's server, and why it last ended by itself.
func (m *Manager) State(t Target) (State, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	why := ""
	if c := m.crashed[t.key()]; c != nil {
		why = c.why
		if c.over() {
			return Stopped, why
		}
	}
	s := m.sessions[t.key()]
	if s == nil {
		return Off, why
	}
	select {
	case <-s.ready:
	default:
		return Starting, ""
	}
	if s.indexing() {
		return Indexing, ""
	}
	return Ready, ""
}

func (c *crashes) over() bool {
	return len(c.at) >= maxCrashes && time.Since(c.at[len(c.at)-maxCrashes]) < crashSpan
}

// acquire returns t's running server, starting it first if it must; release
// ends the use of it.
func (m *Manager) acquire(ctx context.Context, t Target) (*session, error) {
	if t.Bin == "" {
		return nil, ErrUnsupported
	}
	k := t.key()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errClosed
	}
	if c := m.crashed[k]; c != nil && c.over() {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w：%s", ErrStopped, c.why)
	}
	s := m.sessions[k]
	started := s == nil
	if started {
		m.makeRoom()
		s = &session{
			target: t, ready: make(chan struct{}), gone: make(chan struct{}), kill: func() {},
			syncing: make(chan struct{}, 1), docs: map[string]*openDoc{},
			progress: map[string]bool{}, changed: m.cfg.Changed,
		}
		s.ctx, s.cancel = context.WithCancel(context.Background())
		m.sessions[k] = s
		s.idle = time.AfterFunc(m.cfg.Idle, func() { m.rest(s) })
		go m.start(s)
	}
	s.busy++
	s.used = time.Now()
	m.mu.Unlock()
	if started {
		m.cfg.Changed()
	}
	select {
	case <-s.ready:
	case <-ctx.Done():
		m.release(s)
		return nil, ctx.Err()
	}
	if s.failed != nil {
		m.release(s)
		return nil, s.failed
	}
	return s, nil
}

func (m *Manager) release(s *session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.busy--
	s.used = time.Now()
}

// start runs s and, once it ended by itself, forgets it and counts it.
func (m *Manager) start(s *session) {
	s.failed = s.run(m.cfg.Env)
	if s.failed != nil {
		s.kill()
	}
	close(s.ready)
	m.cfg.Changed()
	<-s.gone
	s.cancel()
	k := s.target.key()
	m.mu.Lock()
	// One that was stopped is not in the map any more.
	if ours := m.sessions[k] == s; ours {
		delete(m.sessions, k)
		s.idle.Stop()
		c := m.crashed[k]
		if c == nil {
			c = &crashes{}
			m.crashed[k] = c
		}
		c.at = append(c.at[max(0, len(c.at)-maxCrashes):], time.Now())
		c.why = "意外退出"
		if why := s.stderr.last(); why != "" {
			c.why = why
		}
		if s.failed != nil {
			c.why = s.failed.Error()
		}
	}
	m.mu.Unlock()
	m.cfg.Changed()
}

// rest stops s once it was not asked anything for the idle time.
func (m *Manager) rest(s *session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.target.key()] != s {
		return
	}
	if left := m.cfg.Idle - time.Since(s.used); s.busy > 0 || left > 0 {
		s.idle.Reset(max(left, m.cfg.Idle/10, time.Millisecond))
		return
	}
	m.drop(s)
}

// makeRoom stops the servers unused the longest until one more fits.
func (m *Manager) makeRoom() {
	for len(m.sessions) >= maxServers {
		var oldest *session
		for _, s := range m.sessions {
			if s.busy == 0 && (oldest == nil || s.used.Before(oldest.used)) {
				oldest = s
			}
		}
		if oldest == nil {
			return // all are answering
		}
		m.drop(oldest)
	}
}

// drop forgets s and stops it in the background. m.mu is held.
func (m *Manager) drop(s *session) {
	delete(m.sessions, s.target.key())
	s.idle.Stop()
	m.stopping.Add(1)
	go func() {
		defer m.stopping.Done()
		s.stop()
		m.cfg.Changed()
	}()
}

// Restart stops t's server and forgets that it crashed: the next question
// starts it again.
func (m *Manager) Restart(t Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.crashed, t.key())
	if s := m.sessions[t.key()]; s != nil {
		m.drop(s)
	}
}

// StopUnder stops the servers of the projects in dir, every one when dir is
// "", and returns once they have ended: a running server keeps Windows from
// deleting its folder.
func (m *Manager) StopUnder(dir string) {
	m.mu.Lock()
	var out []*session
	for _, s := range m.sessions {
		if dir == "" || editorx.Within(filepath.Clean(dir), filepath.Clean(s.target.Root)) {
			out = append(out, s)
			m.drop(s)
		}
	}
	m.mu.Unlock()
	for _, s := range out {
		<-s.ready
		<-s.gone
	}
}

// Close stops every server, for good. One that is still starting is not
// waited for politely.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, s := range m.sessions {
		m.drop(s)
	}
	m.mu.Unlock()
	m.stopping.Wait()
}

// Running are the folders servers run in, for tests.
func (m *Manager) Running() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.sessions {
		out = append(out, k.root)
	}
	slices.Sort(out)
	return out
}

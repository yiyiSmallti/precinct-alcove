package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// TaskDial never starts an owner for a discovery request.
type TaskDial func(start bool, h jsonrpc.Handler) (io.Closer, *jsonrpc.Conn, error)

// taskClient is a window's side of one background process. Its connection
// may be replaced; the process it stands for stays the same.
type taskClient struct {
	ready    chan struct{} // reattach callbacks wait for workspace validation
	dial     TaskDial
	bridge   *Bridge
	id       string
	pid      int
	waiting  []string     // sessions with events no window had taken
	attached atomic.Int32 // the runtime's bundle: bundleAttached, bundleAway
	access   atomic.Int64 // when the ChatGPT token the owner keeps expires

	mu       sync.Mutex
	socket   io.Closer
	rpc      *jsonrpc.Conn
	relinked chan struct{} // closed when rpc is replaced
	detached chan struct{} // closed when this window lets go for good
}

const (
	bundleAttached = 1
	bundleAway     = 2
)

func (c *taskClient) link() *jsonrpc.Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rpc
}

func (c *taskClient) isDetached() bool {
	select {
	case <-c.detached:
		return true
	default:
		return false
	}
}

// detach lets go of the process without ending it.
func (c *taskClient) detach() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.isDetached() {
		close(c.detached)
	}
	c.socket.Close()
}

func (c *taskClient) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.socket.Close()
}

// connect opens a connection and makes it the process's with one call.
func (c *taskClient) connect(ctx context.Context, start bool, method string, params any) (taskInfo, error) {
	var info taskInfo
	c.attached.Store(0)
	socket, rpc, err := c.dial(start, c)
	if err != nil {
		return info, err
	}
	if err = rpc.Call(ctx, method, params, &info); err != nil {
		socket.Close()
		return info, err
	}
	// A notification may have told it already, and later than info.
	if info.Attached {
		c.attached.CompareAndSwap(0, bundleAttached)
	}
	c.access.Store(max(c.access.Load(), info.Access))
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isDetached() {
		socket.Close()
		return info, errTaskDetached
	}
	if c.socket != nil {
		c.socket.Close()
	}
	c.socket, c.rpc = socket, rpc
	close(c.relinked)
	c.relinked = make(chan struct{})
	return info, nil
}

var errTaskDetached = errors.New("窗口已断开后台执行者")

func (c *taskClient) Request(ctx context.Context, method string, b json.RawMessage) (any, error) {
	var req taskCallback
	if err := json.Unmarshal(b, &req); err != nil {
		return nil, err
	}
	if c.bridge == nil {
		return nil, errors.New("执行者未连接窗口")
	}
	if c.ready != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.ready:
		}
	}
	res, err := c.bridge.Request(ctx, &hostipc.Attachment{Target: req.ID}, method, req.Body)
	if m, ok := res.(map[string]string); ok && isAccessMethod(method) {
		c.access.Store(tokenExpiry(m["access"]))
	}
	return res, err
}

func (c *taskClient) Notify(method string, b json.RawMessage) {
	var req taskCallback
	if json.Unmarshal(b, &req) != nil || c.bridge == nil {
		return
	}
	a := &hostipc.Attachment{Target: req.ID}
	switch method {
	case "task.connected":
		c.attached.Store(bundleAttached)
	case "task.disconnected":
		c.attached.Store(bundleAway)
		c.bridge.OnDetach(a)
	default:
		c.bridge.Notify(a, method, req.Body)
	}
}

// kill must work while the connection is broken too: the process is not a
// child of this window and would otherwise go on.
func (c *taskClient) kill() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.link().Call(ctx, "task.kill", c.id, nil); err != nil && rpcCode(err) == 0 {
		if socket, rpc, err := c.dial(false, nil); err == nil {
			rpc.Call(ctx, "task.kill", c.id, nil)
			socket.Close()
		}
	}
	c.close()
}

// link is the connection calls to the runtime go through.
func (p *Process) link() *jsonrpc.Conn {
	if p.remote != nil {
		return p.remote.link()
	}
	return p.conn
}

// relinked is closed when a background process's connection is replaced;
// nil (never) for a child of this window.
func (p *Process) relinked() <-chan struct{} {
	if p.remote == nil {
		return nil
	}
	p.remote.mu.Lock()
	defer p.remote.mu.Unlock()
	return p.remote.relinked
}

func (m *Manager) launchTask(ctx context.Context, spec LaunchSpec) (*Process, error) {
	p, err := m.joinTask(ctx, spec, "")
	if err != nil {
		// Ensure takes a running process back and may still need the files.
		if spec.OnCleanup != nil && rpcCode(err) != codeTaskRunning {
			spec.OnCleanup()
		}
		return nil, err
	}
	go p.readTask()
	return p, nil
}

func (m *Manager) joinTask(ctx context.Context, spec LaunchSpec, id string) (*Process, error) {
	c := &taskClient{bridge: spec.Bridge, dial: m.Background, relinked: make(chan struct{}), detached: make(chan struct{})}
	if c.bridge == nil {
		c.bridge = m.Bridge
	}
	var info taskInfo
	var err error
	if id == "" {
		info, err = c.connect(ctx, true, "task.start", spec)
	} else {
		c.ready = make(chan struct{})
		info, err = c.connect(ctx, false, "task.attach", taskAttach{ID: id})
	}
	if err != nil {
		return nil, err
	}
	c.id, c.pid, c.waiting = info.ID, info.PID, info.Undelivered
	if spec.IdleTimeout == 0 {
		spec.IdleTimeout = DefaultIdleTimeout
	}
	spec.Bridge = c.bridge
	p := &Process{remote: c, Spec: spec, ID: info.ID, Started: info.Started, stopping: info.Ended,
		stderr: &tailBuffer{max: 16 << 10}, events: make(chan Event, 1024), killed: make(chan struct{}),
		busy: map[string]bool{}, exited: make(chan struct{})}
	for _, sid := range info.Running {
		p.busy[sid] = true
	}
	if c.bridge != nil {
		c.bridge.remote.Store(p.ID, c)
	}
	p.touch()
	return p, nil
}

func (p *Process) readTask() {
	c := p.remote
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-c.detached:
		case <-p.killed:
		case <-ctx.Done():
		}
		cancel()
	}()
	var ack uint64
	for {
		var f taskFrame
		err := p.link().Call(context.Background(), "task.next", ack, &f)
		if err != nil {
			if err = p.relink(ack, err); err == nil {
				continue
			}
			p.exitErr = err
			break
		}
		if f.End {
			if f.Error != "" {
				p.exitErr = errors.New(f.Error)
			}
			ectx, done := context.WithTimeout(ctx, 2*time.Second)
			p.link().Call(ectx, "task.end", nil, nil)
			done()
			break
		}
		p.Notify(f.Event.Method, f.Event.Params)
		if f.Event.Method == "session.status" {
			p.CatchUp(ctx)
		}
		ack = f.Seq
	}
	c.close()
	if c.bridge != nil {
		c.bridge.remote.CompareAndDelete(p.ID, c)
		c.bridge.OnDetach(&hostipc.Attachment{Target: p.ID})
	}
	p.mu.Lock()
	if p.idle != nil {
		p.idle.Stop()
	}
	p.mu.Unlock()

	close(p.events)
	close(p.exited)
}

// relink replaces a connection that broke under a running process. The
// process and its turns go on meanwhile, so the window says nothing unless
// the owner or the process turns out to be gone. cause is returned then,
// and when this window itself ended the connection.
func (p *Process) relink(seen uint64, cause error) error {
	c := p.remote
	c.close()
	for delay := 50 * time.Millisecond; ; delay = min(2*delay, 5*time.Second) {
		select {
		case <-c.detached:
			return cause
		case <-p.killed:
			return cause
		case <-time.After(delay):
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := c.connect(ctx, false, "task.attach", taskAttach{ID: p.ID, Seen: &seen})
		cancel()
		switch {
		case err == nil:
			return nil
		case errors.Is(err, os.ErrNotExist):
			return errors.New("后台任务的守护进程已退出")
		case rpcCode(err) == codeTaskGone:
			return err
		}
	}
}

// ErrTaskObsolete is what Adopt wraps when a background process may never
// be taken back: its workspace is gone or changed hands, or a policy forbids
// it. The process is ended.
var ErrTaskObsolete = errors.New("后台任务已失效")

// backgroundTaskList reads the tasks the background owner still holds.
func (m *Manager) backgroundTaskList(ctx context.Context) ([]taskInfo, error) {
	if m.Background == nil {
		return nil, nil
	}
	socket, rpc, err := m.Background(false, nil)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer socket.Close()
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var list []taskInfo
	if err := rpc.Call(lctx, "task.list", nil, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// PendingBackgroundTasks reports tasks the background owner is still
// running that this Manager has not taken back.
func (m *Manager) PendingBackgroundTasks(ctx context.Context) (int, error) {
	list, err := m.backgroundTaskList(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, info := range list {
		if !info.Ended && m.Get(info.Spec.Key()) == nil {
			n++
		}
	}
	return n, nil
}

// StopPendingBackgroundTasks ends the tasks in the background owner that
// this Manager has not taken back, and waits until each has ended.
func (m *Manager) StopPendingBackgroundTasks(ctx context.Context) error {
	list, err := m.backgroundTaskList(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, info := range list {
		if m.Get(info.Spec.Key()) != nil {
			continue
		}
		if err := m.stopBackgroundTask(ctx, info.ID); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (m *Manager) stopBackgroundTask(ctx context.Context, id string) error {
	if m.Background == nil {
		return nil
	}
	socket, rpc, err := m.Background(false, nil)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer socket.Close()
	kctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := rpc.Call(kctx, "task.kill", id, nil); err != nil && rpcCode(err) != codeTaskGone {
		return err
	}
	return nil
}

// RestoreTasks takes back the processes that went on without a window. Each
// is registered, and checked by Adopt, before its events are released. Any
// answer of Adopt but nil and ErrTaskObsolete means it cannot tell yet (the
// plugin has not registered its runtime, a hook failed or blocked): the process is let
// go untouched with all its events, and the error tells the caller to try
// again.
func (m *Manager) RestoreTasks(ctx context.Context) error {
	if m.Background == nil {
		return nil
	}
	m.restoreMu.Lock()
	defer m.restoreMu.Unlock()
	socket, rpc, err := m.Background(false, nil)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer socket.Close()
	var list []taskInfo
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = rpc.Call(lctx, "task.list", nil, &list)
	cancel()
	if err != nil {
		return err
	}
	var failures []error
	for _, info := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if m.Get(info.Spec.Key()) != nil {
			continue
		}
		if err := m.restoreTask(ctx, info); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (m *Manager) restoreTask(ctx context.Context, info taskInfo) error {
	k := info.Spec.Key()
	jctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	p, err := m.joinTask(jctx, info.Spec, info.ID)
	cancel()
	if rpcCode(err) == codeTaskGone {
		return nil
	}
	if err != nil {
		return err
	}
	// Without a reader yet: nothing was delivered, so letting go of it
	// leaves every event with the owner.
	release := func() {
		p.remote.detach()
		go p.readTask()
	}
	m.mu.Lock()
	if m.procs[k] != nil {
		m.mu.Unlock()
		release()
		return nil
	}
	if m.procs == nil {
		m.procs, m.starting = map[Key]*Process{}, map[Key]*startState{}
	}
	// Registered before the check, so that removing its workspace
	// meanwhile stops it.
	m.procs[k] = p
	if m.pinned[k] {
		p.Pin(true)
	}
	m.mu.Unlock()
	forget := func() {
		m.mu.Lock()
		if m.procs[k] == p {
			delete(m.procs, k)
		}
		m.mu.Unlock()
	}
	if m.Adopt != nil {
		err = m.Adopt(ctx, p)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	switch {
	case errors.Is(err, ErrTaskObsolete):
		// Discard obsolete events and never release a callback to a
		// workspace that no longer owns the process.
		go func() {
			for range p.Events() {
				p.markDelivered()
			}
		}()
		go p.readTask()
		p.Stop(0)
		forget()
		return nil
	case err != nil:
		forget()
		release()
		return err
	}
	close(p.remote.ready)
	m.goWatch(k, p)
	go p.readTask()
	return nil
}

// DetachTasks removes proxies before StopAll. The real processes keep
// their own pipes and Windows job handles. No shutdown RPC is sent.
func (m *Manager) DetachTasks() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, p := range m.procs {
		if p.remote == nil {
			continue
		}
		delete(m.procs, k)
		p.remote.detach()
	}
}

// Background reports whether the process outlives the window.
func (p *Process) Background() bool { return p.remote != nil }

// Undelivered are the sessions of a process found in the background whose
// events no window had taken.
func (p *Process) Undelivered() []string {
	if p.remote == nil {
		return nil
	}
	return p.remote.waiting
}

// NeedsWindow reports whether a task of the process would stop or stall
// once the window's process is gone: it is the window's child, or it asks
// the window for a ChatGPT token and the one kept for it is about to expire.
func (p *Process) NeedsWindow() bool {
	return p.remote == nil || (p.Spec.ChatGPTCredential != "" || p.Spec.ZCodeCredential != "") && time.Until(time.Unix(p.remote.access.Load(), 0)) < time.Hour
}

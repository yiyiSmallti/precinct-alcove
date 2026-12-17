package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// TaskDial never starts an owner for a discovery request.
type TaskDial func(start bool, h jsonrpc.Handler) (io.Closer, *jsonrpc.Conn, error)

type taskClient struct {
	ready    chan struct{} // reattach callbacks wait for workspace validation
	socket   io.Closer
	rpc      *jsonrpc.Conn
	bridge   *Bridge
	pid      int
	attached atomic.Bool
	detached atomic.Bool
}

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
	return c.bridge.Request(ctx, &hostipc.Attachment{Target: req.ID}, method, req.Body)
}
func (c *taskClient) Notify(method string, b json.RawMessage) {
	var req taskCallback
	if json.Unmarshal(b, &req) != nil || c.bridge == nil {
		return
	}
	a := &hostipc.Attachment{Target: req.ID}
	switch method {
	case "task.connected":
		c.attached.Store(true)
	case "task.disconnected":
		c.attached.Store(false)
		c.bridge.OnDetach(a)
	default:
		c.bridge.Notify(a, method, req.Body)
	}
}

func (c *taskClient) kill() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c.rpc.Call(ctx, "task.kill", nil, nil)
	c.socket.Close()
}

func (m *Manager) launchTask(ctx context.Context, spec LaunchSpec) (*Process, error) {
	p, err := m.joinTask(ctx, spec, "")
	if err != nil {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, err
	}
	go p.readTask()
	return p, nil
}

func (m *Manager) joinTask(ctx context.Context, spec LaunchSpec, id string) (*Process, error) {
	c := &taskClient{bridge: spec.Bridge}
	if c.bridge == nil {
		c.bridge = m.Bridge
	}
	if id != "" {
		c.ready = make(chan struct{})
	}
	socket, rpc, err := m.Background(id == "", c)
	if err != nil {
		return nil, err
	}
	c.socket, c.rpc = socket, rpc
	var info taskInfo
	if id == "" {
		err = rpc.Call(ctx, "task.start", spec, &info)
	} else {
		err = rpc.Call(ctx, "task.attach", id, &info)
	}
	if err != nil {
		socket.Close()
		return nil, err
	}
	c.pid = info.PID
	c.attached.Store(info.Attached)
	if spec.IdleTimeout == 0 {
		spec.IdleTimeout = DefaultIdleTimeout
	}
	spec.Bridge = c.bridge
	p := &Process{remote: c, conn: rpc, Spec: spec, ID: info.ID, Started: info.Started,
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
		case <-p.conn.Done():
		case <-p.killed:
		case <-ctx.Done():
		}
		cancel()
	}()
	var ack uint64
	for {
		var f taskFrame
		err := p.conn.Call(context.Background(), "task.next", ack, &f)
		if err != nil {
			p.exitErr = err
			break
		}
		if f.End {
			if f.Error != "" {
				p.exitErr = errors.New(f.Error)
			}
			break
		}
		p.Notify(f.Event.Method, f.Event.Params)
		if f.Event.Method == "session.status" {
			p.CatchUp(ctx)
		}
		ack = f.Seq
	}
	c.socket.Close()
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

// RestoreTasks registers each process before releasing its queued events.
// The workspace callback re-establishes the App lifecycle mapping.
func (m *Manager) RestoreTasks(ctx context.Context, opened func(*Process) bool) error {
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
	var list []taskInfo
	if err = rpc.Call(ctx, "task.list", nil, &list); err != nil {
		return err
	}
	var failures []error
	for _, info := range list {
		k := info.Spec.Key()
		if m.Get(k) != nil {
			continue
		}
		p, err := m.joinTask(ctx, info.Spec, info.ID)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		m.mu.Lock()
		if ctx.Err() != nil || m.procs[k] != nil {
			m.mu.Unlock()
			p.remote.detached.Store(true)
			p.remote.socket.Close()
			go p.readTask()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if m.procs == nil {
			m.procs, m.starting = map[Key]*Process{}, map[Key]*startState{}
		}
		m.procs[k] = p
		if m.pinned[k] {
			p.Pin(true)
		}
		m.mu.Unlock()
		_, registered := m.Provider(p.Spec.Kind)
		valid := (m.LocalEnabled == nil || m.LocalEnabled()) && (p.Spec.Kind == KindIndex || registered) && opened(p)
		if ctx.Err() != nil {
			m.mu.Lock()
			if m.procs[k] == p {
				delete(m.procs, k)
			}
			m.mu.Unlock()
			p.remote.detached.Store(true)
			p.remote.socket.Close()
			go p.readTask()
			return ctx.Err()
		}
		if !valid {
			// Discard obsolete events and never release a callback to a
			// workspace that no longer owns the process.
			go func() {
				for range p.Events() {
					p.markDelivered()
				}
			}()
			go p.readTask()
			p.Stop(0)
			m.mu.Lock()
			if m.procs[k] == p {
				delete(m.procs, k)
			}
			m.mu.Unlock()
			continue
		}
		close(p.remote.ready)
		go m.watch(k, p)
		go p.readTask()
	}
	return errors.Join(failures...)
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
		p.remote.detached.Store(true)
		delete(m.procs, k)
		p.remote.socket.Close()
	}
}

func (p *Process) Background() bool { return p.remote != nil }

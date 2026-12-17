package runtime

// The process group, stdio and authenticated bridge all belong to the
// headless owner. A window is a replaceable subscriber, never the parent.
// Credentials travel only on the authenticated local connection.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
)

type TaskOwner struct {
	mu       sync.Mutex
	jobs     map[Key]*ownedTask
	stopping bool
	starting sync.WaitGroup
}

type ownedTask struct {
	bridge    Bridge
	process   *Process
	mu        sync.Mutex
	viewer    *hostipc.Attachment
	changed   chan struct{}
	queue     []Event
	turns     map[string][]Event
	retained  int
	bytes     int
	delivered uint64
	ended     bool
}

type taskInfo struct {
	ID       string
	PID      int
	Started  time.Time
	Running  []string
	Attached bool
	Spec     LaunchSpec
}

func (o *TaskOwner) OnAttach(*hostipc.Attachment) {}
func (o *TaskOwner) OnDetach(a *hostipc.Attachment) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for k, t := range o.jobs {
		t.mu.Lock()
		if t.viewer == a {
			t.viewer = nil
			t.rewind()
			t.signal()
			if t.process != nil {
				t.process.Pin(false)
				if t.ended && len(t.queue) == 0 {
					delete(o.jobs, k)
				}
			}
		}
		t.mu.Unlock()
	}
}

func (o *TaskOwner) StopAll() {
	o.mu.Lock()
	o.stopping = true
	o.mu.Unlock()
	o.starting.Wait()
	o.mu.Lock()
	var wg sync.WaitGroup
	for _, t := range o.jobs {
		wg.Go(func() { t.process.Stop(0) })
	}
	o.mu.Unlock()
	wg.Wait()
}

func (t *ownedTask) signal() { close(t.changed); t.changed = make(chan struct{}) }

func (t *ownedTask) info() taskInfo {
	p := t.process
	// No environment or command line in discovery responses.
	spec := p.Spec
	spec.Env, spec.HostEnv, spec.Args, spec.Command = nil, nil, nil, ""
	if packages := hostPluginPackages(p.Spec.HostEnv); packages != "" {
		spec.HostEnv = []string{"ALCOVE_PLUGIN_PACKAGES=" + packages}
	}
	return taskInfo{p.ID, p.Pid(), p.Started, p.Running(), t.bridge.Attached(p.ID), spec}
}

func (o *TaskOwner) launch(ctx context.Context, a *hostipc.Attachment, spec LaunchSpec) (taskInfo, error) {
	k := spec.Key()
	o.mu.Lock()
	if o.jobs == nil {
		o.jobs = make(map[Key]*ownedTask)
	}
	if old := o.jobs[k]; old != nil {
		old.mu.Lock()
		if old.ended && len(old.queue) == 0 {
			delete(o.jobs, k)
		}
		old.mu.Unlock()
	}
	if o.stopping || o.jobs[k] != nil {
		o.mu.Unlock()
		return taskInfo{}, errors.New("后台执行者仍在运行或正在停止，请重新连接")
	}
	t := &ownedTask{viewer: a, changed: make(chan struct{})}
	o.jobs[k] = t
	o.starting.Add(1)
	o.mu.Unlock()
	defer o.starting.Done()
	srv := &t.bridge.srv
	*srv = hostipc.Server{Protocol: BridgeProtocol, Majors: []string{"1"}, Handler: t}
	err := srv.Listen("alcove-task-" + randomID()[:12])
	var p *Process
	if err == nil {
		go srv.Serve(context.Background())
		spec.Bridge = &t.bridge
		spec.OnCleanup = taskCleanup(spec)
		p, err = Launch(ctx, spec)
		if err != nil {
			srv.Close()
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err != nil {
		delete(o.jobs, k)
		return taskInfo{}, err
	}
	t.mu.Lock()
	t.process = p
	p.Pin(t.viewer != nil)
	t.mu.Unlock()
	go t.collect()
	return t.info(), nil
}

// Drain stdout even while nobody is viewing. Live chunks are superseded
// by durable messages. Backpressure bounds an unusually long offline run.
func (t *ownedTask) collect() {
	p := t.process
	for e := range p.Events() {
		t.mu.Lock()
		if t.viewer == nil && preview(e.Method, e.Params) {
			t.mu.Unlock()
			continue
		}
		for t.bytes >= 64<<20 && !p.Stopping() {
			wake := t.changed
			t.mu.Unlock()
			select {
			case <-wake:
			case <-p.killed:
				// Drain the remainder even if nobody will reconnect.
				p.markStopping()
			}
			t.mu.Lock()
		}
		t.queue = append(t.queue, e)
		t.bytes += len(e.Params) + 64
		t.signal()
		t.mu.Unlock()
	}
	<-p.Exited()
	t.bridge.srv.Close()
	t.mu.Lock()
	t.ended = true
	t.signal()
	t.mu.Unlock()
}

// The desktop persists its transcript at turn boundaries. Keep the
// acknowledged prefix of each unfinished turn too: otherwise reconnecting
// after a crash would deliver an answer without the question or running
// status. Replay only durable events, using their original sequence IDs.
func (t *ownedTask) remember(e Event) {
	if preview(e.Method, e.Params) {
		return
	}
	var p struct{ SessionID, Status string }
	if json.Unmarshal(e.Params, &p) != nil || p.SessionID == "" {
		return
	}
	id := p.SessionID
	if e.Method == "session.status" && p.Status != "running" {
		for _, old := range t.turns[id] {
			t.retained -= len(old.Params) + 64
		}
		delete(t.turns, id)
		return
	}
	if t.turns == nil {
		t.turns = map[string][]Event{}
	}
	if t.retained >= 64<<20 && e.Method != "session.status" {
		return
	}
	t.turns[id] = append(t.turns[id], e)
	t.retained += len(e.Params) + 64
}

func (t *ownedTask) rewind() {
	if len(t.turns) == 0 {
		return
	}
	var prefix []Event
	for _, turn := range t.turns {
		prefix = append(prefix, turn...)
	}
	t.queue = append(prefix, t.queue...)
	t.bytes += t.retained
	t.turns = nil
	t.retained = 0
}

type taskFrame struct {
	Seq   uint64
	Event Event
	End   bool
	Error string
}

func (t *ownedTask) next(ctx context.Context, a *hostipc.Attachment, ack uint64) (taskFrame, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for t.viewer == a {
		if len(t.queue) > 0 && ack == t.delivered+1 {
			t.remember(t.queue[0])
			t.bytes -= len(t.queue[0].Params) + 64
			t.queue[0] = Event{}
			t.queue = t.queue[1:]
			t.delivered++
			t.signal()
		}
		if len(t.queue) > 0 {
			return taskFrame{Seq: t.delivered + 1, Event: t.queue[0]}, nil
		}
		if t.ended {
			f := taskFrame{End: true}
			if err := t.process.ExitErr(); err != nil {
				f.Error = err.Error()
			}
			return f, nil
		}
		wake := t.changed
		t.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
		}
		t.mu.Lock()
		if ctx.Err() != nil {
			return taskFrame{}, ctx.Err()
		}
	}
	return taskFrame{}, errors.New("执行者已断开")
}

func (o *TaskOwner) find(a *hostipc.Attachment) *ownedTask {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, t := range o.jobs {
		if t.viewer == a && t.process != nil {
			return t
		}
	}
	return nil
}

func (o *TaskOwner) Request(ctx context.Context, a *hostipc.Attachment, method string, b json.RawMessage) (any, error) {
	switch method {
	case "task.start":
		var spec LaunchSpec
		if err := json.Unmarshal(b, &spec); err != nil {
			return nil, err
		}
		return o.launch(ctx, a, spec)
	case "task.list":
		o.mu.Lock()
		defer o.mu.Unlock()
		var list []taskInfo
		for _, t := range o.jobs {
			if t.process != nil {
				list = append(list, t.info())
			}
		}
		return list, nil
	case "task.attach":
		var id string
		if err := json.Unmarshal(b, &id); err != nil {
			return nil, err
		}
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, t := range o.jobs {
			if t.process == nil || t.process.ID != id {
				continue
			}
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.viewer != nil || o.stopping {
				return nil, errors.New("另一个窗口正在使用后台执行者")
			}
			t.viewer = a
			t.process.Pin(true)
			t.signal()
			return t.info(), nil
		}
		return nil, errors.New("后台执行者已结束")
	}
	t := o.find(a)
	if t == nil {
		return nil, errors.New("未连接后台执行者")
	}
	var result json.RawMessage
	var err error
	switch {
	case method == "task.next":
		var ack uint64
		if err = json.Unmarshal(b, &ack); err != nil {
			return nil, err
		}
		return t.next(ctx, a, ack)
	case method == "task.stop":
		// Only this launch. The control connection reserves shutdown for all.
		return true, t.process.Stop(0)
	case method == "task.kill":
		t.process.kill()
		return true, nil
	case strings.HasPrefix(method, "bridge."):
		err = t.bridge.Call(ctx, t.process.ID, strings.TrimPrefix(method, "bridge."), b, &result)
	default:
		err = t.process.call(ctx, method, b, &result)
	}
	return result, err
}
func (o *TaskOwner) Notify(a *hostipc.Attachment, method string, b json.RawMessage) {
	if t := o.find(a); t != nil && strings.HasPrefix(method, "bridge.") {
		t.bridge.SendNotify(context.Background(), t.process.ID, strings.TrimPrefix(method, "bridge."), b)
	}
}

// Bridge callbacks go to the currently authenticated window. A missing
// window can never approve an action. Wait for it to return or cancellation.
func (t *ownedTask) Request(ctx context.Context, a *hostipc.Attachment, method string, b json.RawMessage) (any, error) {
	for {
		t.mu.Lock()
		viewer, wake := t.viewer, t.changed
		t.mu.Unlock()
		if viewer != nil {
			var result json.RawMessage
			err := viewer.Conn.Call(ctx, method, taskCallback{a.Target, b}, &result)
			return result, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wake:
		}
	}
}

type taskCallback struct {
	ID   string
	Body json.RawMessage
}

func (t *ownedTask) Notify(a *hostipc.Attachment, method string, b json.RawMessage) {
	t.mu.Lock()
	viewer := t.viewer
	t.mu.Unlock()
	if viewer != nil {
		viewer.Conn.Notify(context.Background(), method, taskCallback{a.Target, b})
	}
}
func (t *ownedTask) OnAttach(a *hostipc.Attachment) { t.Notify(a, "task.connected", nil) }
func (t *ownedTask) OnDetach(a *hostipc.Attachment) { t.Notify(a, "task.disconnected", nil) }

// The owner outlives the window that created this launch's temporary
// SOUL file. Only accept the private run directory and generated names.
func taskCleanup(spec LaunchSpec) func() {
	if spec.DataDir == "" {
		return nil
	}
	for _, item := range spec.Env {
		path, ok := strings.CutPrefix(item, "ALCOVE_SOUL_FILE=")
		if !ok || filepath.Dir(path) != filepath.Join(spec.DataDir, "run") {
			continue
		}
		base := filepath.Base(path)
		token, err := hex.DecodeString(strings.TrimSuffix(strings.TrimPrefix(base, "soul-"), ".md"))
		if err == nil && len(token) == 8 && base == "soul-"+hex.EncodeToString(token)+".md" {
			return func() { _ = os.Remove(path) }
		}
	}
	return nil
}

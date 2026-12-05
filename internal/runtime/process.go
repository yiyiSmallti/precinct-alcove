// Package runtime starts and stops dsh runtime processes and talks to them
// over the SDK JSON-RPC protocol (dsh-sdk-app, stdio).
//
// A process is launched on demand for one profile, is ready once `initialize`
// answers (15 s budget, stderr tail shown on failure), exits after an idle
// period without session events unless pinned or held, and on stop gets
// `shutdown` followed by a kill after 5 s (SPEC 3.1).
package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/dsh"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

// Defaults from SPEC 3.1. The ready timeout allows for a cold first start:
// on a fresh Windows install the virus scanner reads the bundled runtime's
// files on first load, and dsh took over 15 s to answer initialize there
// (Windows retest r3, step 5); later starts took about 3 s.
const (
	DefaultReadyTimeout = 60 * time.Second
	DefaultIdleTimeout  = 10 * time.Minute
	DefaultStopGrace    = 5 * time.Second
)

// Built-in runtime kinds (ADR 0005, ADR 0007).
const (
	KindDSH   = "dsh"
	KindIndex = "index"
)

// NormalizeKind maps "" to KindDSH.
func NormalizeKind(kind string) string {
	if kind == "" {
		return KindDSH
	}
	return kind
}

// LaunchSpec says what to start.
type LaunchSpec struct {
	RouteGeneration string // optional plugin route generation for runtime.ensure
	Kind            string // "" and "dsh" are dsh; "index" or a plugin runtime kind otherwise
	Profile         string
	RuntimeModules  string // Alcove-owned node_modules, independent of dsh
	// Command and Args override the default dsh command when non-empty
	// (Index and plugin runtimes).
	Command string
	Args    []string
	// Cwd is the workspace directory the process belongs to.
	Cwd string
	// Dir is the process working directory and the default session cwd;
	// "" is Cwd. A task worktree's process runs in the worktree while
	// Cwd keeps it grouped under the workspace.
	Dir string
	// Worktree is the task worktree name; "" is the workspace itself.
	Worktree string
	// Env holds KEY=VALUE pairs injected into this process only: API keys
	// resolved from the keychain, bridge endpoint and token, and whatever
	// launch hooks add. Never written to disk.
	Env []string
	// ClearProxyEnv removes inherited proxies before applying Env. Native leaves it false.
	ClearProxyEnv bool
	// Provider and Model select the SDK route at initialize.
	Provider, Model string
	// ReasoningEffort is optional.
	ReasoningEffort string
	// Owner records whose route this launch uses (the workspace owner, or
	// empty for the personal credential). Launch ignores it; callers
	// compare it to catch a runtime started before an ownership change.
	Owner string
	// ReadOnly records the effective organization policy enforced by this
	// process's launch environment. A policy change requires a new process.
	ReadOnly bool
	// Credential records the credential the route came from; Launch ignores
	// it, callers compare it: two custom endpoints can share route and model.
	Credential string
	// Tuning records the settings the launch was made with besides the
	// route (reasoning effort, compaction, SOUL hash); Launch ignores it,
	// callers compare it to restart a runtime the user retuned.
	Tuning string
	// Bridge, when set, lets the alcove-bridge bundle in this process connect
	// back for approvals and questions.
	Bridge       *Bridge
	ReadyTimeout time.Duration
	IdleTimeout  time.Duration // <0 disables idle exit
	// OnCleanup runs after the process exits (e.g. removing temporary soul file).
	OnCleanup func()
}

// Event is one notification from the runtime.
type Event struct {
	Method string          // session.event, session.status, subagent.started, subagent.finished; session.live from the bridge
	Params json.RawMessage // raw payload
}

// Process is a running dsh runtime.
type Process struct {
	Spec LaunchSpec
	// ID names this launch (bridge token target, audit records).
	ID string
	// Started is when the runtime became ready.
	Started time.Time

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	conn   *jsonrpc.Conn
	stderr *tailBuffer
	events chan Event

	mu     sync.Mutex
	pinned bool
	// held: the window shows a page a plugin serves from this process
	// (Hold). Apart from pinned, which is the user's own choice.
	held      bool
	prompting int             // session/prompt requests awaiting acknowledgement
	busy      map[string]bool // sessions currently running
	inflight  int             // requests Alcove is waiting on (prompts included)
	idle      *time.Timer
	idleGen   int       // bumps whenever the idle timer is reset or dropped
	idleExit  time.Time // when the idle timer fires
	stopping  bool
	exited    chan struct{}
	exitErr   error

	// queued counts the notifications put on events; delivered those the
	// Manager has handed to OnEvent (CatchUp waits for it to reach queued).
	queued    atomic.Int64
	dmu       sync.Mutex
	delivered int64
	dwake     chan struct{}
}

// ErrNotReady wraps a launch that did not answer initialize in time.
var ErrNotReady = errors.New("dsh runtime did not become ready")

// Launch starts the runtime process for spec and waits until it is ready.
func Launch(ctx context.Context, cli *dsh.CLI, spec LaunchSpec) (*Process, error) {
	spec.Kind = NormalizeKind(spec.Kind)
	if spec.ReadyTimeout == 0 {
		spec.ReadyTimeout = DefaultReadyTimeout
	}
	if spec.IdleTimeout == 0 {
		spec.IdleTimeout = DefaultIdleTimeout
	}
	if spec.Command == "" && !cli.Available() {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, errors.New("dsh 运行时未安装或尚未就绪")
	}
	var cmd *exec.Cmd
	if spec.Command != "" {
		cmd = exec.Command(spec.Command, spec.Args...)
	} else {
		cmd = exec.Command(cli.Node, cli.Bin, "--profile", spec.Profile)
	}
	cmd.Dir = spec.Dir
	if cmd.Dir == "" {
		cmd.Dir = spec.Cwd
	}
	// Own process group, so a kill also ends tool subprocesses; and bound the
	// wait for stderr a stray descendant may still hold.
	dsh.OwnProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	id := randomID()
	baseEnv := cli.Environ()
	// Plugin roots belong to this launch's profile, not the parent process.
	for i := len(baseEnv) - 1; i >= 0; i-- {
		key, _, _ := strings.Cut(baseEnv[i], "=")
		if strings.EqualFold(key, "ALCOVE_PLUGIN_SKILL_DIRS") {
			baseEnv = append(baseEnv[:i], baseEnv[i+1:]...)
		}
	}
	if spec.ClearProxyEnv {
		baseEnv = netproxy.Strip(baseEnv)
	}
	if cli != nil && cli.Node != "" {
		baseEnv = append(baseEnv, "ALCOVE_NODE="+cli.Node)
	}
	baseEnv = append(baseEnv, "ALCOVE_RUNTIME_MODULES="+spec.RuntimeModules)
	cmd.Env = append(baseEnv, spec.Env...)
	if spec.Bridge != nil {
		cmd.Env = append(cmd.Env, spec.Bridge.launchEnv(id)...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, err
	}
	p := &Process{
		Spec: spec, ID: id, cmd: cmd, stdin: stdin, stdout: stdout,
		stderr: &tailBuffer{max: 16 << 10},
		events: make(chan Event, 1024),
		busy:   map[string]bool{},
		exited: make(chan struct{}),
	}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, fmt.Errorf("start %s: %w", spec.Kind, err)
	}
	dsh.Contain(cmd)
	p.conn = jsonrpc.New(stdout, stdin, p)
	go func() {
		// Once the connection has ended nothing can talk to the runtime:
		// end it, so no caller keeps getting a runtime that only fails. A
		// read error (not EOF) means it is still writing; after EOF give
		// it the stop grace to exit by itself.
		if err := p.conn.Serve(context.Background()); err != nil {
			p.kill()
			return
		}
		select {
		case <-p.exited:
		case <-time.After(DefaultStopGrace):
			p.kill()
		}
	}()
	go func() {
		// Wait must follow the last read from stdout; Serve returns at EOF.
		<-p.conn.Done()
		p.exitErr = cmd.Wait()
		// End what the runtime left running (tool subprocesses), and on Windows
		// release its job object.
		dsh.KillTree(cmd)
		p.mu.Lock()
		if p.idle != nil {
			p.idle.Stop()
		}
		p.mu.Unlock()
		if spec.Bridge != nil {
			spec.Bridge.srv.Revoke(id)
		}
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		close(p.events)
		close(p.exited)
	}()

	rctx, cancel := context.WithTimeout(ctx, spec.ReadyTimeout)
	defer cancel()
	dir := spec.Dir
	if dir == "" {
		dir = spec.Cwd
	}
	params := map[string]any{"cwd": dir, "provider": spec.Provider, "model": spec.Model}
	if spec.ReasoningEffort != "" {
		params["reasoningEffort"] = spec.ReasoningEffort
	}
	var res struct {
		ServerInfo struct{ Name, Version string } `json:"serverInfo"`
	}
	if err := p.conn.Call(rctx, "initialize", params, &res); err != nil {
		p.kill()
		<-p.exited
		return nil, fmt.Errorf("%w: %v; stderr: %s", ErrNotReady, netproxy.Redact(err.Error()), p.Stderr(10))
	}
	p.Started = time.Now()
	p.touch()
	return p, nil
}

// Events delivers runtime notifications in order; closed when the process exits.
func (p *Process) Events() <-chan Event { return p.events }

// Exited is closed when the process has exited.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// ExitErr is the process's exit error once Exited is closed.
func (p *Process) ExitErr() error { return p.exitErr }

// Stderr returns the last lines the runtime wrote to stderr.
func (p *Process) Stderr(lines int) string { return netproxy.Redact(p.stderr.Tail(lines)) }

// Busy reports whether a session of the process is running.
func (p *Process) Busy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.busy) > 0
}

// IdleExit is when the process exits unless something happens first;
// zero while it is pinned, held, busy, answering a request or never exits
// idle.
func (p *Process) IdleExit() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.idleExit
}

// Pinned reports whether Pin keeps the process alive.
func (p *Process) Pinned() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pinned
}

// Pin keeps the process alive regardless of idle time.
func (p *Process) Pin(on bool) {
	p.mu.Lock()
	p.pinned = on
	p.mu.Unlock()
	p.touch()
}

// Hold keeps the process alive while the window shows a page served from
// it, and has a change of model wait (it counts as in use). It is not the
// user's pin: neither changes the other, and it ends with the process.
func (p *Process) Hold(on bool) {
	p.mu.Lock()
	changed := p.held != on
	p.held = on
	p.mu.Unlock()
	if changed {
		p.touch()
	}
}

// Held reports whether Hold keeps the process alive.
func (p *Process) Held() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.held
}

type PromptOptions struct {
	MessageID string            `json:"messageId,omitempty"`
	Mode      string            `json:"mode,omitempty"`
	Agent     json.RawMessage   `json:"agent,omitempty"`
	Source    map[string]string `json:"source,omitempty"`
}

type PromptResult struct {
	MessageID string `json:"messageId"`
	Duplicate bool   `json:"duplicate"`
	Running   bool   `json:"running"`
}

func (p *Process) PromptWith(ctx context.Context, sessionID string, blocks []any, opts PromptOptions) (PromptResult, error) {
	// Refusing a stopping process and counting the prompt happen under one
	// lock, so neither a restart in Ensure (which checks prompting) nor the
	// idle timer (which checks inflight via idleGen) can slip in between.
	p.mu.Lock()
	if p.stopping {
		p.mu.Unlock()
		return PromptResult{}, ErrRestarted
	}
	p.prompting++
	p.inflight++
	p.touchLocked()
	p.mu.Unlock()
	params := struct {
		SessionID string `json:"sessionId"`
		Blocks    []any  `json:"contentBlocks"`
		PromptOptions
	}{sessionID, blocks, opts}
	var res PromptResult
	err := p.conn.Call(ctx, "session/prompt", params, &res)
	p.mu.Lock()
	p.prompting--
	p.inflight--
	p.touchLocked()
	p.mu.Unlock()
	return res, err
}

// Prompt queues a user message on session id (created on first use).
func (p *Process) Prompt(ctx context.Context, sessionID string, blocks []any) (string, error) {
	res, err := p.PromptWith(ctx, sessionID, blocks, PromptOptions{})
	return res.MessageID, err
}

// PromptText is Prompt with one text block.
func (p *Process) PromptText(ctx context.Context, sessionID, text string) (string, error) {
	return p.Prompt(ctx, sessionID, []any{map[string]string{"type": "text", "text": text}})
}

// Wait blocks until the session is idle with no progressing descendants.
func (p *Process) Wait(ctx context.Context, sessionID string) error {
	return p.call(ctx, "session/wait", map[string]any{"sessionId": sessionID}, nil)
}

// Resume restores a persisted session into this process.
func (p *Process) Resume(ctx context.Context, sessionID string) error {
	return p.call(ctx, "session/resume", map[string]any{"sessionId": sessionID}, nil)
}

// SetWorkingDirectory sets a session's cwd (one process can serve several
// workspaces of the same profile; validation report section 2).
func (p *Process) SetWorkingDirectory(ctx context.Context, sessionID, path string) (string, error) {
	var res struct {
		Cwd string `json:"cwd"`
	}
	err := p.call(ctx, "session/working-directory/set", map[string]any{"sessionId": sessionID, "path": path}, &res)
	return res.Cwd, err
}

// Stopping reports whether Stop has begun shutting this process down.
func (p *Process) Stopping() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopping
}

// markStopping marks p as shutting down. It returns true if this call
// claimed the shutdown (caller must invoke shutdown); false if another
// caller already did (caller only waits on p.Exited()).
func (p *Process) markStopping() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopping {
		return false
	}
	p.stopping = true
	return true
}

func (p *Process) shutdown(grace time.Duration) error {
	if grace == 0 {
		grace = DefaultStopGrace
	}
	select {
	case <-p.exited:
		return nil
	default:
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	_ = p.conn.Call(ctx, "shutdown", nil, nil)
	select {
	case <-p.exited:
		return nil
	case <-ctx.Done():
		p.kill()
		<-p.exited
		return fmt.Errorf("dsh did not exit within %s; killed", grace)
	}
}

// Stop asks the runtime to shut down and kills it after grace (DefaultStopGrace when 0).
func (p *Process) Stop(grace time.Duration) error {
	if !p.markStopping() {
		<-p.exited
		return nil
	}
	return p.shutdown(grace)
}

// kill ends the runtime and its descendants, and closes our pipe ends so the
// reader stops even if a descendant that escaped the tree still holds them.
func (p *Process) kill() {
	if p.cmd.Process != nil {
		dsh.KillTree(p.cmd)
	}
	p.stdin.Close()
	p.stdout.Close()
}

// call is a request Alcove waits on; while it is out the process does not
// exit idle, and its answer counts as activity.
func (p *Process) call(ctx context.Context, method string, params, out any) error {
	p.mu.Lock()
	p.inflight++
	p.touchLocked()
	p.mu.Unlock()
	err := p.conn.Call(ctx, method, params, out)
	p.mu.Lock()
	p.inflight--
	p.touchLocked()
	p.mu.Unlock()
	return err
}

// reuse claims p for another caller of Manager.Ensure: false when p is
// stopping or its connection has ended; otherwise the use counts as
// activity, so p serves the caller for at least an idle period.
func (p *Process) reuse() bool {
	select {
	case <-p.conn.Done():
		return false
	default:
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopping {
		return false
	}
	p.touchLocked()
	return true
}

// alive reports whether p is neither stopping nor cut off.
func (p *Process) alive() bool {
	select {
	case <-p.conn.Done():
		return false
	default:
	}
	return !p.Stopping()
}

// touch restarts the idle timer unless pinned, held or a session is running.
func (p *Process) touch() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.touchLocked()
}

func (p *Process) touchLocked() {
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	p.idleGen++
	p.idleExit = time.Time{}
	if p.pinned || p.held || p.stopping || len(p.busy) > 0 || p.inflight > 0 || p.Spec.IdleTimeout < 0 {
		return
	}
	gen := p.idleGen
	p.idleExit = time.Now().Add(p.Spec.IdleTimeout)
	p.idle = time.AfterFunc(p.Spec.IdleTimeout, func() { p.idleStop(gen) })
}

// idleStop is the idle timer firing: it stops p only if nothing reset or
// dropped the timer since (Stop on a timer that already fired cannot hold
// it back), deciding under p.mu as reuse does.
func (p *Process) idleStop(gen int) {
	p.mu.Lock()
	if gen != p.idleGen || p.stopping {
		p.mu.Unlock()
		return
	}
	p.stopping = true
	p.idle = nil
	p.idleExit = time.Time{}
	p.mu.Unlock()
	_ = p.shutdown(0)
}

// Request implements jsonrpc.Handler: the SDK server sends no requests.
func (p *Process) Request(ctx context.Context, method string, params json.RawMessage) (any, error) {
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "alcove answers no runtime requests: " + method}
}

// Notify implements jsonrpc.Handler.
func (p *Process) Notify(method string, params json.RawMessage) {
	if method == "session.status" {
		var st struct {
			SessionID string `json:"sessionId"`
			Status    string `json:"status"`
		}
		if json.Unmarshal(params, &st) == nil {
			p.mu.Lock()
			key := st.SessionID
			if st.Status == "running" {
				p.busy[key] = true
			} else {
				delete(p.busy, key)
			}
			p.mu.Unlock()
		}
	}
	p.touch()
	select {
	case p.events <- Event{Method: method, Params: params}:
		p.queued.Add(1)
	default:
		// A UI that stops reading must not stall the runtime; the session
		// log on disk stays complete.
	}
}

// markDelivered records that one more notification from Events has been
// handled (the Manager calls it after OnEvent).
func (p *Process) markDelivered() {
	p.dmu.Lock()
	p.delivered++
	if p.dwake != nil {
		close(p.dwake)
		p.dwake = nil
	}
	p.dmu.Unlock()
}

// CatchUp waits until every notification the runtime sent before the call
// has been handed to the Manager's OnEvent: a call's answer (session/wait)
// is read on the connection's reader, notifications are applied on another
// goroutine. It returns early when ctx ends or the process exits.
func (p *Process) CatchUp(ctx context.Context) {
	target := p.queued.Load()
	for {
		p.dmu.Lock()
		if p.delivered >= target {
			p.dmu.Unlock()
			return
		}
		if p.dwake == nil {
			p.dwake = make(chan struct{})
		}
		wake := p.dwake
		p.dmu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return
		case <-p.exited:
			return
		}
	}
}

// tailBuffer keeps the last max bytes written.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (t *tailBuffer) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(b), nil
}

func (t *tailBuffer) Tail(lines int) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ls := strings.Split(strings.TrimRight(string(bytes.TrimSpace(t.buf)), "\n"), "\n")
	if len(ls) > lines {
		ls = ls[len(ls)-lines:]
	}
	return strings.Join(ls, "\n")
}

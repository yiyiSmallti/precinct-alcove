// Package runtime starts and stops runtime processes and talks to them
// over the Alcove runtime protocol v1 (JSON-RPC over stdio).
//
// A process is launched on demand for one profile, is ready once `initialize`
// answers (60 s budget, stderr tail shown on failure), exits after an idle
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
	"maps"
	"os"
	"os/exec"
	goruntime "runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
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

// KindIndex is the only built-in runtime kind (ADR 0009).
const KindIndex = "index"

// NormalizeKind maps "" to KindIndex.
func NormalizeKind(kind string) string {
	if kind == "" {
		return KindIndex
	}
	return kind
}

// LaunchSpec says what to start.
type LaunchSpec struct {
	Workspace       string // desktop task owner, empty for local-only launches
	RouteGeneration string // optional plugin route generation for runtime.ensure
	Kind            string // "" defaults to Index; other kinds are plugin providers
	Plugin          string // what registered Kind, "" for the built-in runtime
	Profile         string
	Node            string // host-owned Node executable
	DataDir         string // host-owned Alcove data directory
	RuntimeModules  string // host-owned node_modules
	// Mode comes from the registered provider; native excludes plugin roots.
	Mode string
	// Command is required for every runtime; Args are passed unchanged.
	Command string
	Args    []string
	// Cwd is the workspace directory the process belongs to.
	Cwd string
	// Dir is the process working directory and the default session cwd;
	// "" is Cwd. A task worktree's process runs in the worktree while
	// Cwd keeps it grouped under the workspace.
	Dir string
	// Worktree is the task worktree name; "" is the workspace itself.
	Worktree  string
	BotMemory BotMemoryPolicy
	// Session gives one task a process of its own (Key.Session).
	Session string
	// Env holds KEY=VALUE pairs injected into this process only: API keys
	// resolved from the keychain, bridge endpoint and token, and whatever
	// launch hooks add. Never written to disk.
	Env []string
	// HostEnv holds environment computed by Alcove, applied after plugin Env.
	// ALCOVE_PLUGIN_PACKAGES is accepted only here; native excludes package
	// and skill roots even when supplied here. Node, data, modules and profile
	// always come from the dedicated fields above.
	HostEnv []string
	// ClearProxyEnv removes inherited proxies before applying Env. Native leaves it false.
	ClearProxyEnv bool
	// Provider and Model select the SDK route at initialize.
	Provider, Model string
	// Pick names the model when the tasks chose it themselves rather than
	// follow the settings; "" follows them.
	Pick string
	// ReasoningEffort is optional.
	ReasoningEffort string
	// Owner records whose route this launch uses (the workspace owner, or
	// empty for the personal credential). Launch ignores it; callers
	// compare it to catch a runtime started before an ownership change.
	Owner string
	// ReadOnly records the effective organization policy enforced by this
	// process's launch environment. A policy change requires a new process.
	ReadOnly bool
	// PermissionMax is the organization's cap on an Index process's
	// session modes (ALCOVE_PERMISSION_MAX); "" is none.
	PermissionMax string
	// Permission is the tier its tasks run at (ADR 0018), set in its
	// environment as ALCOVE_PERMISSION; "" is permission.Workspace.
	Permission string
	// Credential records the credential the route came from; Launch ignores
	// it, callers compare it: two custom endpoints can share route and model.
	Credential string
	// ChatGPTCredential is set by the host for a personal Index main or tool model.
	ChatGPTCredential string
	// ZCodeCredential is set by the host for a personal Index ZCode 4.0 PAT main or tool model.
	ZCodeCredential string
	// Tuning records the settings the launch was made with besides the
	// route (reasoning effort, compaction, SOUL hash); Launch ignores it,
	// callers compare it to restart a runtime the user retuned.
	Tuning string
	// Redact masks secrets in logs read back from this launch (stderr and
	// launch errors). Nil means only proxy addresses are masked.
	Redact func(string) string `json:"-"`
	// Bridge, when set, lets the alcove-bridge bundle in this process connect
	// back for approvals and questions.
	Bridge       *Bridge `json:"-"`
	ReadyTimeout time.Duration
	IdleTimeout  time.Duration // <0 disables idle exit
	// OnCleanup runs after the process exits (e.g. removing temporary soul file).
	OnCleanup func() `json:"-"`
	// OnStarted gets the process's pid as soon as it started, before it
	// answered initialize.
	OnStarted func(pid int) `json:"-"`
}

// Event is one notification from the runtime.
type Event struct {
	Method string          // session.event, session.status, subagent.started, subagent.finished; session.live from the bridge
	Params json.RawMessage // raw payload
}

// Process is a running runtime.
type Process struct {
	remote *taskClient
	Spec   LaunchSpec
	// ID names this launch (bridge token target, audit records).
	ID string
	// Started is when the runtime became ready.
	Started time.Time

	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	conn     *jsonrpc.Conn
	stderr   *tailBuffer
	events   chan Event
	killed   chan struct{} // releases a reader waiting to deliver a durable event
	killOnce sync.Once
	treeOnce sync.Once

	mu     sync.Mutex
	pinned bool
	// held: the window shows a page a plugin serves from this process
	// (Hold). Apart from pinned, which is the user's own choice.
	held      bool
	prompting int             // session/prompt requests awaiting acknowledgement
	busy      map[string]bool // sessions currently running
	worked    map[string]bool // sessions that ran a turn in this process
	inflight  int             // requests Alcove is waiting on (prompts included)
	idle      *time.Timer
	idleGen   int       // bumps whenever the idle timer is reset or dropped
	idleExit  time.Time // when the idle timer fires
	stopping  bool
	detached  map[int]string // descendants outside the process group, pid to start time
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
var ErrNotReady = errors.New("runtime did not become ready")

// NotReady says why a launch is ErrNotReady. ExitCode is the runtime's own
// exit status, or -1 when it was still running and was ended; Stderr is the
// last of what it wrote.
type NotReady struct {
	Cause    string
	ExitCode int
	Stderr   string
}

func (e *NotReady) Error() string {
	s := e.Hint() + " · " + ErrNotReady.Error() + ": " + e.Cause
	if e.ExitCode >= 0 {
		s += fmt.Sprintf("; exit status %d", e.ExitCode)
	}
	return s + "; stderr: " + e.Stderr
}

func (e *NotReady) Unwrap() error { return ErrNotReady }

// Launch starts the runtime process for spec and waits until it is ready.
func Launch(ctx context.Context, spec LaunchSpec) (*Process, error) {
	spec.Kind = NormalizeKind(spec.Kind)
	if spec.ReadyTimeout == 0 {
		spec.ReadyTimeout = DefaultReadyTimeout
	}
	if spec.IdleTimeout == 0 {
		spec.IdleTimeout = DefaultIdleTimeout
	}
	if spec.Command == "" {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, errors.New("runtime command is required")
	}
	cmd, err := runtimeCommand(spec)
	if err != nil {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, err
	}
	cmd.Dir = spec.Dir
	if cmd.Dir == "" {
		cmd.Dir = spec.Cwd
	}
	// Own process group, so a kill also ends tool subprocesses; and bound the
	// wait for stderr a stray descendant may still hold.
	proctree.OwnProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	id := randomID()
	cmd.Env = launchEnv(spec)
	started := false
	if spec.Bridge != nil {
		if err := spec.Bridge.bindTaskBrowser(id, spec); err != nil {
			if spec.OnCleanup != nil {
				spec.OnCleanup()
			}
			return nil, err
		}
		cmd.Env = append(cmd.Env, spec.Bridge.launchEnv(id)...)
		defer func() {
			if !started {
				spec.Bridge.revoke(id)
			}
		}()
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, err
	}
	// Own the read end independently of Wait. A child can inherit stdout
	// after its parent crashes; waiting for EOF before Wait would then
	// deadlock the watcher and prevent the group from being reaped.
	stdout, writer, err := os.Pipe()
	if err != nil {
		stdin.Close()
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, err
	}
	cmd.Stdout = writer
	p := &Process{
		Spec: spec, ID: id, cmd: cmd, stdin: stdin, stdout: stdout,
		stderr: &tailBuffer{max: 16 << 10},
		events: make(chan Event, 1024),
		killed: make(chan struct{}),
		busy:   map[string]bool{},
		exited: make(chan struct{}),
	}
	cmd.Stderr = p.stderr
	if err := proctree.StartContained(cmd); err != nil {
		writer.Close()
		stdout.Close()
		stdin.Close()
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, launchFailure(cmd.Dir, err)
	}
	started = true
	writer.Close()
	if spec.OnStarted != nil {
		spec.OnStarted(cmd.Process.Pid)
	}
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
		p.exitErr = cmd.Wait()
		// End what the runtime left running (tool subprocesses), and on Windows
		// release its job object.
		p.endTree()
		p.endDetached()
		// Drain final records before OnExit. Bound the wait even when an
		// escaped child inherited the pipe or the consumer stopped reading.
		select {
		case <-p.conn.Done():
		case <-time.After(DefaultStopGrace):
			p.kill()
			<-p.conn.Done()
		}
		stdout.Close()
		p.mu.Lock()
		if p.idle != nil {
			p.idle.Stop()
		}
		p.mu.Unlock()
		if spec.Bridge != nil {
			spec.Bridge.revoke(id)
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
		ServerInfo struct {
			Name, Version string
			IsolatedTask  bool
		} `json:"serverInfo"`
	}
	if err := p.conn.Call(rctx, "initialize", params, &res); err != nil {
		p.kill()
		<-p.exited
		cause := netproxy.Redact(err.Error())
		if spec.Redact != nil {
			cause = spec.Redact(cause)
		}
		return nil, &NotReady{Cause: cause, ExitCode: cmd.ProcessState.ExitCode(), Stderr: p.Stderr(10)}
	}
	if spec.BotMemory.TaskHome != "" && !res.ServerInfo.IsolatedTask {
		p.kill()
		<-p.exited
		return nil, errors.New("内置 Index 不支持任务隔离，请更新 Alcove")
	}
	p.Started = time.Now()
	p.touch()
	return p, nil
}

// launchEnv removes inherited profile roots and applies host values last.
// Keys are replaced case-insensitively only on Windows, where the environment
// is case-insensitive; elsewhere HTTP_PROXY and http_proxy are distinct twins.
func launchEnv(spec LaunchSpec) []string {
	var env []string
	// Names fold case only on Windows, so HTTP_PROXY and http_proxy both
	// survive elsewhere; host-owned ALCOVE_* names are reserved in any case.
	same := func(a, b string) bool {
		if goruntime.GOOS == "windows" || len(b) >= 7 && strings.EqualFold(b[:7], "ALCOVE_") {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	add := func(kv string) {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			return
		}
		for i := len(env) - 1; i >= 0; i-- {
			k, _, _ := strings.Cut(env[i], "=")
			if same(k, key) {
				env = append(env[:i], env[i+1:]...)
			}
		}
		env = append(env, kv)
	}
	roots := func(key string) bool {
		return strings.EqualFold(key, "ALCOVE_PLUGIN_PACKAGES") || strings.EqualFold(key, "ALCOVE_PLUGIN_SKILL_DIRS") ||
			strings.EqualFold(key, "ALCOVE_PLUGIN_READ_DIRS")
	}
	base := os.Environ()
	if home := spec.BotMemory.TaskHome; home != "" {
		base = []string{"HOME=" + home, "TMPDIR=" + home, "TMP=" + home, "TEMP=" + home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin", "LANG=en_US.UTF-8"}
	}
	if spec.ClearProxyEnv {
		base = netproxy.Strip(base)
	}
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if !roots(key) && !botMemoryEnv(key) {
			add(kv)
		}
	}
	for _, kv := range spec.Env {
		key, _, _ := strings.Cut(kv, "=")
		// The package roots a native executor may read are the host's
		// alone; so is every root of a native one (a provider's own value
		// must not reach it).
		if botMemoryEnv(key) || strings.EqualFold(key, "ALCOVE_PLUGIN_PACKAGES") || strings.EqualFold(key, "ALCOVE_PLUGIN_READ_DIRS") || (spec.Mode == "native" && roots(key)) {
			continue
		}
		add(kv)
	}
	for _, kv := range spec.HostEnv {
		key, _, _ := strings.Cut(kv, "=")
		// A native executor gets the enabled plugins' skill folders and their
		// packages to read (Charter ADR 0011 决定 7), never the package list
		// a managed runtime loads plugins from.
		if !botMemoryEnv(key) && (spec.Mode != "native" || !strings.EqualFold(key, "ALCOVE_PLUGIN_PACKAGES")) {
			add(kv)
		}
	}
	if spec.BotMemory.Enabled() {
		for _, kv := range spec.BotMemory.env() {
			add(kv)
		}
		if spec.Kind != KindIndex && (goruntime.GOOS == "darwin" || goruntime.GOOS == "linux") {
			add(memoryOSEnv + "=1")
		}
	}
	for _, kv := range []string{
		"ALCOVE_NODE=" + spec.Node,
		"ALCOVE_DATA_DIR=" + spec.DataDir,
		"ALCOVE_RUNTIME_MODULES=" + spec.RuntimeModules,
		"ALCOVE_PROFILE=" + spec.Profile,
	} {
		add(kv)
	}
	return env
}

// Events delivers runtime notifications in order; closed when the process exits.
func (p *Process) Events() <-chan Event { return p.events }

// Exited is closed when the process has exited.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// ExitErr is the process's exit error once Exited is closed.
func (p *Process) ExitErr() error { return p.exitErr }

// Stderr returns the last lines the runtime wrote to stderr.
func (p *Process) Stderr(lines int) string {
	out := netproxy.Redact(p.stderr.Tail(lines))
	if p.Spec.Redact != nil {
		return p.Spec.Redact(out)
	}
	return out
}

// Busy reports whether a session of the process is running.
func (p *Process) Busy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.busy) > 0
}

// Running lists the sessions of the process that are running, sorted.
func (p *Process) Running() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.busy) == 0 {
		return nil
	}
	out := make([]string, 0, len(p.busy))
	for id := range p.busy {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Worked lists the sessions that ran a turn in this process, running or
// not: the ones it holds open.
func (p *Process) Worked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Sorted(maps.Keys(p.worked))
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
	// PermissionMode is an Index session's permission mode (Alcove's mode
	// picker), from this prompt on; "" leaves the session's as it is.
	PermissionMode string `json:"permissionMode,omitempty"`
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
	err := p.link().Call(ctx, "session/prompt", params, &res)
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

// PromptMode is PromptText carrying the session's permission mode; "" is
// PromptText.
func (p *Process) PromptMode(ctx context.Context, sessionID, text, mode string) (string, error) {
	res, err := p.PromptWith(ctx, sessionID, []any{map[string]string{"type": "text", "text": text}}, PromptOptions{PermissionMode: mode})
	return res.MessageID, err
}

// SetPermissionMode switches an Index session's permission mode now: it
// applies from the session's next tool call, mid-turn included. A runtime
// without modes ignores it.
func (p *Process) SetPermissionMode(ctx context.Context, sessionID, mode string) error {
	err := p.call(ctx, "session/permission-mode/set", map[string]any{"sessionId": sessionID, "mode": mode}, nil)
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) && rpcErr.Code == jsonrpc.CodeMethodNotFound {
		return nil
	}
	return err
}

// Wait blocks until the session is idle with no progressing descendants.
func (p *Process) Wait(ctx context.Context, sessionID string) error {
	return p.call(ctx, "session/wait", map[string]any{"sessionId": sessionID}, nil)
}

// Resume restores a persisted session into this process.
func (p *Process) Resume(ctx context.Context, sessionID string) error {
	return p.call(ctx, "session/resume", map[string]any{"sessionId": sessionID}, nil)
}

// ResumeAgent restores a session and tells the agent's own session id
// behind it (runtime protocol v1, optional fields): with agentSessionID
// set, the runtime first takes that agent session for sessionID, so the
// next prompt resumes it (ADR 0014 决定 6). The answer's agentSessionId is
// "" from a runtime that does not tell it.
func (p *Process) ResumeAgent(ctx context.Context, sessionID, agentSessionID string) (string, error) {
	params := map[string]any{"sessionId": sessionID}
	if agentSessionID != "" {
		params["agentSessionId"] = agentSessionID
	}
	var res struct {
		AgentSessionID string `json:"agentSessionId"`
	}
	err := p.call(ctx, "session/resume", params, &res)
	return res.AgentSessionID, err
}

// Release makes the runtime let go of the agent's session behind
// sessionID (session/release): its process for it ends, and a later
// prompt resumes it again from what the agent saved, so that another
// process (the user's terminal) may hold it meanwhile.
func (p *Process) Release(ctx context.Context, sessionID string) error {
	return p.call(ctx, "session/release", map[string]any{"sessionId": sessionID}, nil)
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
	p.captureDetached()
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	method := "shutdown"
	if p.remote != nil {
		method = "task.stop"
	}
	_ = p.link().Call(ctx, method, nil, nil)
	select {
	case <-p.exited:
		return nil
	case <-ctx.Done():
		p.kill()
		<-p.exited
		return fmt.Errorf("runtime did not exit within %s; killed", grace)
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

func (p *Process) endTree() {
	p.treeOnce.Do(func() { proctree.EndContained(p.cmd) })
}

// kill ends the runtime and its descendants, and closes our pipe ends so the
// reader stops even if a descendant that escaped the tree still holds them.
func (p *Process) kill() {
	p.killOnce.Do(func() {
		close(p.killed)
		if p.remote != nil {
			p.remote.kill()
			return
		}
		if p.cmd.Process != nil {
			p.endTree()
		}
		p.stdin.Close()
		p.stdout.Close()
	})
}

// call is a request Alcove waits on; while it is out the process does not
// exit idle, and its answer counts as activity.
func (p *Process) call(ctx context.Context, method string, params, out any) error {
	p.mu.Lock()
	p.inflight++
	p.touchLocked()
	p.mu.Unlock()
	err := p.link().Call(ctx, method, params, out)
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
	case <-p.link().Done():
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
	case <-p.link().Done():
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

// SetIdleTimeout changes how long p may sit idle (0 the default, below 0
// forever), counted anew from now if the limit is another one.
func (p *Process) SetIdleTimeout(d time.Duration) {
	if d == 0 {
		d = DefaultIdleTimeout
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Spec.IdleTimeout != d {
		p.Spec.IdleTimeout = d
		p.touchLocked()
	}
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

// preview reports only deltas replaced by a final message.
// Unknown notifications, and in particular turn/end, must survive a burst.
func preview(method string, params json.RawMessage) bool {
	if method != "session.event" {
		return false
	}
	var env struct {
		Event struct{ Type string }
	}
	return json.Unmarshal(params, &env) == nil && env.Event.Type == "assistant/live-chunk"
}

// Notify implements jsonrpc.Handler.
func (p *Process) Notify(method string, params json.RawMessage) {
	var st struct {
		SessionID string `json:"sessionId"`
		Status    string `json:"status"`
	}
	if method == "session.status" && json.Unmarshal(params, &st) == nil {
		// Invalidate the previous idle timer under the same lock as the
		// transition to running. Its callback may already be waiting.
		p.mu.Lock()
		if st.Status == "running" {
			p.busy[st.SessionID] = true
			if p.worked == nil {
				p.worked = map[string]bool{}
			}
			p.worked[st.SessionID] = true
		} else {
			delete(p.busy, st.SessionID)
		}
		p.touchLocked()
		p.mu.Unlock()
	} else {
		p.touch()
	}
	// Reserve room for the turn's final events even when the consumer is
	// behind by thousands of tokens. If durable events alone fill the
	// buffer, apply backpressure in wire order. Forced shutdown must still
	// unblock Serve (which closes conn.Done before the process is reaped).
	if len(p.events) >= cap(p.events)-min(64, cap(p.events)/2) && preview(method, params) {
		return
	}
	select {
	case p.events <- Event{Method: method, Params: params}:
		p.queued.Add(1)
	case <-p.killed:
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

// Pid is the runtime process's id, 0 before it started.
func (p *Process) Pid() int {
	if p.remote != nil {
		return p.remote.pid
	}
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

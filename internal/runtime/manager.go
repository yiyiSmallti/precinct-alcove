package runtime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
)

// ErrLocalDisabled is returned while policy executors.local.enabled is false
// (PRD F7): no entry point may start a runtime.
var ErrLocalDisabled = errors.New("local execution is disabled by policy")

// ErrRestarted is returned by Ensure when a concurrent Stop invalidated the
// launch that was in flight.
var ErrRestarted = errors.New("runtime stopped while starting")

// BusyRestart is a runtime that must restart on a new spec (a model route,
// the workspace's plugin packages, the organisation's permission cap or its
// read-only policy changed) while its tasks still run: the launch waits for
// it rather than failing, so the error carries the runtime to wait for.
type BusyRestart struct {
	Proc *Process
	Why  string
}

func (e *BusyRestart) Error() string { return e.Why }

// Occupants are the sessions running on the runtime that must be waited for.
func (e *BusyRestart) Occupants() []string {
	if e.Proc == nil {
		return nil
	}
	return e.Proc.Running()
}

type startState struct {
	done    chan struct{}
	stopped bool
}

// Key identifies one runtime: a profile and runtime kind run in a directory.
// Workspaces may have one per Kind (ADR 0005, ADR 0007); plugins with
// background ensure their own profile.
type Key struct {
	Profile string
	Cwd     string
	Kind    string // "" normalizes to KindIndex
	// Worktree is the task worktree name; "" is the workspace directory
	// itself. Cwd stays the workspace directory either way, so
	// StopWorkspace still stops every process of the workspace.
	Worktree string
	// Permission is the tier the process runs its tasks at (ADR 0018); ""
	// is permission.Workspace, the default. A task at another tier gets a
	// process of its own.
	Permission string `json:",omitempty"`
	BotMemory  bool   `json:",omitempty"`
	// Pick is the model a task was started with (LaunchSpec.Pick); such a
	// task's process is its own, as one at another tier is.
	Pick string `json:",omitempty"`
	// Session names the one task a process of its own was started for; ""
	// is a process the workspace's tasks share.
	Session string `json:",omitempty"`
}

func (spec LaunchSpec) Key() Key {
	return Key{Profile: spec.Profile, Cwd: spec.Cwd, Kind: spec.Kind, Worktree: spec.Worktree, Permission: spec.Permission, BotMemory: spec.BotMemory.Enabled(), Pick: spec.Pick, Session: spec.Session}.norm()
}

func (k Key) norm() Key {
	k.Kind = NormalizeKind(k.Kind)
	if permission.Norm(k.Permission) == permission.Workspace {
		k.Permission = ""
	}
	return k
}

// ProviderSpec describes how to launch a runtime registered by a
// plugin (ADR 0007).
type ProviderSpec struct {
	Kind    string
	Title   string
	Plugin  string
	Command string
	Args    []string
	Env     []string
	// Mode is "managed" (default) or "native": native runtimes launch
	// without SOUL, personal context, credentials and launch-hook
	// variables (ADR 0008 决定 7).
	Mode string
	// ReadOnly declares the adapter enforces read-only when launched
	// with ALCOVE_READ_ONLY=1, so it may run in an org workspace during
	// its read-only period.
	ReadOnly bool
	// Permissions are the tiers besides workspace and read-only the adapter
	// keeps to under ALCOVE_PERMISSION (ADR 0018): ask, full.
	Permissions []string
}

// ProviderInfo describes one selectable runtime for the UI.
type ProviderInfo struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Builtin bool   `json:"builtin"`
	Plugin  string `json:"plugin,omitempty"`
	Ready   bool   `json:"ready"`
	Mode    string `json:"mode,omitempty"` // "" or "managed"; "native" shows 本机
	// ReadOnly declares the runtime enforces read-only under
	// ALCOVE_READ_ONLY=1, so it may run in an org read-only period.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// Manager starts runtimes on demand and keeps at most one per Key.
type Manager struct {
	// Background reaches the owner of tasks that outlive the window.
	Background TaskDial
	// Adopt checks a process found in Background before its events and
	// requests reach the window; nil accepts every one (see RestoreTasks).
	Adopt     func(context.Context, *Process) error
	restoreMu sync.Mutex
	// Ledger records the runtime processes running, for the next start to
	// end the ones a crash left behind; nil keeps none.
	Ledger *Ledger
	// ending counts the processes whose end the ledger has yet to record.
	ending         sync.WaitGroup
	Node           string
	DataDir        string
	IndexBin       string
	RuntimeModules string
	IndexHome      string
	Bridge         *Bridge
	// LocalEnabled reports policy executors.local.enabled; nil means enabled.
	LocalEnabled func() bool
	// OnEvent receives every runtime notification; nil drops them.
	OnEvent func(runtimeID string, e Event)
	// OnExit is called when a runtime exits, idle or not.
	OnExit func(k Key, runtimeID string, err error)
	// OnProvidersChanged is called when a plugin registers or unregisters a
	// runtime provider.
	OnProvidersChanged func()

	mu        sync.Mutex
	crashes   map[Key][]time.Time
	procs     map[Key]*Process
	starting  map[Key]*startState
	pinned    map[Key]bool
	providers map[string]ProviderSpec
	// watching holds, for each process watched, what closes when its
	// watcher returned: OnExit ran (it saves the process's transcripts).
	watching map[*Process]chan struct{}
}

// Info describes a running runtime for the runtime panel.
type Info struct {
	Key
	ID      string
	Started time.Time
	Pinned  bool
	// Held is set while the window shows a page served from the runtime
	// (Process.Hold): it stays up, as if pinned, until the page goes.
	Held bool
	// Busy is set while a session (or a subagent's) is running.
	Busy bool
	// Running lists the sessions (subagents' included) that are running,
	// so a client that missed their status can tell which have stopped.
	Running []string `json:",omitempty"`
	// Worked lists those that ran a turn in it, running or not.
	Worked []string `json:"-"`
	// IdleExit is when the runtime exits if left idle; zero while it is
	// pinned, held or busy.
	IdleExit time.Time
}

// RegisterProvider registers or updates a plugin-contributed runtime.
func (m *Manager) RegisterProvider(spec ProviderSpec) error {
	kind := NormalizeKind(spec.Kind)
	if kind == KindIndex {
		return fmt.Errorf("runtime kind %q is reserved by Alcove", kind)
	}
	// Legacy tasks and their credentials must only reach the dsh package.
	// The app also verifies the installed package and its signing identity.
	if kind == "dsh" && spec.Plugin != "@precinct/dsh" {
		return fmt.Errorf("runtime kind %q is reserved for plugin @precinct/dsh", kind)
	}
	if _, err := os.Stat(spec.Command); err != nil {
		return fmt.Errorf("runtime command %q is not accessible: %w", spec.Command, err)
	}
	if spec.Title == "" {
		spec.Title = kind
	}
	if spec.Mode == "" {
		spec.Mode = "managed"
	}
	if spec.Mode != "managed" && spec.Mode != "native" {
		return fmt.Errorf("runtime mode %q is not managed or native", spec.Mode)
	}
	spec.Kind = kind
	m.mu.Lock()
	if m.providers == nil {
		m.providers = map[string]ProviderSpec{}
	}
	if cur, ok := m.providers[kind]; ok && cur.Plugin != spec.Plugin {
		m.mu.Unlock()
		return fmt.Errorf("runtime kind %q is already registered by %s", kind, cur.Plugin)
	}
	m.providers[kind] = spec
	cb := m.OnProvidersChanged
	m.mu.Unlock()
	if cb != nil {
		cb()
	}
	return nil
}

// UnregisterProvider removes a plugin's runtime registration (all of plugin's
// registrations when kind is "") and stops any running processes of that kind.
func (m *Manager) UnregisterProvider(plugin, kind string) error {
	m.mu.Lock()
	var removed []string
	for k, sp := range m.providers {
		if kind != "" && k != kind {
			continue
		}
		if sp.Plugin != plugin {
			if kind != "" {
				m.mu.Unlock()
				return fmt.Errorf("runtime kind %q belongs to %s", kind, sp.Plugin)
			}
			continue
		}
		delete(m.providers, k)
		removed = append(removed, k)
	}
	cb := m.OnProvidersChanged
	m.mu.Unlock()
	for _, rk := range removed {
		m.StopKind(rk)
	}
	if len(removed) > 0 && cb != nil {
		cb()
	}
	return nil
}

// Provider returns the registered plugin runtime spec for kind, if any.
func (m *Manager) Provider(kind string) (ProviderSpec, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sp, ok := m.providers[kind]
	return sp, ok
}

// Providers lists built-in and registered plugin runtimes in display order.
func (m *Manager) Providers() []ProviderInfo {
	indexReady := false
	if m.IndexBin != "" {
		if st, err := os.Stat(m.IndexBin); err == nil && !st.IsDir() {
			indexReady = true
		}
	}
	out := []ProviderInfo{
		{Kind: KindIndex, Title: "Index", Builtin: true, Ready: indexReady, ReadOnly: true},
	}
	m.mu.Lock()
	extra := make([]ProviderInfo, 0, len(m.providers))
	for _, sp := range m.providers {
		extra = append(extra, ProviderInfo{
			Kind: sp.Kind, Title: sp.Title, Plugin: sp.Plugin, Ready: true, Mode: sp.Mode, ReadOnly: sp.ReadOnly,
		})
	}
	m.mu.Unlock()
	sort.Slice(extra, func(i, j int) bool { return extra[i].Kind < extra[j].Kind })
	return append(out, extra...)
}

// Pin keeps the runtime for k up however long it is idle, now and each
// time it is started again, until unpinned (PRD 3.5).
func (m *Manager) Pin(k Key, on bool) {
	k = k.norm()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pinned == nil {
		m.pinned = map[Key]bool{}
	}
	if on {
		m.pinned[k] = true
	} else {
		delete(m.pinned, k)
	}
	if p := m.procs[k]; p != nil {
		p.Pin(on)
	}
}

// ByID is the running runtime with id, nil when none.
func (m *Manager) ByID(id string) *Process {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.procs {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// PinnedKeys lists the keys Pin keeps up.
func (m *Manager) PinnedKeys() []Key {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Key, 0, len(m.pinned))
	for k := range m.pinned {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]) < fmt.Sprint(out[j]) })
	return out
}

// Ensure returns the runtime for spec's profile, cwd and kind, starting it if
// needed. Concurrent calls for the same Key share one start.
func (m *Manager) Ensure(ctx context.Context, spec LaunchSpec) (*Process, error) {
	if m.LocalEnabled != nil && !m.LocalEnabled() {
		if spec.OnCleanup != nil {
			spec.OnCleanup()
		}
		return nil, ErrLocalDisabled
	}
	spec.Kind = NormalizeKind(spec.Kind)
	k := spec.Key()
	rejoins := 0
	for {
		m.mu.Lock()
		if m.procs == nil {
			m.procs, m.starting = map[Key]*Process{}, map[Key]*startState{}
		}
		if p := m.procs[k]; p != nil {
			select {
			case <-p.Exited():
				// Stopped or crashed, and watch has not evicted it yet.
				delete(m.procs, k)
			default:
				// Check at reuse, including after waiting for a concurrent
				// launch. The process environment cannot change in place.
				// Only a live process is restarted here; one that is stopping
				// or cut off is waited out below, as reuse refuses it.
				routeChanged := p.Spec.RouteGeneration != spec.RouteGeneration
				packagesChanged := p.Spec.Mode != "native" && hostPluginPackages(p.Spec.HostEnv) != hostPluginPackages(spec.HostEnv)
				capChanged := p.Spec.PermissionMax != spec.PermissionMax
				if !p.Spec.BotMemory.equal(spec.BotMemory) {
					m.mu.Unlock()
					_ = p.Stop(0)
					continue
				}
				if (routeChanged || packagesChanged || capChanged || p.Spec.ReadOnly != spec.ReadOnly) && p.alive() {
					p.mu.Lock()
					if len(p.busy) != 0 || p.held || p.prompting != 0 {
						p.mu.Unlock()
						m.mu.Unlock()
						if spec.OnCleanup != nil {
							spec.OnCleanup()
						}
						if routeChanged {
							return nil, &BusyRestart{Proc: p, Why: "模型路由已变更，等待旧运行时空闲后重试"}
						}
						if packagesChanged {
							return nil, &BusyRestart{Proc: p, Why: "工作区插件包已变更，请在当前任务结束并关闭占用运行时的页面后重试"}
						}
						if capChanged && p.Spec.ReadOnly == spec.ReadOnly {
							return nil, &BusyRestart{Proc: p, Why: "组织的权限上限已变更，请在当前任务结束并关闭占用运行时的页面后重试"}
						}
						return nil, &BusyRestart{Proc: p, Why: "工作区只读策略已变更，请在当前任务结束并关闭占用运行时的页面后重试"}
					}
					first := !p.stopping
					p.stopping = true
					p.mu.Unlock()
					m.mu.Unlock()
					if first {
						_ = p.shutdown(0)
					} else {
						<-p.Exited()
					}
					continue
				}
				relinked := p.relinked()
				if !p.reuse() {
					// Stopping, about to exit idle, or its connection
					// ended: wait for it to go, then start a new one. A
					// background process may come back instead.
					m.mu.Unlock()
					select {
					case <-p.Exited():
					case <-relinked:
					case <-ctx.Done():
						if spec.OnCleanup != nil {
							spec.OnCleanup()
						}
						return nil, ctx.Err()
					}
					continue
				}
				m.mu.Unlock()
				if spec.OnCleanup != nil {
					spec.OnCleanup()
				}
				return p, nil
			}
		}
		st, busy := m.starting[k]
		if !busy {
			spec.Mode = "managed"
			if spec.Kind != KindIndex {
				sp, ok := m.providers[spec.Kind]
				if !ok {
					m.mu.Unlock()
					if spec.OnCleanup != nil {
						spec.OnCleanup()
					}
					return nil, fmt.Errorf("运行时 %q 未安装或尚未就绪，请在插件设置中安装或检查后再试", spec.Kind)
				}
				spec.Plugin = sp.Plugin
				spec.Command = sp.Command
				spec.Args = append([]string(nil), sp.Args...)
				spec.Mode = sp.Mode
			}
			st = &startState{done: make(chan struct{})}
			m.starting[k] = st
			m.mu.Unlock()
			if spec.Bridge == nil {
				spec.Bridge = m.Bridge
			}
			spec.Node = m.Node
			spec.DataDir = m.DataDir
			spec.RuntimeModules = m.RuntimeModules
			startedPid := 0
			spec.OnStarted = func(pid int) { startedPid = pid; m.Ledger.Started(pid, spec.Command) }
			launch := Launch
			if spec.Workspace != "" && m.Background != nil {
				launch = m.launchTask
			}
			p, err := launch(ctx, spec)
			if err != nil && startedPid > 0 {
				m.Ledger.Ended(startedPid)
			}
			var revoked, stopped bool
			m.mu.Lock()
			stopped = st.stopped
			if err == nil {
				if spec.Kind != KindIndex {
					if _, ok := m.providers[spec.Kind]; !ok {
						revoked = true
					}
				}
				if pid := p.Pid(); pid > 0 && p.remote == nil {
					m.ending.Add(1)
					go func() { defer m.ending.Done(); <-p.Exited(); m.Ledger.Ended(pid) }()
				}
				if !revoked && !stopped {
					m.procs[k] = p
					if m.pinned[k] {
						p.Pin(true)
					}
				}
			}
			// A start that is to be dropped stays in m.starting until its
			// process has exited, so a Stop or StopAll meanwhile waits for it.
			drop := err == nil && (revoked || stopped)
			if !drop {
				delete(m.starting, k)
			}
			m.mu.Unlock()
			if revoked || stopped {
				if drop {
					_ = p.Stop(DefaultStopGrace)
					<-p.Exited()
					m.mu.Lock()
					delete(m.starting, k)
					m.mu.Unlock()
				}
				close(st.done)
				if revoked {
					return nil, fmt.Errorf("运行时 %q 已停用", spec.Kind)
				}
				return nil, ErrRestarted
			}
			close(st.done)
			if rpcCode(err) == codeTaskRunning {
				// It went on without a window and has not been taken back
				// yet: take it back now rather than refuse the message.
				if rejoins++; rejoins <= 3 {
					rerr := m.RestoreTasks(ctx)
					if rerr == nil || m.Get(k) != nil {
						continue
					}
					err = fmt.Errorf("任务仍在后台运行，暂时接不回来：%w", rerr)
				}
				if spec.OnCleanup != nil {
					spec.OnCleanup()
				}
			}
			if err != nil {
				return nil, err
			}
			m.goWatch(k, p)
			return p, nil
		}
		m.mu.Unlock()
		select {
		case <-st.done:
		case <-ctx.Done():
			if spec.OnCleanup != nil {
				spec.OnCleanup()
			}
			return nil, ctx.Err()
		}
	}
}

// Match launchEnv's case-insensitive, last-value-wins environment handling.
func hostPluginPackages(env []string) string {
	for i := len(env) - 1; i >= 0; i-- {
		key, value, ok := strings.Cut(env[i], "=")
		if ok && strings.EqualFold(key, "ALCOVE_PLUGIN_PACKAGES") {
			return value
		}
	}
	return ""
}

// goWatch watches p until it exited and OnExit ran, for StopAll to wait on.
func (m *Manager) goWatch(k Key, p *Process) {
	done := make(chan struct{})
	m.mu.Lock()
	if m.watching == nil {
		m.watching = map[*Process]chan struct{}{}
	}
	m.watching[p] = done
	m.mu.Unlock()
	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.watching, p)
			m.mu.Unlock()
			close(done)
		}()
		m.watch(k, p)
	}()
}

func (m *Manager) watch(k Key, p *Process) {
	for e := range p.Events() {
		if m.OnEvent != nil {
			m.OnEvent(p.ID, e)
		}
		p.markDelivered()
	}
	<-p.Exited()
	m.mu.Lock()
	current := m.procs[k] == p
	if current {
		delete(m.procs, k)
	}
	if p.remote != nil && p.remote.isDetached() {
		m.mu.Unlock()
		return
	}
	p.mu.Lock()
	cut, asked := len(p.busy), p.stopping
	p.mu.Unlock()
	err := p.ExitErr()
	if current && !asked && p.Spec.Mode != "native" && m.OnExit != nil {
		crash := m.crashLocked(k, time.Now(), err)
		crash.Detail = exitDetail(err, p.Stderr(20))
		err = crash
	}
	m.mu.Unlock()
	if cut > 0 || p.ExitErr() != nil && !asked {
		// Whatever cut a turn off must be found afterwards.
		log.Printf("runtime %s (%s) exited: %v; asked to: %t; turns cut off: %d; stderr: %s", k.Kind, k.Cwd, p.ExitErr(), asked, cut, p.Stderr(10))
	}
	if m.OnExit != nil {
		m.OnExit(k, p.ID, err)
	}
}

// Get returns the running runtime for k, or nil.
func (m *Manager) Get(k Key) *Process {
	k = k.norm()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.procs[k]
}

// List returns running runtimes ordered by profile, kind, then directory.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.procs))
	for k, p := range m.procs {
		out = append(out, Info{Key: k, ID: p.ID, Started: p.Started, Pinned: p.Pinned(), Held: p.Held(), Busy: p.Busy(), Running: p.Running(), Worked: p.Worked(), IdleExit: p.IdleExit()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Profile != out[j].Profile {
			return out[i].Profile < out[j].Profile
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Cwd != out[j].Cwd {
			return out[i].Cwd < out[j].Cwd
		}
		if out[i].Worktree != out[j].Worktree {
			return out[i].Worktree < out[j].Worktree
		}
		return !out[i].BotMemory && out[j].BotMemory
	})
	return out
}

// Keys returns the keys of running runtimes and of those still starting.
func (m *Manager) Keys() []Key {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := make([]Key, 0, len(m.procs)+len(m.starting))
	for k := range m.procs {
		keys = append(keys, k)
	}
	for k := range m.starting {
		if m.procs[k] == nil {
			keys = append(keys, k)
		}
	}
	return keys
}

// Stop stops the runtime for k, if any. A start still in progress for k is
// waited for and then stopped, so nothing for k is left running on return.
func (m *Manager) Stop(k Key) error {
	k = k.norm()
	m.mu.Lock()
	for {
		st, busy := m.starting[k]
		if !busy {
			break
		}
		st.stopped = true
		m.mu.Unlock()
		<-st.done
		m.mu.Lock()
	}
	p := m.procs[k]
	var first bool
	if p != nil {
		first = p.markStopping()
	}
	m.mu.Unlock()
	if p == nil {
		return nil
	}
	var err error
	if first {
		err = p.shutdown(DefaultStopGrace)
	} else {
		<-p.Exited()
	}
	m.mu.Lock()
	if m.procs[k] == p {
		delete(m.procs, k)
	}
	m.mu.Unlock()
	return err
}

// StopWorkspace stops every runtime kind running for profile in cwd.
func (m *Manager) StopWorkspace(profile, cwd string) {
	for _, k := range m.Keys() {
		if k.Profile == profile && k.Cwd == cwd {
			_ = m.Stop(k)
		}
	}
}

// StopKind stops every running runtime of kind.
func (m *Manager) StopKind(kind string) {
	kind = NormalizeKind(kind)
	for _, k := range m.Keys() {
		if NormalizeKind(k.Kind) == kind {
			_ = m.Stop(k)
		}
	}
}

// StopAll stops every runtime, in parallel; used on quit and when policy
// turns local execution off.
func (m *Manager) StopAll() {
	keys := m.Keys()
	var wg sync.WaitGroup
	for _, k := range keys {
		wg.Add(1)
		go func(k Key) { defer wg.Done(); m.Stop(k) }(k)
	}
	wg.Wait()
	// The ledger is written after a process exits, and OnExit (which saves
	// the transcripts of its turns) runs after that: quitting before them
	// leaves the ended one in the ledger and a transcript half written.
	// Bounded, as a process may refuse to end.
	m.mu.Lock()
	watched := make([]chan struct{}, 0, len(m.watching))
	for _, c := range m.watching {
		watched = append(watched, c)
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		m.ending.Wait()
		for _, c := range watched {
			<-c
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

// String is for logs and UI keys.
func (k Key) String() string {
	base := fmt.Sprintf("%s[%s]@%s", k.Profile, NormalizeKind(k.Kind), k.Cwd)
	if k.Worktree != "" {
		base += "#" + k.Worktree
	}
	if k.BotMemory {
		base += " (bot)"
	}
	return base
}

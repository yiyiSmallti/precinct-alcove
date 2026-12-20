//go:build !windows

package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const bgPlugin = "@test/org"

// backgroundFixture is a task of an organization's workspace, on a
// plugin's runtime, that went on after its window quit; a is the next
// window, before any plugin has started.
type backgroundFixture struct {
	t    *testing.T
	a    *App
	w    *workspace.Workspace
	proc *alrt.Process
	hook string // the file the plugin's launch hook answers with
	done string // the file that lets the running turn reply and end

	mu     sync.Mutex
	notes  []string
	events []string // what reached this window
}

func newBackgroundFixture(t *testing.T) *backgroundFixture {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err := os.MkdirAll(a.Plugins.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec, _ := json.Marshal(map[string]any{bgPlugin: map[string]any{"name": bgPlugin, "version": "1.0.0"}})
	if err := os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), rec, 0o600); err != nil {
		t.Fatal(err)
	}
	f := &backgroundFixture{t: t, a: a, hook: filepath.Join(t.TempDir(), "hook"), done: filepath.Join(t.TempDir(), "done")}
	w, err := a.Workspaces.Create("组织项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Workspaces.SetOwner(w.ID, bgPlugin); err != nil {
		t.Fatal(err)
	}
	if f.w, err = a.Workspaces.Find(w.ID); err != nil {
		t.Fatal(err)
	}

	owner := &alrt.TaskOwner{}
	srv := &hostipc.Server{Protocol: "test", Majors: []string{"1"}, Reusable: true, Handler: owner}
	if err := srv.Listen("alcove-bg-" + rand.Text()[:10]); err != nil {
		t.Fatal(err)
	}
	token := srv.Issue("window")
	go srv.Serve(context.Background())
	t.Cleanup(func() { owner.StopAll(); srv.Close() })
	dial := func(_ bool, h jsonrpc.Handler) (io.Closer, *jsonrpc.Conn, error) {
		nc, err := net.Dial("unix", srv.Endpoint())
		if err != nil {
			return nil, nil, err
		}
		rpc := jsonrpc.New(nc, nc, h)
		ctx, cancel := context.WithCancel(context.Background())
		go func() { rpc.Serve(ctx); cancel() }()
		return nc, rpc, rpc.Call(ctx, "host.hello", hostipc.Hello{Token: token, Protocol: "test/1"}, nil)
	}
	first := &alrt.Manager{Background: dial}
	if err := first.RegisterProvider(f.provider(exe)); err != nil {
		t.Fatal(err)
	}
	f.proc, err = first.Ensure(t.Context(), alrt.LaunchSpec{Workspace: w.ID, Kind: "late", Owner: bgPlugin, Profile: f.w.Profile, Cwd: f.w.Dir,
		Env: []string{"ALCOVE_PROP_FAKE_RUNTIME=1", "FAKE_REPLY=" + f.done}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.proc.PromptText(t.Context(), "chat", "go"); err != nil {
		t.Fatal(err)
	}
	first.DetachTasks()

	a.Runtimes.Background = dial
	a.OnEvent = func(_ string, e alrt.Event) {
		f.mu.Lock()
		f.events = append(f.events, string(e.Params))
		f.mu.Unlock()
	}
	a.OnBackgroundNote = func(ws string, _ []string, note string) {
		f.mu.Lock()
		f.notes = append(f.notes, note)
		f.mu.Unlock()
	}
	return f
}

func (f *backgroundFixture) provider(exe string) alrt.ProviderSpec {
	return alrt.ProviderSpec{Kind: "late", Plugin: bgPlugin, Command: exe, Args: []string{"-test.run=^$"}}
}

// startPlugin starts the organization's plugin. Its launch hook answers
// with the result or error object in f.hook, and not at all without one.
func (f *backgroundFixture) startPlugin() {
	f.t.Helper()
	script := filepath.Join(f.t.TempDir(), "sidecar.sh")
	if err := os.WriteFile(script, fmt.Appendf(nil, `id() { printf '%%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p'; }
read -r line
printf '{"jsonrpc":"2.0","id":%%s,"result":{"name":"%s"}}\n' "$(id)"
printf '{"jsonrpc":"2.0","id":900,"method":"runtime.registerLaunchHook","params":{}}\n'
while read -r line; do
  case "$line" in
  *'"method":"shutdown"'*) exit 0;;
  *'"method":"launchHook"'*) [ -f '%s' ] && printf '{"jsonrpc":"2.0","id":%%s,%%s}\n' "$(id)" "$(cat '%s')";;
  esac
done
`, bgPlugin, f.hook, f.hook), 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := f.a.Sidecars.Start(f.t.Context(), sidecar.Spec{Name: bgPlugin, Exe: "/bin/sh", Args: []string{script}, Caps: []string{"runtime_launch_hook"}}); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { f.a.Sidecars.StopAll(context.Background()) })
}

func (f *backgroundFixture) answer(hook string) {
	f.t.Helper()
	if err := os.WriteFile(f.hook, []byte(hook), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *backgroundFixture) register() {
	f.t.Helper()
	exe, _ := os.Executable()
	if err := f.a.Runtimes.RegisterProvider(f.provider(exe)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *backgroundFixture) back() *alrt.Process { return f.a.Runtimes.Get(f.proc.Spec.Key()) }

func (f *backgroundFixture) await(what string, ok func() bool) {
	f.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatal("timed out: " + what)
		}
	}
}

func (f *backgroundFixture) noted(text string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.notes {
		if strings.Contains(n, text) {
			return true
		}
	}
	return false
}

// The window is up before its plugins: no hook yet, then a hook that
// fails, then a runtime nobody registered. The same process comes back in
// the end.
func TestBackgroundTaskWaitsForPlugins(t *testing.T) {
	f := newBackgroundFixture(t)
	if !f.a.backgroundUnknown() {
		t.Fatal("plugin versions may be removed under a process nobody has found yet")
	}
	go f.a.RestoreBackgroundTasks(t.Context())
	f.await("told that the hook did not answer", func() bool { return f.noted("组织插件没有回应") })
	f.answer(`"error":{"code":-32000,"message":"offline"}`)
	f.startPlugin()
	f.await("told that the hook failed", func() bool { return f.noted("组织插件没能确认") })
	f.answer(`"result":{}`)
	f.await("told that the runtime is not ready", func() bool { return f.noted("尚未就绪") })
	if f.back() != nil {
		t.Fatal("taken back too early")
	}
	f.register() // wakes the restore
	f.await("taken back", func() bool { return f.back() != nil })
	if p := f.back(); p.ID != f.proc.ID || p.Pid() != f.proc.Pid() {
		t.Fatal("not the same process")
	}
	f.await("workspace restored", func() bool { return f.a.RuntimeWorkspace(f.proc.ID) == f.w.ID })
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.notes[len(f.notes)-1] != "" {
		t.Fatalf("note left: %q", f.notes)
	}
}

// The organization's plugin answers in time but has no gateway token: it
// says so with the same variable whether the network is down or the
// organization refuses. The task goes on, and what it said meanwhile
// arrives once the plugin has a token.
func TestBackgroundTaskSurvivesBlockedHook(t *testing.T) {
	f := newBackgroundFixture(t)
	f.register()
	f.answer(`"result":{"env":{"PRECINCT_ORG_BLOCKED":"取不到组织网关令牌：context deadline exceeded"}}`)
	f.startPlugin()
	if err := os.WriteFile(f.done, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	go f.a.RestoreBackgroundTasks(t.Context())
	f.await("told that there is no token", func() bool { return f.noted("仍在后台运行") && f.noted("取不到组织网关令牌") })
	f.answer(`"result":{"env":{"PRECINCT_ORG_BLOCKED":"组织网关配置未就绪，请重试或联系管理员"}}`)
	f.a.wakeBackgroundTasks()
	f.await("told that the grant is incomplete", func() bool { return f.noted("配置未就绪") })
	if err := syscall.Kill(f.proc.Pid(), 0); err != nil || f.back() != nil {
		t.Fatalf("process: %v, taken back: %t", err, f.back() != nil)
	}
	f.mu.Lock()
	early := len(f.events)
	f.mu.Unlock()
	if early != 0 {
		t.Fatalf("delivered before it was taken back: %d events", early)
	}
	f.answer(`"result":{}`)
	f.a.wakeBackgroundTasks()
	f.await("the reply", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.events) > 0 && strings.Contains(f.events[len(f.events)-1], "idle")
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := strings.Count(strings.Join(f.events, "\n"), `"reply"`); n != 1 {
		t.Fatalf("reply delivered %d times: %q", n, f.events)
	}
	if p := f.back(); p == nil || p.ID != f.proc.ID || p.Pid() != f.proc.Pid() {
		t.Fatal("not the same process")
	}
	if f.notes[len(f.notes)-1] != "" {
		t.Fatalf("note left: %q", f.notes)
	}
}

// What is certain ends the process, with a reason.
func TestBackgroundTaskObsolete(t *testing.T) {
	for name, c := range map[string]struct {
		change func(f *backgroundFixture) error
		note   string
	}{
		"workspace removed": {func(f *backgroundFixture) error { return f.a.Workspaces.Remove(f.w.ID) }, "工作区已删除"},
		"owner changed":     {func(f *backgroundFixture) error { return f.a.Workspaces.SetOwner(f.w.ID, "personal") }, "归属"},
		"plugin uninstalled": {func(f *backgroundFixture) error {
			f.answer(`"result":{}`)
			f.startPlugin()
			return os.Remove(filepath.Join(f.a.Plugins.Dir, "installed.json"))
		}, "已卸载"},
		"local execution off": {func(f *backgroundFixture) error {
			return f.a.Sidecars.Settings.Write(sidecar.PolicyNS, json.RawMessage(`{"executors":{"local":{"enabled":false}}}`))
		}, "策略已停用"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBackgroundFixture(t)
			if err := c.change(f); err != nil {
				t.Fatal(err)
			}
			f.a.RestoreBackgroundTasks(t.Context())
			if f.back() != nil || !f.noted(c.note) {
				t.Fatalf("still there: %t, notes %q", f.back() != nil, f.notes)
			}
			f.await("process gone", func() bool { return syscall.Kill(f.proc.Pid(), 0) != nil })
		})
	}
}

// A task the window never took back still counts as running when quitting,
// and stopping them ends its process.
func TestPendingBackgroundTasksCountedAndStopped(t *testing.T) {
	f := newBackgroundFixture(t)
	if got := f.a.PendingBackgroundTasks(); got != 1 {
		t.Fatalf("pending background tasks = %d, want 1", got)
	}
	if err := syscall.Kill(f.proc.Pid(), 0); err != nil {
		t.Fatalf("fixture process not running: %v", err)
	}
	if err := f.a.StopBackgroundTasks(t.Context()); err != nil {
		t.Fatalf("StopBackgroundTasks: %v", err)
	}
	f.await("process gone", func() bool { return syscall.Kill(f.proc.Pid(), 0) != nil })
	if got := f.a.PendingBackgroundTasks(); got != 0 {
		t.Fatalf("pending background tasks after stop = %d, want 0", got)
	}
}

// Removing a workspace wakes the background restore at once, so a process
// waiting on a failed hook is ended without sitting out the retry delay.
func TestRemovingWorkspaceWakesWaitingBackgroundTask(t *testing.T) {
	f := newBackgroundFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go f.a.RestoreBackgroundTasks(ctx)
	f.await("restore retried a few times", func() bool { return f.a.background.attempts.Load() >= 3 })
	f.await("told the task is waiting", func() bool { return f.noted("仍在后台运行") })
	if err := syscall.Kill(f.proc.Pid(), 0); err != nil {
		t.Fatalf("fixture process not running: %v", err)
	}
	if err := f.a.RemoveWorkspace(context.Background(), f.w.ID); err != nil {
		t.Fatalf("RemoveWorkspace: %v", err)
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	for syscall.Kill(f.proc.Pid(), 0) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(f.proc.Pid(), 0); err == nil {
		t.Fatal("background process still running after workspace deletion; restore was not woken")
	}
}

//go:build !windows

package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/dsh"
)

// TestMain lets the test binary stand in for dsh's SDK server: with
// ALCOVE_PROP_FAKE_RUNTIME set it answers initialize after FAKE_INIT_MS,
// then sends one notification, and on shutdown replies and exits after
// FAKE_EXIT_MS. With FAKE_INIT_GATE set it first waits for that file to
// exist, so a test can hold a launch until it is ready. (GORACE=atexit_sleep_ms=0 spares a -race build's 1 s pause
// at exit.)
func TestMain(m *testing.M) {
	if os.Getenv("ALCOVE_PROP_FAKE_RUNTIME") == "1" {
		fakeRuntime()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeRuntime() {
	initMS, _ := strconv.Atoi(os.Getenv("FAKE_INIT_MS"))
	exitMS, _ := strconv.Atoi(os.Getenv("FAKE_EXIT_MS"))
	gate := os.Getenv("FAKE_INIT_GATE")
	out := bufio.NewWriter(os.Stdout)
	send := func(v any) {
		b, _ := json.Marshal(v)
		out.Write(append(b, '\n'))
		out.Flush()
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	for in.Scan() {
		var req struct {
			ID     *json.RawMessage `json:"id"`
			Method string           `json:"method"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		switch req.Method {
		case "initialize":
			for gate != "" {
				if _, err := os.Stat(gate); err == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			time.Sleep(time.Duration(initMS) * time.Millisecond)
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"serverInfo": map[string]string{"name": "fake", "version": "0"}}})
			send(map[string]any{"jsonrpc": "2.0", "method": "session.status", "params": map[string]string{"sessionId": "s", "status": "idle"}})
		case "shutdown":
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
			time.Sleep(time.Duration(exitMS) * time.Millisecond)
			return
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "no"}})
		}
	}
}

func alive(p *Process) bool {
	select {
	case <-p.Exited():
		return false
	default:
		return !p.Stopping()
	}
}

// TestProp_EnsureNeverReturnsStoppedRuntime runs random schedules of
// Ensure and Stop for one workspace runtime (the key written with kind ""
// or "dsh") against a fake runtime with random start and exit delays:
//
//   - stop-then-ensure: Ensure while a Stop is shutting the runtime down
//     waits for it and returns a new, live process (cce1efe, #72);
//   - stop-during-launch: Stop while Ensure is launching makes that Ensure
//     fail with ErrRestarted, never hand back the process Stop shuts down
//     (cce1efe), and leaves nothing running for the key once Stop returned
//     (798eb99);
//   - crash-then-ensure: a runtime that exited before its watcher evicted it
//     is not reused (78f4403);
//   - readonly-flip: a changed read-only policy starts a new process;
//
// and after every step the keys the manager reports for dsh runtimes equal
// Key{Profile, Cwd} as the app writes them (03dd97c).
func TestProp_EnsureNeverReturnsStoppedRuntime(t *testing.T) {
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == "100" {
		f.Value.Set("12") // each check launches processes
		defer f.Value.Set("100")
	}
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	initGates := 0 // init gate files stay in the shared root, so their names never repeat
	rapid.Check(t, func(t *rapid.T) {
		// holdNext holds the watcher of the next runtime in OnEvent (so it
		// cannot evict that runtime) until released; entered says it is held.
		var gateMu sync.Mutex
		var holdNext, entered chan struct{}
		gates := map[string]chan struct{}{}
		m := &Manager{CLI: &dsh.CLI{Home: root}}
		m.OnEvent = func(id string, e Event) {
			gateMu.Lock()
			g := gates[id]
			if g == nil && holdNext != nil {
				g, gates[id] = holdNext, holdNext
				close(entered)
				holdNext = nil
			}
			gateMu.Unlock()
			if g != nil {
				<-g
			}
		}
		defer func() {
			gateMu.Lock()
			for id, g := range gates {
				close(g)
				delete(gates, id)
			}
			gateMu.Unlock()
			m.StopAll()
		}()
		cwd := filepath.Join(root, "w"+strconv.Itoa(rapid.IntRange(0, 1).Draw(t, "cwd")))
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		kinds := rapid.SampledFrom([]string{"", "dsh"})
		readOnly := false
		initGate := ""
		spec := func(initMS, exitMS int) LaunchSpec {
			return LaunchSpec{
				Profile: "p", Cwd: cwd, Kind: kinds.Draw(t, "ensureKind"), ReadOnly: readOnly,
				Command: exe, IdleTimeout: -1, ReadyTimeout: 10 * time.Second,
				Env: []string{"ALCOVE_PROP_FAKE_RUNTIME=1", "GORACE=atexit_sleep_ms=0", "FAKE_INIT_MS=" + strconv.Itoa(initMS), "FAKE_EXIT_MS=" + strconv.Itoa(exitMS),
					"FAKE_INIT_GATE=" + initGate},
			}
		}
		key := func() Key { return Key{Profile: "p", Cwd: cwd, Kind: kinds.Draw(t, "stopKind")} }
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ensureRunning := func() *Process {
			p, err := m.Ensure(ctx, spec(0, 0))
			if err != nil || !alive(p) {
				t.Fatalf("Ensure with nothing in the way: %v", err)
			}
			return p
		}
		checkKeys := func(step string) {
			want := Key{Profile: "p", Cwd: cwd}
			for _, k := range m.Keys() {
				if k != want {
					t.Fatalf("%s: Keys() reports %#v, want %#v", step, k, want)
				}
			}
		}

		for i, n := 0, rapid.IntRange(1, 4).Draw(t, "steps"); i < n; i++ {
			step := rapid.SampledFrom([]string{"stop-then-ensure", "stop-during-launch", "crash-then-ensure", "readonly-flip"}).Draw(t, "step")
			callers := rapid.IntRange(1, 3).Draw(t, "callers")
			exitMS := rapid.IntRange(0, 40).Draw(t, "exitMS")
			switch step {
			case "stop-then-ensure":
				m.Stop(key())
				p1, err := m.Ensure(ctx, spec(0, exitMS))
				if err != nil {
					t.Fatal(err)
				}
				stopped := make(chan struct{})
				go func() { m.Stop(Key{Profile: "p", Cwd: cwd}); close(stopped) }()
				for !p1.Stopping() {
					time.Sleep(time.Millisecond)
				}
				specs := make([]LaunchSpec, callers)
				for j := range specs {
					specs[j] = spec(0, 0)
				}
				got := make([]*Process, callers)
				errs := make([]error, callers)
				var wg sync.WaitGroup
				for j := range specs {
					wg.Add(1)
					go func(j int) { defer wg.Done(); got[j], errs[j] = m.Ensure(ctx, specs[j]) }(j)
				}
				wg.Wait()
				<-stopped
				for j := range got {
					if errs[j] != nil {
						t.Fatalf("%s: Ensure %d: %v", step, j, errs[j])
					}
					if got[j] == p1 || !alive(got[j]) {
						t.Fatalf("%s: Ensure %d returned the process being stopped (same %v, alive %v)", step, j, got[j] == p1, alive(got[j]))
					}
				}
			case "stop-during-launch":
				m.Stop(key())
				initMS := rapid.IntRange(60, 120).Draw(t, "initMS")
				// The runtime answers initialize only once Stop has marked
				// the launch stopped, so Ensure cannot finish first.
				initGates++
				gate := filepath.Join(cwd, fmt.Sprintf("init-gate-%d", initGates))
				initGate = gate
				specs := make([]LaunchSpec, callers)
				for j := range specs {
					specs[j] = spec(initMS, exitMS)
				}
				initGate = ""
				got := make([]*Process, callers)
				errs := make([]error, callers)
				var wg sync.WaitGroup
				for j := range specs {
					wg.Add(1)
					go func(j int) { defer wg.Done(); got[j], errs[j] = m.Ensure(ctx, specs[j]) }(j)
				}
				k := key()
				launching := func() *startState {
					m.mu.Lock()
					defer m.mu.Unlock()
					return m.starting[k.norm()]
				}
				for launching() == nil {
					time.Sleep(time.Millisecond)
				}
				stopDone := make(chan struct{})
				go func() { m.Stop(k); close(stopDone) }()
				for {
					m.mu.Lock()
					st := m.starting[k.norm()]
					marked := st == nil || st.stopped
					m.mu.Unlock()
					if marked {
						break
					}
					time.Sleep(time.Millisecond)
				}
				if err := os.WriteFile(gate, nil, 0o644); err != nil {
					t.Fatal(err)
				}
				wg.Wait()
				<-stopDone
				for j := range got {
					if errs[j] != nil {
						if !errors.Is(errs[j], ErrRestarted) {
							t.Fatalf("%s: Ensure %d: %v", step, j, errs[j])
						}
						continue
					}
					if !alive(got[j]) {
						t.Fatalf("%s: Ensure %d returned a process Stop shut down", step, j)
					}
				}
				if callers == 1 {
					if errs[0] == nil {
						t.Fatalf("%s: the only Ensure, launching when Stop came, returned a process", step)
					}
					if p := m.Get(k); p != nil {
						t.Fatalf("%s: runtime %s left running after Stop returned", step, p.ID)
					}
				}
			case "crash-then-ensure":
				m.Stop(key())
				gateMu.Lock()
				hold, held := make(chan struct{}), make(chan struct{})
				holdNext, entered = hold, held
				gateMu.Unlock()
				p1 := ensureRunning()
				select {
				case <-held:
				case <-time.After(10 * time.Second):
					t.Fatalf("%s: the runtime's first notification never reached OnEvent", step)
				}
				p1.kill()
				<-p1.Exited()
				p2, err := m.Ensure(ctx, spec(0, 0))
				gateMu.Lock()
				close(hold)
				delete(gates, p1.ID)
				gateMu.Unlock()
				if err != nil {
					t.Fatalf("%s: %v", step, err)
				}
				if p2 == p1 || !alive(p2) {
					t.Fatalf("%s: Ensure reused the exited runtime", step)
				}
			case "readonly-flip":
				p1 := ensureRunning()
				readOnly = !readOnly
				p2, err := m.Ensure(ctx, spec(0, 0))
				if err != nil {
					t.Fatalf("%s: %v", step, err)
				}
				if p2 == p1 || !alive(p2) || p2.Spec.ReadOnly != readOnly || alive(p1) {
					t.Fatalf("%s: got the old process %v, new alive %v, read-only %v want %v", step, p2 == p1, alive(p2), p2.Spec.ReadOnly, readOnly)
				}
			}
			checkKeys(fmt.Sprintf("step %d %s", i, step))
		}
	})
}

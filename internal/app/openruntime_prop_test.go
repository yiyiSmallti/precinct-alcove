//go:build !windows

package app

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

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestMain lets the test binary stand in for a runtime executor: started
// with ALCOVE_PROP_FAKE_RUNTIME=1 it speaks just enough of the runtime
// protocol (initialize after FAKE_INIT_MS, shutdown).
func TestMain(m *testing.M) {
	if log := os.Getenv("ALCOVE_FAKE_ASSISTANT_LOG"); log != "" {
		fakeAssistantSidecar(log)
		os.Exit(0)
	}
	if log := os.Getenv("ALCOVE_FAKE_HOOK_LOG"); log != "" {
		fakeHookSidecar(log)
		os.Exit(0)
	}
	if os.Getenv("ALCOVE_PROP_FAKE_RUNTIME") == "1" {
		fakeRuntime()
		os.Exit(0)
	}
	// A busy test machine must not pause task starts (TestScheduledPressure
	// covers the pressure rules themselves).
	hostPressure = func() (map[int][]int, bool) { return nil, false }
	os.Exit(m.Run())
}

func fakeRuntime() {
	initMS, _ := strconv.Atoi(os.Getenv("FAKE_INIT_MS"))
	out := bufio.NewWriter(os.Stdout)
	var mu sync.Mutex
	send := func(v any) {
		b, _ := json.Marshal(v)
		mu.Lock()
		defer mu.Unlock()
		out.Write(append(b, '\n'))
		out.Flush()
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	for in.Scan() {
		var req struct {
			ID     *json.RawMessage `json:"id"`
			Method string           `json:"method"`
			Params json.RawMessage  `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		switch req.Method {
		case "initialize":
			// FAKE_INIT_DUMP records the route the runtime was started on:
			// one line per launch, "provider<TAB>model".
			if f := os.Getenv("FAKE_INIT_DUMP"); f != "" {
				var init struct {
					Provider string `json:"provider"`
					Model    string `json:"model"`
				}
				json.Unmarshal(req.Params, &init)
				if fh, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					fmt.Fprintf(fh, "%s\t%s\n", init.Provider, init.Model)
					fh.Close()
				}
			}
			time.Sleep(time.Duration(initMS) * time.Millisecond)
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"serverInfo": map[string]string{"name": "fake", "version": "0"}}})
		case "session/prompt":
			// The turn says "reply" and ends once the file FAKE_REPLY exists.
			file := os.Getenv("FAKE_REPLY")
			if file == "" {
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "no"}})
				continue
			}
			var p struct {
				SessionID string `json:"sessionId"`
				MessageID string `json:"messageId"`
			}
			json.Unmarshal(req.Params, &p)
			// FAKE_PROMPT_LOG gets a line for each prompt; while the file
			// FAKE_PROMPT_LOG.fail exists they are refused.
			if f := os.Getenv("FAKE_PROMPT_LOG"); f != "" {
				if _, err := os.Stat(f + ".fail"); err == nil {
					send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "refused"}})
					continue
				}
				if fh, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					fmt.Fprintf(fh, "%s\t%s\n", p.SessionID, p.MessageID)
					fh.Close()
				}
			}
			notify := func(method, key, value string) {
				send(map[string]any{"jsonrpc": "2.0", "method": method, "params": map[string]string{"sessionId": p.SessionID, key: value}})
			}
			notify("session.status", "status", "running")
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			go func() {
				for {
					if _, err := os.Stat(file); err == nil {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				notify("session.event", "say", "reply")
				notify("session.status", "status", "idle")
			}()
		case "shutdown":
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
			return
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "no"}})
		}
	}
}

// TestProp_OpenRuntimeSurvivesOwnerFlips: a plugin attaching a personal
// workspace and detaching it again (workspace.attach / workspace.detach,
// each stopping the workspace's runtimes) at any moment while a task opens
// its runtime never makes the open hand back a runtime that is being
// stopped, or fail because a launch it raced with was stopped; it either
// fails because it saw the workspace owned at that moment, or returns the
// live runtime the manager holds for the workspace.
//
// Covers cce1efe (#72), app part: "App 增加 wsEpoch，attachWorkspace/
// detachWorkspace 递增，openRuntime 发现期间发生变更或进程已在停止则重试";
// "App.openRuntime 捕获 ErrRestarted 后重走 LaunchHook 重试".
func TestProp_OpenRuntimeSurvivesOwnerFlips(t *testing.T) {
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == "100" {
		f.Value.Set("25") // each check launches processes
		defer f.Value.Set("100")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "app")
		if err != nil {
			t.Fatal(err)
		}
		a, err := New(Config{DataDir: filepath.Join(dir, "data"), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		// The owner plugin, recorded as installed (no package, no sidecar).
		const owner = "@prop/owner"
		if err := os.MkdirAll(a.Plugins.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		rec, _ := json.Marshal(map[string]any{owner: map[string]any{"name": owner, "version": "1.0.0"}})
		if err := os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), rec, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := a.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		initMS := rapid.IntRange(0, 40).Draw(t, "initMs")
		if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{
			Kind: "fake", Command: exe, Mode: "native",
			// Should the variables ever not reach the child, it runs no
			// tests instead of the whole suite (which would launch more).
			Args: []string{"-test.run=^$"},
			Env:  []string{"ALCOVE_PROP_FAKE_RUNTIME=1", "FAKE_INIT_MS=" + strconv.Itoa(initMS), "GORACE=atexit_sleep_ms=0"},
		}); err != nil {
			t.Fatal(err)
		}
		wsDir := filepath.Join(dir, "ws")
		if err := os.MkdirAll(wsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		w, err := a.CreateWorkspace(context.Background(), "ws", wsDir)
		if err != nil {
			t.Fatal(err)
		}

		attachAfter := time.Duration(rapid.IntRange(0, initMS+10).Draw(t, "attachAfterMs")) * time.Millisecond
		heldFor := time.Duration(rapid.IntRange(0, 15).Draw(t, "ownedForMs")) * time.Millisecond
		flip := rapid.Bool().Draw(t, "flip")

		type res struct {
			p   *alrt.Process
			err error
			// whether p was being stopped when the open returned, by no
			// owner flip at all (see below)
			stoppingAtReturn bool
		}
		ch := make(chan res, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		before := a.workspaceEpoch(w.ID)
		go func() {
			p, err := a.openRuntime(ctx, w.ID, "fake", nil)
			r := res{p: p, err: err}
			if p != nil {
				// attach/detach bump the epoch and stop the runtime under
				// ownMu, so reading both under it tells a flip that already
				// stopped p from none: with the epoch unmoved no flip has
				// stopped anything yet, and p must not be stopping. With it
				// moved, the flip may have stopped p after the open checked
				// it, which is a later change, not a stale result.
				a.ownMu.Lock()
				r.stoppingAtReturn = p.Stopping() && a.wsEpoch[w.ID] == before
				a.ownMu.Unlock()
			}
			ch <- r
		}()
		var r res
		if flip {
			time.Sleep(attachAfter)
			if err := a.attachWorkspace(ctx, owner, w.ID); err != nil {
				t.Fatalf("attach: %v", err)
			}
			time.Sleep(heldFor)
			if err := a.detachWorkspace(ctx, owner, w.ID); err != nil {
				t.Fatalf("detach: %v", err)
			}
		}
		r = <-ch
		if r.err != nil {
			if refusal := orgRefusal(""); errors.As(r.err, &refusal) {
				return // it read the workspace while the plugin owned it
			}
			t.Fatalf("open failed (flip=%v after %v, owned %v): %v (restarted: %v)", flip, attachAfter, heldFor, r.err, errors.Is(r.err, alrt.ErrRestarted))
		}
		if r.stoppingAtReturn {
			t.Fatalf("open returned a runtime that was already being stopped (flip after %v, owned %v)", attachAfter, heldFor)
		}
		k := alrt.Key{Profile: w.Profile, Cwd: w.Dir, Kind: "fake"}
		if cur := a.Runtimes.Get(k); cur != r.p {
			// The open finished before the flip stopped it: that is a later
			// change, not a stale result. Only a runtime stopped before the
			// open returned is wrong, checked above.
			if !flip {
				t.Fatalf("open returned a runtime the manager does not hold")
			}
		}
	})
}

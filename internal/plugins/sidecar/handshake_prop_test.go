//go:build !windows

package sidecar

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// TestMain lets the test binary stand in for a sidecar: started with
// ALCOVE_PROP_FAKE_SIDECAR set to a script, it answers hello and at once
// (possibly before its answer is even written) makes the script's calls on
// the host, logging each outcome and then "done".
func TestMain(m *testing.M) {
	if s := os.Getenv("ALCOVE_PROP_FAKE_SIDECAR"); s != "" {
		fakeSidecar(s)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeCall struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type fakeScript struct {
	Name    string            `json:"name"`
	UI      []json.RawMessage `json:"ui"`
	Calls   []fakeCall        `json:"calls"`
	DelayUs int               `json:"delayUs"`
}

type fakeSide struct {
	sc   fakeScript
	conn *jsonrpc.Conn
}

func fakeSidecar(raw string) {
	h := &fakeSide{}
	if err := json.Unmarshal([]byte(raw), &h.sc); err != nil {
		os.Exit(3)
	}
	h.conn = jsonrpc.New(os.Stdin, os.Stdout, h)
	h.conn.Serve(context.Background())
}

func (h *fakeSide) Request(ctx context.Context, method string, _ json.RawMessage) (any, error) {
	switch method {
	case "hello":
		go h.run()
		ui := h.sc.UI
		if ui == nil {
			ui = []json.RawMessage{}
		}
		return map[string]any{"name": h.sc.Name, "version": "1.0.0", "uiContributions": ui}, nil
	case "shutdown":
		go func() { time.Sleep(20 * time.Millisecond); os.Exit(0) }()
		return map[string]any{}, nil
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method}
}

func (h *fakeSide) Notify(string, json.RawMessage) {}

func (h *fakeSide) run() {
	ctx := context.Background()
	time.Sleep(time.Duration(h.sc.DelayUs) * time.Microsecond)
	for i, c := range h.sc.Calls {
		msg := fmt.Sprintf("result %d ok", i)
		if err := h.conn.Call(ctx, c.Method, c.Params, nil); err != nil {
			msg = fmt.Sprintf("result %d err %s: %v", i, c.Method, err)
		}
		h.conn.Notify(ctx, "log", map[string]string{"level": "info", "msg": msg})
	}
	h.conn.Notify(ctx, "log", map[string]string{"level": "info", "msg": "done"})
}

// recHost records what sidecars register, update and push.
type recHost struct {
	mu     sync.Mutex
	reg    map[string]bool
	data   map[string]string
	tasks  map[string]string // id -> state
	logs   []string
	doneCh chan struct{}
}

func (r *recHost) Register(_ string, c Contribution) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reg[c.ID] = true
	return nil
}

func (r *recHost) Update(_, id string, data json.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.reg[id] {
		return fmt.Errorf("update of unregistered %s", id)
	}
	r.data[id] = string(data)
	return nil
}

func (r *recHost) Unregister(_, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.reg, id)
}

// TestProp_SidecarCallsRightAfterHelloLand: a sidecar that, as soon as it
// answers hello, updates the UI contributions its ready declared and
// pushes or removes panel tasks, in any order and after any short delay,
// and is then stopped and started again (a new process pushing a new set)
// any number of times, sees every call succeed, and the host ends up with
// exactly each process's last update per contribution and exactly the tasks
// the current process pushed (the handshake's drop of the previous
// process's tasks lands before them, never after).
//
// Covers a124299 (ui.update waits for the handshake to register ready's
// contributions) and the sidecar half of bbe4100 (tasks re-pushed right
// after hello land after the handshake drops the previous process's tasks).
func TestProp_SidecarCallsRightAfterHelloLand(t *testing.T) {
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == "100" {
		f.Value.Set("40") // each check starts several processes
		defer f.Value.Set("100")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		const name = "@prop/side"
		host := &recHost{reg: map[string]bool{}, data: map[string]string{}, tasks: map[string]string{}}
		var waitDone chan struct{}
		m := &Manager{AlcoveVersion: "0.1.0", HelloTimeout: 10 * time.Second}
		m.Services.UI = host
		m.Services.UpsertTask = func(_ string, pt PanelTask) error {
			host.mu.Lock()
			defer host.mu.Unlock()
			host.tasks[pt.ID] = pt.State
			return nil
		}
		m.Services.RemoveTask = func(_, id string) error {
			host.mu.Lock()
			defer host.mu.Unlock()
			delete(host.tasks, id)
			return nil
		}
		m.Services.Log = func(_, _, msg string) {
			host.mu.Lock()
			defer host.mu.Unlock()
			host.logs = append(host.logs, msg)
			if msg == "done" {
				close(waitDone)
			}
		}
		m.OnHandshake = func(string) { // as the app's dropPluginTasks
			host.mu.Lock()
			defer host.mu.Unlock()
			clear(host.tasks)
		}
		defer m.StopAll(context.Background())

		gens := rapid.IntRange(1, 3).Draw(t, "processes")
		for g := 0; g < gens; g++ {
			ids := rapid.SliceOfNDistinct(rapid.SampledFrom([]string{"s1", "s2", "s3"}), 0, 3, rapid.ID[string]).Draw(t, "contributions")
			sc := fakeScript{Name: name, DelayUs: rapid.IntRange(0, 300).Draw(t, "delayUs")}
			for _, id := range ids {
				sc.UI = append(sc.UI, json.RawMessage(fmt.Sprintf(`{"id":%q,"type":"settings_page","title":"x"}`, id)))
			}
			wantData := map[string]string{}
			wantTasks := map[string]string{}
			n := rapid.IntRange(0, 6).Draw(t, "calls")
			for i := 0; i < n; i++ {
				kinds := []string{"upsert", "remove"}
				if len(ids) > 0 {
					kinds = append(kinds, "update", "update")
				}
				switch rapid.SampledFrom(kinds).Draw(t, "call") {
				case "update":
					id := rapid.SampledFrom(ids).Draw(t, "id")
					d := fmt.Sprintf(`{"v":%d}`, rapid.IntRange(0, 9).Draw(t, "v"))
					sc.Calls = append(sc.Calls, fakeCall{"ui.update", json.RawMessage(fmt.Sprintf(`{"id":%q,"data":%s}`, id, d))})
					wantData[id] = d
				case "upsert":
					id := rapid.SampledFrom([]string{"t1", "t2", "t3"}).Draw(t, "task")
					st := rapid.SampledFrom([]string{"queued", "running", "done"}).Draw(t, "state")
					sc.Calls = append(sc.Calls, fakeCall{"tasks.upsert", json.RawMessage(fmt.Sprintf(`{"id":%q,"title":"x","state":%q,"origin":"plugin"}`, id, st))})
					wantTasks[id] = st
				case "remove":
					id := rapid.SampledFrom([]string{"t1", "t2", "t3"}).Draw(t, "task")
					sc.Calls = append(sc.Calls, fakeCall{"tasks.remove", json.RawMessage(fmt.Sprintf(`{"id":%q}`, id))})
					delete(wantTasks, id)
				}
			}
			raw, _ := json.Marshal(sc)
			m.Env = []string{"ALCOVE_PROP_FAKE_SIDECAR=" + string(raw), "GORACE=atexit_sleep_ms=0"}
			host.mu.Lock()
			host.logs = nil
			host.data = map[string]string{}
			waitDone = make(chan struct{})
			done := waitDone
			host.mu.Unlock()

			if err := m.Start(context.Background(), Spec{Name: name, Version: "1.0.0", Exe: exe, Args: []string{"-test.run=^$"}, Caps: []string{"settings_page", "task_source"}}); err != nil {
				t.Fatalf("process %d: start: %v", g, err)
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("process %d: the sidecar never finished its calls", g)
			}
			host.mu.Lock()
			logs := slicesClone(host.logs)
			gotData := maps.Clone(host.data)
			gotTasks := maps.Clone(host.tasks)
			host.mu.Unlock()
			for _, l := range logs {
				if strings.Contains(l, " err ") {
					t.Fatalf("process %d: a call right after hello failed: %s", g, l)
				}
			}
			if !maps.Equal(gotData, wantData) {
				t.Fatalf("process %d: contributions hold %v, want the last updates %v", g, gotData, wantData)
			}
			if !maps.Equal(gotTasks, wantTasks) {
				t.Fatalf("process %d: panel holds %v, want what this process pushed %v", g, gotTasks, wantTasks)
			}
			if err := m.Stop(context.Background(), name); err != nil {
				t.Fatalf("process %d: stop: %v", g, err)
			}
		}
	})
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

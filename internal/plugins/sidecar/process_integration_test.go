package sidecar

// Failure modes: hello leaks dshVersion; omitted kind starts dsh; explicit
// dsh is refused; empty/foreign kinds bypass background restrictions;
// case variants of host environment names can be forged; stop hangs.
// The helper is a real sidecar process speaking JSON-RPC in both directions.
// ALCOVE_A1_REPORT_DIR retains the handshake and API outcomes as JSON.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

type sidecarProcessHelper struct {
	conn  *jsonrpc.Conn
	hello json.RawMessage
}

type sidecarProcessCall struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

type sidecarProcessResult struct {
	Code  int             `json:"code"`
	Value json.RawMessage `json:"value,omitempty"`
}

type sidecarProcessReport struct {
	Hello   json.RawMessage        `json:"hello"`
	Results []sidecarProcessResult `json:"results"`
}

func (h *sidecarProcessHelper) Request(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "hello":
		h.hello = append(json.RawMessage(nil), raw...)
		return map[string]any{"name": "@precinct/a1-sidecar", "version": "1"}, nil
	case "check":
		var calls []sidecarProcessCall
		if err := json.Unmarshal(raw, &calls); err != nil {
			return nil, err
		}
		r := sidecarProcessReport{Hello: h.hello}
		for _, call := range calls {
			var result sidecarProcessResult
			err := h.conn.Call(ctx, call.Method, call.Params, &result.Value)
			var rpcErr *jsonrpc.Error
			if errors.As(err, &rpcErr) {
				result.Code = rpcErr.Code
			} else if err != nil {
				return nil, err
			}
			r.Results = append(r.Results, result)
		}
		return r, nil
	case "shutdown":
		go func() { time.Sleep(20 * time.Millisecond); os.Exit(0) }()
		return map[string]any{}, nil
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method}
}

func (*sidecarProcessHelper) Notify(string, json.RawMessage) {}

func TestSidecarProcessHelper(t *testing.T) {
	if os.Getenv("ALCOVE_A1_SIDECAR_HELPER") != "1" {
		return
	}
	h := &sidecarProcessHelper{}
	h.conn = jsonrpc.New(os.Stdin, os.Stdout, h)
	if err := h.conn.Serve(context.Background()); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestSidecarRuntimeProtocolProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ensured := make(chan string, 10)
	registered := make(chan string, 10)
	m := &Manager{
		AlcoveVersion: "1.0.0", Env: []string{"ALCOVE_A1_SIDECAR_HELPER=1"},
		HelloTimeout: 2 * time.Second, StopTimeout: time.Second,
		Services: Services{
			EnsureRuntime: func(_ context.Context, _, _, _, kind, _ string, _ []string, _ bool) (RuntimeHandle, error) {
				ensured <- kind
				return RuntimeHandle{ID: "runtime-" + kind, Kind: kind}, nil
			},
			RegisterRuntime: func(_ string, reg RuntimeRegistration) error {
				registered <- reg.Kind
				return nil
			},
		},
	}
	t.Cleanup(func() { m.StopAll(context.Background()) })
	spec := Spec{Name: "@precinct/a1-sidecar", Version: "1", Exe: exe, Args: []string{"-test.run=^TestSidecarProcessHelper$"}, Caps: []string{"runtime_provider", "background"}}
	if err := m.Start(ctx, spec); err != nil {
		t.Fatal(err)
	}
	q := func(kind any) map[string]any {
		params := map[string]any{"profile": "a1", "cwd": t.TempDir()}
		if kind != nil {
			params["kind"] = kind
		}
		return params
	}
	calls := []sidecarProcessCall{
		{"runtime.ensure", q(nil)},
		{"runtime.ensure", q("index")},
		{"runtime.ensure", q("dsh")},
		{"runtime.ensure", q("")},
		{"runtime.ensure", q("pi")},
		{"runtime.register", map[string]any{"kind": "dsh", "command": exe}},
	}
	for _, key := range []string{"ALCOVE_PROFILE", "ALCOVE_PLUGIN_PACKAGES", "ALCOVE_DATA_DIR", "alcove_plugin_packages", "dsh_home"} {
		params := q("dsh")
		params["env"] = map[string]string{key: "forged"}
		calls = append(calls, sidecarProcessCall{"runtime.ensure", params})
		calls = append(calls, sidecarProcessCall{"runtime.register", map[string]any{"kind": "dsh", "command": exe, "env": map[string]string{key: "forged"}}})
	}
	var report sidecarProcessReport
	if err := m.get(spec.Name).conn().Call(ctx, "check", calls, &report); err != nil {
		t.Fatal(err)
	}
	var greeting map[string]any
	if err := json.Unmarshal(report.Hello, &greeting); err != nil {
		t.Fatal(err)
	}
	if _, ok := greeting["dshVersion"]; ok {
		t.Fatal("hello still exposes dshVersion")
	}
	if greeting["protocol"] != float64(Protocol) || greeting["alcoveVersion"] != "1.0.0" {
		t.Fatalf("hello = %s", report.Hello)
	}
	if len(report.Results) != len(calls) {
		t.Fatalf("received %d API results, want %d", len(report.Results), len(calls))
	}
	for i, result := range report.Results {
		want := jsonrpc.CodeInvalidParams
		if i < 3 || i == 5 {
			want = 0
		}
		if result.Code != want {
			t.Errorf("call %d (%s) code=%d, want %d", i, calls[i].Method, result.Code, want)
		}
	}
	var kinds []string
	for len(ensured) > 0 {
		kinds = append(kinds, <-ensured)
	}
	if !reflect.DeepEqual(kinds, []string{"index", "index", "dsh"}) {
		t.Fatalf("host ensured kinds = %v", kinds)
	}
	if len(registered) != 1 || <-registered != "dsh" {
		t.Fatal("invalid environment reached runtime registration")
	}
	if err := m.Stop(ctx, spec.Name); err != nil {
		t.Fatal(err)
	}
	if status, _ := m.Status(spec.Name); status.State != Stopped || m.PID(spec.Name) != 0 {
		t.Fatalf("sidecar did not stop: %+v", status)
	}
	if dir := os.Getenv("ALCOVE_A1_REPORT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		b, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sidecar-protocol.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

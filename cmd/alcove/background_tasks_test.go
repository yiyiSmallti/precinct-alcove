package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type testTaskRuntime struct{ rpc *jsonrpc.Conn }

func (h *testTaskRuntime) Notify(string, json.RawMessage) {}
func (h *testTaskRuntime) Request(ctx context.Context, method string, b json.RawMessage) (any, error) {
	switch method {
	case "session/prompt":
		h.rpc.Notify(ctx, "session.status", map[string]string{"sessionId": "chat-test", "status": "running"})
		go func() {
			for {
				if _, err := os.Stat("continue"); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			h.rpc.Notify(context.Background(), "session.event", map[string]string{"sessionId": "chat-test", "answer": "done"})
			h.rpc.Notify(context.Background(), "session.status", map[string]string{"sessionId": "chat-test", "status": "idle"})
			os.WriteFile("finished", []byte("ok"), 0600)
		}()
	case "shutdown":
		go func() { time.Sleep(10 * time.Millisecond); os.Exit(0) }()
	}
	return map[string]string{}, nil
}

func TestBackgroundTaskRuntimeHelper(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_INDEPENDENT_RUNTIME") != "yes" {
		return
	}
	h := &testTaskRuntime{}
	h.rpc = jsonrpc.New(os.Stdin, os.Stdout, h)
	h.rpc.Serve(context.Background())
	os.Exit(0)
}

func TestBackgroundTaskContinuesWithoutWindow(t *testing.T) {
	data, dir := t.TempDir(), t.TempDir()
	owner := taskDaemon(data)
	defer owner.Stop()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	spec := alrt.LaunchSpec{Workspace: "workspace", Cwd: dir, Kind: alrt.KindIndex, Command: exe, Args: []string{"-test.run=^TestBackgroundTaskRuntimeHelper$"}, Env: []string{"ALCOVE_TEST_INDEPENDENT_RUNTIME=yes"}}
	first := &alrt.Manager{Background: owner.TaskConnection}
	p, err := first.Ensure(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.PromptText(ctx, "chat-test", "start"); err != nil {
		t.Fatal(err)
	}
	for !p.Busy() {
		select {
		case <-ctx.Done():
			t.Fatal("not running")
		case <-time.After(10 * time.Millisecond):
		}
	}
	first.DetachTasks()
	first.StopAll()
	if err = os.WriteFile(filepath.Join(dir, "continue"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err = os.Stat(filepath.Join(dir, "finished")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("did not run in background")
		case <-time.After(10 * time.Millisecond):
		}
	}
	events := make(chan alrt.Event, 10)
	next := &alrt.Manager{Background: owner.TaskConnection, Adopt: func(_ context.Context, restored *alrt.Process) error {
		if restored.Pid() != p.Pid() || restored.ID != p.ID {
			return alrt.ErrTaskObsolete
		}
		return nil
	}, OnEvent: func(_ string, e alrt.Event) { events <- e }}
	defer next.StopAll()
	if err = next.RestoreTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if restored := next.Get(spec.Key()); restored == nil || restored.Pid() != p.Pid() {
		t.Fatal("not same runtime")
	}
	var reply, running bool
	for {
		select {
		case <-ctx.Done():
			t.Fatal("no final event")
		case e := <-events:
			var v map[string]string
			json.Unmarshal(e.Params, &v)
			if v["status"] == "running" {
				running = true
			}
			if v["answer"] == "done" {
				reply = true
			}
			if v["status"] == "idle" {
				if !reply || !running {
					t.Fatal("lost response")
				}
				if err := next.Stop(spec.Key()); err != nil {
					t.Fatal(err)
				}
				if st, err := owner.Status(); err != nil || st.PID == 0 {
					t.Fatal("stopping one runtime stopped the owner", err)
				}
				return
			}
		}
	}
}

//go:build !windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// This process exits without Close, leaving both the owner and its
// stdio child unattended. The parent test will open a different viewer.
func TestBackgroundTaskCrashHelper(t *testing.T) {
	data := os.Getenv("ALCOVE_TEST_CRASH_DATA")
	if data == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := &alrt.Manager{Background: taskDaemon(data).TaskConnection}
	card := os.Getenv("ALCOVE_TEST_CRASH_CARD") == "1"
	if card {
		m.Bridge = &alrt.Bridge{Answerer: crashOnCard{}}
		if err := m.Bridge.Start(t.Context(), "alcove-test-"+rand.Text()[:10]); err != nil {
			t.Fatal(err)
		}
	}
	p, err := m.Ensure(t.Context(), alrt.LaunchSpec{Workspace: "ws", Cwd: data, Command: exe, Args: []string{"-test.run=^TestBackgroundTaskBridgeHelper$"}, Env: []string{"ALCOVE_TEST_APPROVAL_HELPER=1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.PromptText(t.Context(), "chat-test", "start"); err != nil {
		t.Fatal(err)
	}
	if card {
		if err := os.WriteFile(filepath.Join(data, "after-crash"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-t.Context().Done():
		case <-time.After(20 * time.Second):
		}
		os.Exit(6)
	}
	os.Exit(0)
}

// crashOnCard is a window that dies while its approval card is open.
type crashOnCard struct{ alrt.Answerer }

func (crashOnCard) Approve(context.Context, string, alrt.ApprovalRequest) (string, error) {
	os.Exit(0)
	return "", nil
}

type approvalRuntime struct{ rpc *jsonrpc.Conn }

func (h approvalRuntime) Notify(string, json.RawMessage) {}
func (h *approvalRuntime) Request(ctx context.Context, method string, b json.RawMessage) (any, error) {
	switch method {
	case "session/prompt":
		h.rpc.Notify(ctx, "session.status", map[string]string{"sessionId": "chat-test", "status": "running"})
		go func() {
			for {
				if _, err := os.Stat("after-crash"); err == nil {
					break
				}
				time.Sleep(time.Millisecond * 10)
			}
			nc, err := net.Dial("unix", os.Getenv("ALCOVE_BRIDGE_HOST"))
			if err != nil {
				os.Exit(3)
			}
			rpc := jsonrpc.New(nc, nc, nil)
			go rpc.Serve(context.Background())
			if err := rpc.Call(context.Background(), "host.hello", hostipc.Hello{Token: os.Getenv("ALCOVE_BRIDGE_HOST_TOKEN"), Protocol: "alcove-bridge/1"}, nil); err != nil {
				os.Exit(4)
			}
			os.WriteFile("waiting", nil, 0600)
			var decision json.RawMessage
			err = rpc.Call(context.Background(), "approval.ask", alrt.ApprovalRequest{SessionID: "chat-test", RequestID: "request", ToolName: "test"}, &decision)
			if err != nil {
				os.Exit(5)
			}
			os.WriteFile("decision", decision, 0600)
			nc.Close()
			h.rpc.Notify(context.Background(), "session.status", map[string]string{"sessionId": "chat-test", "status": "idle"})
		}()
	case "shutdown":
		go func() { time.Sleep(10 * time.Millisecond); os.Exit(0) }()
	}
	return map[string]string{}, nil
}

func TestBackgroundTaskBridgeHelper(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_APPROVAL_HELPER") != "1" {
		return
	}
	h := &approvalRuntime{}
	h.rpc = jsonrpc.New(os.Stdin, os.Stdout, h)
	h.rpc.Serve(context.Background())
	os.Exit(0)
}

type rejectTask struct {
	alrt.Answerer
	asked chan string
}

func (r rejectTask) Approve(_ context.Context, id string, req alrt.ApprovalRequest) (string, error) {
	r.asked <- id + "/" + req.RequestID
	return alrt.Rejected, nil
}

func TestBackgroundTaskCrashAndApproval(t *testing.T) { testCrashAndApproval(t, "0") }

// The card was already open when the window died.
func TestBackgroundTaskCrashWithOpenApproval(t *testing.T) { testCrashAndApproval(t, "1") }

func testCrashAndApproval(t *testing.T, card string) {
	data := t.TempDir()
	owner := taskDaemon(data)
	defer owner.Stop()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestBackgroundTaskCrashHelper$")
	cmd.Env = append(os.Environ(), "ALCOVE_TEST_CRASH_DATA="+data, "ALCOVE_TEST_CRASH_CARD="+card)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if err = os.WriteFile(filepath.Join(data, "after-crash"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitFile := func(name string) []byte {
		t.Helper()
		for {
			if b, err := os.ReadFile(filepath.Join(data, name)); err == nil {
				return b
			}
			select {
			case <-ctx.Done():
				t.Fatal(name)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	waitFile("waiting")
	if _, err := os.Stat(filepath.Join(data, "decision")); !os.IsNotExist(err) {
		t.Fatal("answered without a viewer")
	}
	answer := rejectTask{asked: make(chan string, 1)}
	bridge := &alrt.Bridge{Answerer: answer}
	if err := bridge.Start(ctx, "alcove-test-"+rand.Text()[:10]); err != nil {
		t.Fatal(err)
	}
	next := &alrt.Manager{Background: owner.TaskConnection, Bridge: bridge}
	defer next.StopAll()
	var id string
	next.Adopt = func(_ context.Context, p *alrt.Process) error { id = p.ID; return nil }
	if err := next.RestoreTasks(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-answer.asked:
		if got != id+"/request" {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal("missing approval after crash")
	}
	var result struct {
		Outcome string `json:"outcome"`
	}
	// The task creates the file before it writes the decision into it: wait
	// for a whole one rather than read it half written.
	var b []byte
	for b = waitFile("decision"); json.Unmarshal(b, &result) != nil && ctx.Err() == nil; b = waitFile("decision") {
		time.Sleep(10 * time.Millisecond)
	}
	if json.Unmarshal(b, &result) != nil || result.Outcome != alrt.Rejected {
		t.Fatalf("decision: %s", b)
	}
}

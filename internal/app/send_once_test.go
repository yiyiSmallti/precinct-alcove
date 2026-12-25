//go:build !windows

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// slowTerminals counts the messages and holds each until gate gives way.
type slowTerminals struct {
	fakeController
	mu   sync.Mutex
	sent []string
	fail error
	came chan struct{}
	gate chan struct{}
}

func (s *slowTerminals) RemoteTerminalSend(ctx context.Context, _, _, text string) error {
	if s.gate != nil {
		s.came <- struct{}{}
		<-s.gate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.fail == nil {
		s.sent = append(s.sent, text)
	}
	return s.fail
}

func phoneSend(ctx context.Context, a *App, device, method string, req mesh.TaskSendRequest) (mesh.TaskSendResponse, error) {
	raw, _ := json.Marshal(req)
	out, err := a.HandleRemoteRequest(ctx, mesh.TrustedPeer{DeviceID: device, Role: mesh.RoleFull}, method, raw)
	resp, _ := out.(mesh.TaskSendResponse)
	return resp, err
}

func TestSendOnceTerminal(t *testing.T) {
	a := desktopTestApp(t)
	w, err := a.Workspaces.Create("ws", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := &slowTerminals{fail: fmt.Errorf("没送到")}
	a.Terminals = host
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "term-a", Terminal: &tasks.Terminal{Program: "claude"}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	req := mesh.TaskSendRequest{WorkspaceID: w.ID, SessionID: "term-a", Text: "机密内容", MessageID: "m1"}

	// A send that failed is tried again; one that went in is not, on either
	// method.
	if _, err := phoneSend(ctx, a, "phone", mesh.MethodTaskSend, req); err == nil {
		t.Fatal("no error")
	}
	host.fail = nil
	first, err := phoneSend(ctx, a, "phone", mesh.MethodTaskSend, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{mesh.MethodTaskSend, mesh.MethodTaskSendFiles} {
		if again, err := phoneSend(ctx, a, "phone", method, req); err != nil || again != first || first.SessionID != "term-a" {
			t.Fatal(again, err)
		}
	}
	if len(host.sent) != 1 {
		t.Fatalf("sent %q", host.sent)
	}
	// Another device's id, and messages without one, are their own.
	phoneSend(ctx, a, "tablet", mesh.MethodTaskSend, req)
	req.MessageID = ""
	phoneSend(ctx, a, "phone", mesh.MethodTaskSend, req)
	phoneSend(ctx, a, "phone", mesh.MethodTaskSend, req)
	if len(host.sent) != 4 {
		t.Fatalf("sent %q", host.sent)
	}

	// After a restart.
	path := filepath.Join(a.Layout.Root, "sent-messages.json")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "机密") || strings.Contains(string(b), "phone") {
		t.Fatalf("%s", b)
	}
	a.sent = sentOnce{}
	req.MessageID = "m1"
	if again, err := phoneSend(ctx, a, "phone", mesh.MethodTaskSend, req); err != nil || again != first || len(host.sent) != 4 {
		t.Fatal(again, err, host.sent)
	}

	// Bounded.
	for i := range maxSentOnce + 5 {
		a.sent.list = append(a.sent.list, sentMessage{Key: fmt.Sprint(i)})
	}
	req.MessageID = "m2"
	phoneSend(ctx, a, "phone", mesh.MethodTaskSend, req)
	if n := len(a.sent.list); n != maxSentOnce || a.sent.list[n-1].Key != onceKey(mesh.TrustedPeer{DeviceID: "phone"}, "m2") {
		t.Fatal(n)
	}
}

// The connection breaks while the message goes in; the phone's next try
// meets it on its way and gets its answer.
func TestSendOnceInFlight(t *testing.T) {
	a := desktopTestApp(t)
	w, err := a.Workspaces.Create("ws", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := &slowTerminals{came: make(chan struct{}, 9), gate: make(chan struct{})}
	a.Terminals = host
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "term-a", Terminal: &tasks.Terminal{Program: "claude"}}); err != nil {
		t.Fatal(err)
	}
	req := mesh.TaskSendRequest{WorkspaceID: w.ID, SessionID: "term-a", Text: "一次", MessageID: "m1"}
	type answer struct {
		resp mesh.TaskSendResponse
		err  error
	}
	got := make(chan answer, 3)
	try := func(ctx context.Context) {
		resp, err := phoneSend(ctx, a, "phone", mesh.MethodTaskSend, req)
		got <- answer{resp, err}
	}
	ctx, cut := context.WithCancel(context.Background())
	go try(ctx)
	<-host.came
	cut()
	go try(context.Background())
	go try(context.Background())
	time.Sleep(20 * time.Millisecond)
	close(host.gate)
	for range 3 {
		if r := <-got; r.err != nil || r.resp.SessionID != "term-a" {
			t.Fatal(r)
		}
	}
	if len(host.sent) != 1 {
		t.Fatalf("sent %q", host.sent)
	}
}

// A new conversation is made once, also when its first try failed after
// making it.
func TestSendOnceNewConversation(t *testing.T) {
	a := desktopTestApp(t)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "prompts")
	if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{
		Kind: "fake", Command: exe, Mode: "native", Args: []string{"-test.run=^$"},
		Env: []string{"ALCOVE_PROP_FAKE_RUNTIME=1", "FAKE_REPLY=" + exe, "FAKE_PROMPT_LOG=" + logFile, "GORACE=atexit_sleep_ms=0"},
	}); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(context.Background(), "ws", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req := mesh.TaskSendRequest{WorkspaceID: w.ID, Text: "新会话", RuntimeKind: "fake", MessageID: "m1",
		Attachments: []mesh.MobileAttachment{{Name: "a.txt", Data: []byte("x")}}}
	if err := os.WriteFile(logFile+".fail", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := phoneSend(ctx, a, "phone", mesh.MethodTaskSendFiles, req); err == nil {
		t.Fatal("no error")
	}
	os.Remove(logFile + ".fail")
	first, err := phoneSend(ctx, a, "phone", mesh.MethodTaskSendFiles, req)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := phoneSend(ctx, a, "phone", mesh.MethodTaskSendFiles, req); err != nil || again != first {
		t.Fatal(again, err)
	}
	list, err := a.Tasks.List(w.ID)
	if err != nil || len(list) != 1 || list[0].ID != first.SessionID || !strings.HasPrefix(first.SessionID, "chat-") {
		t.Fatalf("%+v %v", list, err)
	}
	if b, _ := os.ReadFile(logFile); string(b) != first.SessionID+"\tm1\n" {
		t.Fatalf("prompts: %q", b)
	}
	req.MessageID = "m2"
	if other, err := phoneSend(ctx, a, "phone", mesh.MethodTaskSendFiles, req); err != nil || other.SessionID == first.SessionID {
		t.Fatal(other, err)
	}
}

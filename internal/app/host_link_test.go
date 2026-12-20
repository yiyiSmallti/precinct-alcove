package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestHostLinkBridgeProcess(t *testing.T) {
	if dir := os.Getenv("ALCOVE_TEST_BRIDGE_DIR"); dir != "" {
		if err := BridgeHost(t.Context(), dir, os.Stdin, os.Stdout); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHostLinkAdminAndRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh")
	}
	root := t.TempDir()
	data := filepath.Join(root, "data")
	a, err := New(Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "127.0.0.1:0", ScratchDir: filepath.Join(root, "work")})
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	a.EnableHostHistory(sync.OnceFunc(func() { close(stopped) }))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer a.Close()
	defer cancel()
	if err = a.Mesh.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err = a.ServeWindows(ctx); err != nil {
		t.Fatal(err)
	}
	ws, err := a.EnsureWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Mesh.Peers.Upsert(mesh.TrustedPeer{DeviceID: "test-peer", DeviceName: "test"}); err != nil {
		t.Fatal(err)
	}
	status, err := HostControl(ctx, data, "status", "")
	if err != nil || !strings.Contains(status, "test-peer") || strings.Contains(status, "alcove-pair:") {
		t.Fatal(status, err)
	}
	code, err := HostControl(ctx, data, "pair", "")
	if err != nil {
		t.Fatal(err)
	}
	invite, err := mesh.DecodeInvite(code)
	if err != nil || invite.DeviceID != a.Identity.ID || invite.Token == "" {
		t.Fatal("missing invitation", err)
	}
	if _, err = HostControl(ctx, data, "revoke", "test-peer"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.Mesh.Peers.Get("test-peer"); ok || err != nil {
		t.Fatal(ok, err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALCOVE_TEST_BRIDGE_DIR", data)
	t.Setenv("TEST_BINARY", exe)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	if err = os.WriteFile(filepath.Join(root, "ssh"), []byte("#!/bin/sh\nexec \"$TEST_BINARY\" -test.run '^TestHostLinkBridgeProcess$'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	updates := make(chan LinkUpdate, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		FollowHost(ctx, hostlink.Link{Target: hostlink.Target{Kind: "ssh", Name: "worker"}}, func(mesh.RemoteNotification) {}, func(u LinkUpdate) { updates <- u })
	}()
	defer func() { cancel(); <-done }()
	next := func() LinkUpdate {
		select {
		case u := <-updates:
			return u
		case <-ctx.Done():
			t.Fatal("timeout")
			return LinkUpdate{}
		}
	}
	u := next()
	if u.Err != nil || u.Snapshot.ScratchID != ws.ID || u.Snapshot.Role != mesh.RoleFull {
		t.Fatalf("first snapshot: %v", u.Err)
	}
	if err = a.Tasks.Put(ws.ID, tasks.Task{ID: "chat-test", Title: "断线任务"}); err != nil {
		t.Fatal(err)
	}
	event := func(method, data string) {
		a.recordHostEvent(ws.ID, "r", alrt.Event{Method: method, Params: json.RawMessage(data)})
	}
	event("session.status", `{"sessionId":"chat-test","status":"running"}`)
	if _, err = HostControl(ctx, data, "stop", ""); err == nil || !strings.Contains(err.Error(), "1 个任务在运行") {
		t.Fatal("stopped a busy host", err)
	}
	u.Client.Close()
	if drop := next(); drop.Retry == 0 {
		t.Fatal("no reconnect", drop.Err)
	}
	event("session.event", `{"sessionId":"chat-test","event":{"seq":1,"type":"assistant/message","data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"断线时回复"}]}}}}`)
	u = next()
	if u.Err != nil || len(u.Snapshot.Tasks[ws.ID]) != 1 {
		t.Fatal("missing task", u.Err)
	}
	var resp HostTranscript
	if err = u.Client.Call(ctx, mesh.MethodTranscriptGet, mesh.TranscriptRequest{WorkspaceID: ws.ID, TaskID: "chat-test"}, &resp); err != nil || !resp.Running || len(resp.Snapshot.Entries) != 1 || resp.Snapshot.Entries[0].Text != "断线时回复" {
		t.Fatalf("recovery: %+v %v", resp, err)
	}
	event("session.status", `{"sessionId":"chat-test","status":"idle"}`)
	var saved events.Snapshot
	if err = a.Tasks.LoadTranscript(ws.ID, "chat-test", &saved); err != nil || len(saved.Entries) != 1 {
		t.Fatal(saved, err)
	}
	if _, err = HostControl(ctx, data, "stop-check", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
		t.Fatal("a check stopped the host")
	default:
	}
	if _, err = HostControl(ctx, data, "stop", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("not stopped")
	}
}

package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type replayDesktopHost struct {
	sent chan mesh.DesktopSend
}

func (h replayDesktopHost) HandleRemoteRequest(ctx context.Context, p mesh.TrustedPeer, method string, raw json.RawMessage) (any, error) {
	switch method {
	case mesh.MethodSnapshot:
		snap := remoteSnap("w")
		snap.Role = p.Role
		snap.DesktopEpoch = "epoch"
		snap.Tasks["w"][0].Runtime = "index"
		return snap, nil
	case mesh.MethodTranscriptGet:
		return mesh.TranscriptResponse{Found: true, Snapshot: events.Snapshot{Seq: 5, Entries: []events.Entry{{Kind: events.Assistant, Text: "断线期间的回答"}}}}, nil
	case mesh.MethodDesktopSend:
		var req mesh.DesktopSend
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		select {
		case h.sent <- req:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return mesh.TaskSendResponse{WorkspaceID: "w", SessionID: "chat-w"}, nil
	}
	return nil, errors.New("unexpected method")
}

func TestDesktopReconnectReplay(t *testing.T) {
	host := newMeshNode(t, "desktop-B", "127.0.0.1:0")
	local := newMeshNode(t, "desktop-A", "")
	h := replayDesktopHost{sent: make(chan mesh.DesktopSend, 2)}
	host.Handler = h
	s := &Shell{App: &app.App{Mesh: local}}
	local.OnPeerConnected = s.OnMeshPeerConnected
	code, _, err := host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rc, err := local.PairWithCode(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	s.SwitchToDevice(rc.DeviceID)
	defer s.SwitchToDevice("")
	wait := func(pred func() bool) {
		t.Helper()
		for {
			s.mu.Lock()
			ok := pred()
			s.mu.Unlock()
			if ok {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("timeout")
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	wait(func() bool { return clientAlive(s.remote.activeClient) })
	s.mu.Lock()
	v := s.views["w"]
	v.current = "chat-w"
	tk := v.tasks[v.current]
	tk.session.Status = "idle"
	tk.session.Entries = []*events.Entry{{Text: "旧消息"}}
	s.mu.Unlock()
	local.Disconnect(rc.DeviceID)
	wait(func() bool { return s.remote.activeClient == nil })
	s.mu.Lock()
	s.remoteSend(v, tk, "待补发", "", false)
	s.mu.Unlock()
	select {
	case msg := <-h.sent:
		if msg.Prompt.Text != "待补发" || msg.Prompt.SessionID != "chat-w" || msg.Epoch != "epoch" || msg.ID == "" {
			t.Fatalf("bad replay %+v", msg)
		}
	case <-ctx.Done():
		t.Fatal("message not replayed")
	}
	wait(func() bool {
		return s.remote.activeClient != rc && clientAlive(s.remote.activeClient) && len(tk.queued) == 0 && len(tk.session.Entries) == 1 && tk.session.Entries[0].Text == "断线期间的回答"
	})
}

func TestDesktopWindowTerminalAndUpload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	s, _ := newShell(t)
	defer s.HangUpTerminals()
	dir := t.TempDir()
	w, err := s.App.Workspaces.Create("测试", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, *w)
	s.mu.Unlock()
	host := newMeshNode(t, "desktop-host", "127.0.0.1:0")
	local := newMeshNode(t, "desktop-controller", "")
	host.Handler = s.App
	code, _, err := host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rc, err := local.PairWithCode(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "大图.png")
	data := bytes.Repeat([]byte("abc"), mesh.AttachmentChunkSize)
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	dest, err := uploadAttachment(ctx, rc, src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) || !strings.HasPrefix(dest, s.App.Layout.Root) {
		t.Fatal("wrong destination", dest, err)
	}
	req := mesh.TerminalStartRequest{WorkspaceID: w.ID, Program: "shell"}
	var result struct {
		SessionID string `json:"sessionId"`
	}
	if err := rc.Call(ctx, mesh.MethodTerminalStart, req, &result); err != nil {
		t.Fatal(err)
	}
	input := mesh.TerminalInputRequest{WorkspaceID: w.ID, SessionID: result.SessionID, Data: []byte("echo ok > remote-test.txt\r")}
	if err := rc.Call(ctx, mesh.MethodTerminalInput, input, nil); err != nil {
		t.Fatal(err)
	}
	for {
		b, _ := os.ReadFile(filepath.Join(dir, "remote-test.txt"))
		if strings.TrimSpace(string(b)) == "ok" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("no terminal input")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if _, alive := s.RemoteTerminalText(w.ID, result.SessionID); !alive {
		t.Fatal("web terminal not live")
	}
	if err := host.SetPeerRole("desktop-controller", mesh.RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	watch := mesh.TerminalWatchRequest{WorkspaceID: w.ID, SessionID: result.SessionID, Watch: true}
	var screen mesh.TerminalWatchResponse
	if err := rc.Call(ctx, mesh.MethodTerminalWatch, watch, &screen); err != nil || !screen.Alive || screen.Cols == 0 || screen.Rows == 0 {
		t.Fatal("只读终端画面", err)
	}
	watch.Watch = false
	watch.Gen = screen.Watch
	if err := rc.Call(ctx, mesh.MethodTerminalWatch, watch, nil); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{mesh.MethodTerminalStart, mesh.MethodTerminalInput, mesh.MethodTerminalResume, mesh.MethodAttachmentChunk, mesh.MethodTaskDelete, mesh.MethodTaskMerge, mesh.MethodDesktopSend} {
		if err := rc.Call(ctx, m, req, nil); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("role %s: %v", m, err)
		}
	}
}

func TestDesktopOfflineDeletionAndDraftEdit(t *testing.T) {
	s := &Shell{}
	peer := &mesh.RemoteClient{DeviceID: "other"}
	snap := remoteSnap("w")
	snap.Role = mesh.RoleFull
	s.applyRemoteSnapshotLocked(peer, snap)
	v := s.views["w"]
	v.current = "chat-w"
	s.remote.activeClient = nil
	s.remoteSend(v, v.tasks[v.current], "给旧任务的消息", "", false)
	s.remoteSend(v, nil, "旧草稿", "", false)
	if len(s.remote.offlineDraft) != 1 || len(v.tasks[v.current].queued) != 1 {
		t.Fatal("offline input was lost")
	}
	setDraft(&v.draft, "新草稿")
	next := remoteSnap("w")
	next.Role = mesh.RoleFull
	next.Tasks["w"] = nil
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "other"}, next)
	if len(v.tasks) != 0 || v.current != "" || v.draft != "新草稿" || len(s.remote.offlineDraft) != 0 {
		t.Fatal("stale task or draft after reconnect")
	}
}

func TestDesktopAttachmentName(t *testing.T) {
	for in, want := range map[string]string{
		"/tmp/图 1.png":        "图 1.png",
		"/tmp/a:b?\"c\".txt":  "a_b__c_.txt",
		"/tmp/line\nbreak.md": "line_break.md",
		"/tmp/trailing. ":     "trailing",
	} {
		if got := attachmentName(in); got != want && runtime.GOOS != "windows" {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

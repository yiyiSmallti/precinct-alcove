package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A Codex task rewinds as an Index one does, files included; its executor
// has no session here to fork, so the new session is rebuilt and says so.
// Another device can fork it through this window.
func TestChatAgentRewind(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	dir := t.TempDir()
	v.ws.Dir = dir
	const id = "chat-codex"
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: id, Title: "原任务", Runtime: "codex"})
	s.openTask(v, id)
	tk.session.Entries = []*events.Entry{
		{Key: "u1", Kind: events.User, Text: "第一步"},
		{Key: "a1", Kind: events.Assistant, Text: "做完第一步"},
		{Key: "u2", Kind: events.User, Text: "第二步"},
		{Key: "a2", Kind: events.Assistant, Text: "做完第二步"},
	}
	s.mu.Unlock()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !s.App.CaptureChatFiles(dir, "mark-2") {
		t.Fatal("capture")
	}
	s.App.MarkChatFiles(v.ws.ID, id, "mark-1", "第一步")
	s.App.MarkChatFiles(v.ws.ID, id, "mark-2", "第二步")
	if err := os.WriteFile(file, []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("回到这里") || !tt.HasText("从这条回复分叉") {
		t.Fatalf("missing controls: %v", tt.Texts())
	}

	// Another device forks the first reply.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan mesh.TaskChatResponse, 1)
	go func() {
		resp, err := s.RemoteChat(ctx, mesh.TaskChatRequest{WorkspaceID: v.ws.ID, SessionID: id, Kind: events.Assistant, Text: "做完第一步"})
		if err != nil {
			t.Error(err)
		}
		done <- resp
	}()
	var resp mesh.TaskChatResponse
	until(t, tt, s, func() bool {
		select {
		case resp = <-done:
			return true
		default:
			return false
		}
	})
	fork := v.tasks[resp.SessionID]
	if fork == nil || !resp.Rebuilt || fork.meta.ForkedFrom != id || !fork.meta.Rebuilt || len(fork.session.Entries) != 2 {
		t.Fatalf("fork %+v %+v", resp, fork)
	}
	if v.current != id {
		t.Fatal("another device's fork took the window's place")
	}

	// Rewind to the second message, files and all.
	s.mu.Lock()
	tk.input = "草稿"
	s.startChatAction(v, tk, 2, &chatAction{})
	s.mu.Unlock()
	until(t, tt, s, func() bool { return tk.branch == nil || !tk.branch.loading })
	if tk.branch == nil || !tk.branch.available || tk.branch.files == nil {
		t.Fatalf("no restore option: %s %+v", s.notice, tk.branch)
	}
	if err := tt.Click("回退对话和文件"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	until(t, tt, s, func() bool { return tk.branch == nil || tk.branch.failure != "" })
	n := v.tasks[v.current]
	if n == tk || !n.meta.Rebuilt || n.input != "草稿\n\n第二步" || len(n.session.Entries) != 2 {
		t.Fatalf("rewind failed: %+v %q %v", n.meta, n.input, tt.Texts())
	}
	if b, _ := os.ReadFile(file); string(b) != "before" {
		t.Fatal("files not restored")
	}
	if _, ok := s.App.Tasks.Get(v.ws.ID, id); ok {
		t.Fatal("old task is still listed")
	}
	if fork.meta.ForkedFrom != n.meta.ID {
		t.Fatal("fork points at the replaced task")
	}
	tt.Frame()
	if !tt.HasText("执行者不支持回退会话，这是重建的新会话，之前的对话随第一条消息带上") {
		t.Fatalf("no rebuilt note: %v", tt.Texts())
	}
	prompt, _ := s.App.RebuiltPrompt(v.ws.ID, n.meta.ID, "第二步")
	if !strings.Contains(prompt, "做完第一步") || strings.Contains(prompt, "做完第二步") {
		t.Fatalf("history %q", prompt)
	}
	// The first message shows only the user's words.
	s.mu.Lock()
	n.session.Entries = append(n.session.Entries, &events.Entry{Key: "u3", Kind: events.User, Text: agents.WithRebuild("隐藏的历史记录", "新的问题")})
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("新的问题") || strings.Contains(strings.Join(tt.Texts(), "\n"), "隐藏的历史记录") {
		t.Fatalf("rebuilt message shown whole: %v", tt.Texts())
	}
}

// A device that controls this one forks a task over the mesh: this
// window does it; a device with read-only access cannot.
func TestChatAgentFromAnotherDevice(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.Workspaces.Create("测试", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, *w)
	v := s.view(w.ID)
	const id = "chat-pi"
	tk := s.addTask(v, tasks.Task{ID: id, Title: "原任务", Runtime: "pi"})
	tk.session.Entries = []*events.Entry{
		{Key: "u1", Kind: events.User, Text: "问题"},
		{Key: "a1", Kind: events.Assistant, Text: "回答"},
	}
	s.mu.Unlock()
	host := newMeshNode(t, "chat-host", "127.0.0.1:0")
	local := newMeshNode(t, "chat-controller", "")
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
	req := mesh.TaskChatRequest{WorkspaceID: w.ID, SessionID: id, Kind: events.Assistant, Text: "回答"}
	call := func() (mesh.TaskChatResponse, error) {
		var resp mesh.TaskChatResponse
		done := make(chan error, 1)
		go func() { done <- rc.Call(ctx, mesh.MethodTaskChat, req, &resp) }()
		for {
			select {
			case err := <-done:
				return resp, err
			default:
				tt.Frame() // the window's thread does the work
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
	if err := host.SetPeerRole("chat-controller", mesh.RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := call(); err == nil {
		t.Fatal("read-only device forked a task")
	}
	if err := host.SetPeerRole("chat-controller", mesh.RoleFull); err != nil {
		t.Fatal(err)
	}
	resp, err := call()
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	fork := v.tasks[resp.SessionID]
	s.mu.Unlock()
	if fork == nil || fork.meta.ForkedFrom != id || !resp.Rebuilt {
		t.Fatalf("fork %+v %+v", resp, fork)
	}
	if saved, ok := s.App.Tasks.Get(w.ID, resp.SessionID); !ok || !saved.Rebuilt {
		t.Fatal("fork not saved")
	}
	req.Text = "没有这条"
	if _, err := call(); err == nil {
		t.Fatal("forked at a row that is not there")
	}
}

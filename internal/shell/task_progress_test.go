package shell

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The line an agent left about its task shows on the sidebar's second line
// and on the board row, with when it was written.
func TestTaskProgressShown(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	v := taskPage(t, s, t.TempDir())
	meta := tasks.Task{ID: "chat-note", Title: "补接口测试", Runtime: "index"}
	// Saved too, so that a reload of the folder's tasks keeps it.
	if err := s.App.Tasks.Put(v.ws.ID, meta); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = PageTasks
	s.index[v.ws.ID] = append(s.index[v.ws.ID], meta)
	s.addTask(v, meta)
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("测试 · 接口改完了，在补测试 · 刚刚") {
		t.Fatal("a line before any was written")
	}
	if _, err := s.App.SetTaskProgress(v.ws.ID, "chat-note", "接口改完了，在补测试", "测试"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("进度：测试 · 接口改完了，在补测试 · 刚刚") {
		t.Fatalf("the board does not show it: %v", tt.Texts())
	}
	s.mu.Lock()
	// Set in memory: saving the settings may reload the folders, and this
	// test's folder is not saved.
	s.settings.Interface.TaskDetail = true
	s.mu.Unlock()
	tt.Frame()
	n := 0
	for _, text := range tt.Texts() {
		if text == "测试 · 接口改完了，在补测试 · 刚刚" {
			n++
		}
	}
	if n < 1 {
		t.Fatalf("the sidebar does not show it: %v", tt.Texts())
	}
	if got := progressTip(app.TaskProgress{Note: "好", Stage: "写代码", At: time.Now()}); got != "写代码 · 好\n更新于 刚刚" {
		t.Fatal(got)
	}
}

// 拒绝 on 待处理 takes the line written under it as the reason, and the
// task is told it.
func TestInboxDeniesWithReason(t *testing.T) {
	type told struct{ ws, sid, text string }
	got := make(chan told, 1)
	old := tellAfterRefusal
	tellAfterRefusal = func(_ *app.App, ws, sid, text string) { got <- told{ws, sid, text} }
	t.Cleanup(func() { tellAfterRefusal = old })

	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-deny")
	done := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r-deny", SessionID: "chat-deny", ToolName: "bash",
			CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "要删掉生产库的表"}})
		done <- out
	}()
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	s.mu.Lock()
	s.page = PageWaiting
	s.mu.Unlock()
	tt.Frame()
	if got := opinionHint("ap:r-deny"); !strings.Contains(got, "拒绝") {
		t.Fatal(got)
	}
	if err := tt.Click("一行意见"); err != nil {
		t.Fatal(err)
	}
	tt.Type("别动生产库，用测试库")
	tt.Frame()
	if err := tt.Click("拒绝"); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		if out != alrt.Rejected {
			t.Fatalf("answered %q", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("拒绝 did not answer")
	}
	select {
	case m := <-got:
		if m.ws != v.ws.ID || m.sid != "chat-deny" || !strings.Contains(m.text, "别动生产库，用测试库") {
			t.Fatal(m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reason was not sent")
	}
	if *s.inboxText("opinion:ap:r-deny") != "" {
		t.Fatal("the reason stays in the line")
	}
}

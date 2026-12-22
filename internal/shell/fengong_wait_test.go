package shell

// A subagent that waits on the user waits on the task that started it: the
// task's row in the sidebar says so, its page holds the card, the card names
// the subagent it came from, and 等你处理 names the task.
// Failure modes, written before the code:
//   - a subagent's confirmation shows on whatever task the user has open,
//     instead of the task that started the subagent;
//   - the task's row, the workspace's count and the 分工 rail still say
//     进行中 while a subagent waits on the user;
//   - the card says nothing about which subagent stopped;
//   - 等你处理 names no task for a subagent's request, so the user cannot
//     tell which one to open.

import (
	"context"
	"testing"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestSubagentWaitsOnItsTask: two subagents, the second's own session asks
// for a confirmation; it waits on the task that started it, and nowhere
// else.
func TestSubagentWaitsOnItsTask(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1120, 900)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-fg", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
		{"sub-b", "写更新说明"},
	}, false)
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-fg"]
		return tk != nil && len(subagents(tk)) == 2
	})
	// Another task, to have open in place of the one the subagent waits on.
	openPage(s, v, "chat-other")

	done := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r-w", SessionID: "sub-b", ToolName: "write",
			CallID: "t1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "要把更新说明写到工作区外"}})
		done <- out
	}()
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })

	// The task's row on 任务 says it waits; the card is not on another
	// task's page.
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("等你确认") {
		t.Fatalf("the task's row does not wait; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	s.page = pageWS + v.ws.ID
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("要把更新说明写到工作区外") {
		t.Fatalf("a card on a task that did not start the subagent; texts: %v", tt.Texts())
	}

	// On the task that started it, the card is there and names the subagent.
	openPage(s, v, "chat-fg")
	tt.Frame()
	if !tt.HasText("要把更新说明写到工作区外") {
		t.Fatalf("no card on the task that started the subagent; texts: %v", tt.Texts())
	}
	if !tt.HasText("子代理 · 写更新说明") {
		t.Fatalf("the card does not name its subagent; texts: %v", tt.Texts())
	}
	if !tt.HasText(wordWaits + " 1 · 进行中 1") {
		t.Fatalf("waiting child was counted as running: %v", tt.Texts())
	}
	clickLine(t, tt, "交给 2 个子代理")
	s.mu.Lock()
	v.tasks["chat-fg"].sideAgents.folded = true // the sidebar names it too
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("子代理 sub-b") {
		t.Fatalf("manual fold did not hide child: %v", tt.Texts())
	}
	if err := tt.Click("子代理 · 写更新说明"); err != nil {
		t.Fatal(err)
	}

	tt.Frame()
	if !tt.HasText("写更新说明\n这是交给它的完整任务。") || tt.HasText("改 build.sh 的路径解析\n") {
		t.Fatalf("source did not reveal just the waiting child: %v", tt.Texts())
	}

	// 等你处理 names the task and the subagent it waits on.
	s.mu.Lock()
	s.page = PageWaiting
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("要把更新说明写到工作区外") {
		t.Fatalf("等你处理 has no card; texts: %v", tt.Texts())
	}
	if !tt.HasText("把这件事拆开做 · 子代理 写更新说明") {
		t.Fatalf("等你处理 does not name the task; texts: %v", tt.Texts())
	}

	// Allowed once: everything goes back to running.
	if err := tt.Click("允许"); err != nil {
		t.Fatal(err)
	}
	if out := <-done; out != alrt.AllowedOnce {
		t.Errorf("outcome %q", out)
	}
	until(t, tt, s, func() bool { return len(v.approvals) == 0 })
	openPage(s, v, "chat-fg")
	tt.Frame()
	if tt.HasText("拒绝") {
		t.Fatalf("the card stays after it was answered; texts: %v", tt.Texts())
	}
	if tt.HasText("等你确认") {
		t.Fatalf("the task still says it waits; texts: %v", tt.Texts())
	}
}

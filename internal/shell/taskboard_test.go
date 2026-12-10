package shell

// The task page's 分工全图: you, the assistant each piece of work in progress
// is with, the executor carrying it out and the device it runs on, the four
// columns drawn over the lists while anything is going.
// Failure modes, written before the code:
//   - the page lists the work without saying who has it and where it runs,
//     so the user reads row after row to tell;
//   - the bots' cards are one pile, so which bot took which, and on which
//     device, is only in each row's second line;
//   - the map counts work that is over, or misses one that waits;
//   - a wait reads like a run, so what is stuck on the user is not what
//     catches the eye;
//   - the map is four columns in a window too narrow for them, and the
//     device column goes off the page.

import (
	"context"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestTasksBoardShowsWhoWorksWhere: three pieces of work going, an Index
// task at work with two subagents, a wait of the user's, and a bot's card
// on another device, read off the 分工全图: who, what, and where.
func TestTasksBoardShowsWhoWorksWhere(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 1000)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-board", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
		{"sub-b", "写更新说明"},
	}, false)
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-board"]
		return tk != nil && len(subagents(tk)) == 2 && tk.session.Running()
	})
	// A task of the user's waiting on a confirmation.
	openPage(s, v, "chat-wait")
	done := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r-b", SessionID: "chat-wait", ToolName: "bash",
			CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "要把报告写到工作区外"}})
		done <- out
	}()
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	// A bot's card at work on another device.
	home := s.App.Identity.ID
	if _, err := s.App.Board.Put(board.Card{ID: "card-1", Title: "整理 12 月的周报素材", Assignee: "maker", Home: home, Origin: "me",
		State: board.Running, Hand: &board.Hand{Device: "d2", DeviceName: "另一台 Mac", State: board.HandOpen}}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.page = PageTasks
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.board) > 0 && !s.bots.loading })
	tt.Frame()

	for _, want := range []string{"分工全图", "你", "Index", "Loom", s.localDeviceName(), "另一台 Mac",
		"2 在跑 · 1 等你", "2 个子代理", "整理 12 月的周报素材"} {
		if !tt.HasText(want) {
			t.Fatalf("%q is not on the board; texts: %v", want, tt.Texts())
		}
	}
	// The bots' cards are under the bot that took them, not in one pile.
	if tt.HasText("bot 接的活") {
		t.Fatalf("the cards are still one pile; texts: %v", tt.Texts())
	}
	// The board takes the four columns: 你, 助手, 执行者 and 设备.
	for _, want := range []string{"助手", "执行者", "设备"} {
		if !tt.HasText(want) {
			t.Fatalf("no %s column; texts: %v", want, tt.Texts())
		}
	}

	// The card's node opens the bot's conversation.
	if err := tt.Click("整理 12 月的周报素材"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page != botPage(home, "maker") {
		t.Fatalf("the card's node opened %q", page)
	}
	done <- ""
}

// TestTasksBoardOnlyWithWorkInProgress: a page whose tasks are all over
// holds no 分工全图.
func TestTasksBoardOnlyWithWorkInProgress(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-done"}
	r.user(s, "整理待办")
	r.tool(s, "c1", "read", `{"file_path":"notes/meeting.md"}`, "ok", true)
	r.say(s, 1, 1, "整理好了。")
	openPage(s, v, "chat-done")
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("分工全图") {
		t.Fatalf("a board with nothing in progress; texts: %v", tt.Texts())
	}
}

// TestTasksBoardInANarrowWindow: a window too narrow for four columns holds
// the board as a list by assistant, each row naming its device, and nothing
// runs off the page.
func TestTasksBoardInANarrowWindow(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1000, 900)
	v := taskPage(t, s, t.TempDir())
	taskWithSubagents(t, s, v, "chat-narrow", []struct{ child, task string }{
		{"sub-a", "改 build.sh 的路径解析"},
		{"sub-b", "写更新说明"},
	}, false)
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-narrow"]
		return tk != nil && len(subagents(tk)) == 2 && tk.session.Running()
	})
	home := s.App.Identity.ID
	if _, err := s.App.Board.Put(board.Card{ID: "card-n", Title: "整理 12 月的周报素材", Assignee: "maker", Home: home, Origin: "me",
		State: board.Running, Hand: &board.Hand{Device: "d2", DeviceName: "另一台 Mac", State: board.HandOpen}}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.page = PageTasks
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.board) > 0 && !s.bots.loading })
	tt.Frame()

	for _, want := range []string{"分工全图", "Index", "Loom", "另一台 Mac", "整理 12 月的周报素材"} {
		if !tt.HasText(want) {
			t.Fatalf("%q is not on the narrow board; texts: %v", want, tt.Texts())
		}
	}
	if tt.HasText("执行者") {
		t.Fatalf("the narrow board still has a 执行者 column; texts: %v", tt.Texts())
	}
	// Nothing is drawn off the window's edge.
	for _, title := range []string{"整理 12 月的周报素材", "另一台 Mac"} {
		r, ok := tt.Find(title)
		if !ok {
			t.Fatalf("no %q", title)
		}
		if r.X < 0 || r.X+r.W > 1000 {
			t.Fatalf("%q runs off the page: %.1f+%.1f", title, r.X, r.W)
		}
	}
}

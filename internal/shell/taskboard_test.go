package shell

// The task page's board: every one of the user's tasks in the column of how
// it is going — 进行中, 等你确认, 已完成, 失败 — each card saying what it is,
// where it runs, who carries it out and what it changed, and opening the task
// on a click. The list and the board switch, and the choice is kept.
// Failure modes, written before the code:
//   - a task lands in the wrong column, so a run reads as a wait;
//   - an empty column shows no head nor its 0, so the four states do not read
//     at a glance;
//   - a card says nothing of where it runs or what it changed;
//   - the read-only filter lets the sessions that cannot go on back in.

import (
	"context"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// boardSpan is where the four columns begin and end in the frame's texts:
// the index of each column's head and the count under it, and where the
// next column starts.
type boardSpan struct {
	start, end int    // text indexes in [start, end)
	count      string // the "0"/"1"/… right after the head
}

// boardSpans finds the four columns in the last frame, in their order.
func boardSpans(t *testing.T, texts []string) [4]boardSpan {
	t.Helper()
	heads := []string{"进行中", "等你确认", "已完成", "失败"}
	var out [4]boardSpan
	cursor := 0
	for i, head := range heads {
		at := -1
		for j := cursor; j < len(texts); j++ {
			if texts[j] == head {
				at = j
				break
			}
		}
		if at < 0 {
			t.Fatalf("no %q column in %v", head, texts)
		}
		if at+1 >= len(texts) {
			t.Fatalf("%q has no count after it", head)
		}
		out[i].start = at
		out[i].count = texts[at+1]
		cursor = at + 1
	}
	for i := range out {
		if i+1 < len(out) {
			out[i].end = out[i+1].start
		} else {
			out[i].end = len(texts)
		}
	}
	return out
}

// inColumn reports whether a task's title sits in column i.
func (sp boardSpan) inColumn(texts []string, title string) bool {
	for j := sp.start; j < sp.end; j++ {
		if texts[j] == title {
			return true
		}
	}
	return false
}

// TestTasksBoardGroupsByStatus: four tasks in the four states read off the
// board in the right columns, the counts matching, and a click opens the
// task.
func TestTasksBoardGroupsByStatus(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 1000)
	v := taskPage(t, s, t.TempDir())

	// Two at work.
	for _, sid := range []string{"chat-run1", "chat-run2"} {
		r := &ev{sid: sid}
		r.status(s, "running")
		r.user(s, "跑着的活儿"+sid)
	}
	// One done.
	d := &ev{sid: "chat-done"}
	d.user(s, "做完的活儿")
	d.say(s, 1, 1, "好了。")
	// One failed: its turn ended in an error.
	f := &ev{sid: "chat-fail"}
	f.user(s, "出错的活儿")
	f.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "error",
		"error": map[string]any{"message": "529 overloaded", "code": "OVERLOADED"}}})
	// One waiting on the user's confirmation.
	openPage(s, v, "chat-wait")
	done := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r-w", SessionID: "chat-wait", ToolName: "bash",
			CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "要把报告写到工作区外"}})
		done <- out
	}()
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })

	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	spans := boardSpans(t, tt.Texts())
	if spans[0].count != "2" {
		t.Errorf("进行中 holds %q, want 2", spans[0].count)
	}
	for i, want := range []string{"1", "1", "1"} {
		if spans[i+1].count != want {
			t.Errorf("%s holds %q, want 1", []string{"", "", "等你确认", "已完成", "失败"}[i+2], spans[i+1].count)
		}
	}
	texts := tt.Texts()
	cases := []struct {
		col   int
		title string
	}{
		{0, "跑着的活儿chat-run1"},
		{0, "跑着的活儿chat-run2"},
		{1, "改问候"},
		{2, "做完的活儿"},
		{3, "出错的活儿"},
	}
	for _, c := range cases {
		if !spans[c.col].inColumn(texts, c.title) {
			t.Errorf("%q is not in column %d; texts: %v", c.title, c.col, texts)
		}
	}

	// A card opens its task.
	if err := tt.Click("跑着的活儿chat-run1"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	cur := v.current
	s.mu.Unlock()
	if cur != "chat-run1" {
		t.Fatalf("the card opened %q", cur)
	}
	done <- ""
}

// TestTasksBoardEmptyColumnShowsZero: a state with nothing in it keeps its
// head and its 0.
func TestTasksBoardEmptyColumnShowsZero(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	d := &ev{sid: "chat-done"}
	d.user(s, "做完的活儿")
	d.say(s, 1, 1, "好了。")
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	spans := boardSpans(t, tt.Texts())
	if spans[2].count != "1" {
		t.Errorf("已完成 holds %q, want 1", spans[2].count)
	}
	for _, i := range []int{0, 1, 3} {
		if spans[i].count != "0" {
			t.Errorf("an empty column holds %q, want 0", spans[i].count)
		}
	}
	_ = v
}

// TestTasksReadOnlyFilter: narrowing to the read-only sessions leaves only
// those, and the board keeps the rest out.
func TestTasksReadOnlyFilter(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())

	// One session whose runtime is gone (dsh, not ready here) is read-only.
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-ro", Title: "留在旧运行时里的会话"})
	s.mu.Unlock()
	ro := &ev{sid: "chat-ro"}
	ro.user(s, "留在旧运行时里的会话")
	ro.say(s, 1, 1, "旧的回答。")
	// One on Index carries on.
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-live", Title: "能继续的活儿", Runtime: alrt.KindIndex})
	s.mu.Unlock()
	live := &ev{sid: "chat-live"}
	live.user(s, "能继续的活儿")
	live.say(s, 1, 1, "继续。")

	s.mu.Lock()
	s.page = PageTasks
	if !s.readOnly(v.tasks["chat-ro"]) {
		s.mu.Unlock()
		t.Fatal("the dsh session is not read-only, cannot test the filter")
	}
	s.mu.Unlock()
	tt.Frame()

	// Both are on the board to start with.
	if !tt.HasText("能继续的活儿") || !tt.HasText("留在旧运行时里的会话") {
		t.Fatalf("both tasks should be on the board; texts: %v", tt.Texts())
	}

	if err := tt.Click("筛选 只读对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	texts := tt.Texts()
	spans := boardSpans(t, texts)
	// The board still names the four columns; the writable session is gone
	// from it (it may still show in the sidebar tree).
	boardLive := false
	for _, sp := range spans {
		if sp.inColumn(texts, "能继续的活儿") {
			boardLive = true
		}
	}
	if boardLive {
		t.Fatalf("the writable session is still on the read-only board; texts: %v", texts)
	}
	found := false
	for _, sp := range spans {
		if sp.inColumn(texts, "留在旧运行时里的会话") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the read-only session is not on the board; texts: %v", texts)
	}
}

// TestTasksViewSwitchKept: the list and the board switch, and the choice is
// remembered in the settings.
func TestTasksViewSwitchKept(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	d := &ev{sid: "chat-done"}
	d.user(s, "做完的活儿")
	d.say(s, 1, 1, "好了。")
	s.mu.Lock()
	s.page = PageTasks
	s.settings.TaskView = ""
	s.mu.Unlock()
	tt.Frame()

	// The board by default: its columns.
	if !tt.HasText("进行中") || !tt.HasText("等你确认") {
		t.Fatalf("the board is not the default view; texts: %v", tt.Texts())
	}
	if err := tt.Click("切换到列表视图"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.settings.TaskView == "list" })
	tt.Frame()
	if tt.HasText("等你确认") && tt.HasText("失败") {
		// Columns are gone in the list; its groups are there.
		if !tt.HasText("最近") && !tt.HasText("等你处理") {
			t.Fatalf("the list view did not show its groups; texts: %v", tt.Texts())
		}
	}
	if err := tt.Click("切换到看板视图"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.settings.TaskView == "board" })
	_ = v
}

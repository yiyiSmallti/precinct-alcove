package shell

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// pickBoardTasks is a workspace on 看板 with tasks named by names, the first
// the newest.
func pickBoardTasks(t *testing.T, s *Shell, names ...string) *wsView {
	t.Helper()
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	defer s.mu.Unlock()
	at := time.Now().Add(-time.Hour)
	for i, name := range names {
		when := at.Add(-time.Duration(i) * time.Minute)
		s.addTask(v, tasks.Task{ID: "chat-" + name, Title: name, Runtime: "index", CreatedAt: when, UpdatedAt: when})
	}
	s.page = PageTasks
	return v
}

// popMenu right-clicks label and chooses item from the menu drawn in the
// window.
func popMenu(t *testing.T, tt *ui.Tester, label, item string) {
	t.Helper()
	see(t, tt, label)
	if err := tt.RightClick(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	click(t, tt, item)
}

// wantPicked checks which tasks are chosen, by title.
func wantPicked(t *testing.T, s *Shell, want ...string) {
	t.Helper()
	s.locked(func() {
		var got []string
		for _, p := range s.pickedTasks() {
			got = append(got, p.tk.meta.Title)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("chosen %v, want %v", got, want)
		}
	})
}

func TestTaskPicksAddAndRange(t *testing.T) {
	s, tt := newShell(t)
	pickBoardTasks(t, s, "甲", "乙", "丙", "丁")
	click(t, tt, "任务：甲")
	wantPicked(t, s)
	s.locked(func() {
		var got []string
		for _, ref := range s.taskPicks.order[pickBoard] {
			got = append(got, strings.TrimPrefix(ref.ID, "chat-"))
		}
		if !slices.Equal(got, []string{"甲", "乙", "丙", "丁"}) {
			t.Fatalf("board order %v", got)
		}
	})

	// ⌘ adds to the task opened, and takes one out again.
	clickWith(t, tt, ui.Cmd, "任务：丙")
	wantPicked(t, s, "甲", "丙")
	see(t, tt, "已选 2 个任务")
	clickWith(t, tt, ui.Cmd, "任务：甲")
	wantPicked(t, s, "丙")
	clickWith(t, tt, ui.Cmd, "任务：丁")
	wantPicked(t, s, "丙", "丁")
	// Shift chooses from the last ⌘-clicked on, alone; ⌘⇧ keeps what was
	// chosen.
	clickWith(t, tt, ui.Shift, "任务：乙")
	wantPicked(t, s, "乙", "丙", "丁")
	clickWith(t, tt, ui.Cmd, "任务：乙")
	wantPicked(t, s, "丙", "丁")
	clickWith(t, tt, ui.Cmd|ui.Shift, "任务：甲")
	wantPicked(t, s, "甲", "乙", "丙", "丁")
	see(t, tt, "已选 4 个任务")
	s.locked(func() {
		if s.page != PageTasks {
			t.Error("choosing opened a task")
		}
	})

	// Esc chooses none; a plain click previews one, as before.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	wantPicked(t, s)
	if tt.HasText("已选 ") {
		t.Fatal("the bar stays with nothing chosen")
	}
	clickWith(t, tt, ui.Cmd, "任务：乙")
	clickWith(t, tt, ui.Cmd, "任务：丁")
	click(t, tt, "任务：丙")
	wantPicked(t, s)
	s.locked(func() {
		if r, ok := s.selectedTaskRow(s.boardRows()); !ok || r.title != "丙" {
			t.Errorf("a plain click does not preview its task: %+v", r.title)
		}
	})
}

// A task stopped with the others: those that stop, stop; the summary names
// those that did not and why.
func TestTaskBatchStopSaysWhatFailed(t *testing.T) {
	s, tt := newShell(t)
	v := pickBoardTasks(t, s, "甲", "乙", "丙")
	var stuck, starting, idle *taskView
	s.locked(func() {
		stuck, starting, idle = v.tasks["chat-甲"], v.tasks["chat-乙"], v.tasks["chat-丙"]
		stuck.session.Status = "running" // no runtime takes the cancel
		starting.starting = true
	})
	clickWith(t, tt, ui.Cmd, "任务：甲")
	clickWith(t, tt, ui.Cmd, "任务：乙")
	clickWith(t, tt, ui.Cmd, "任务：丙")
	see(t, tt, "已选 3 个任务")
	popMenu(t, tt, "任务：甲", "停止")
	until(t, tt, s, func() bool { return starting.stopping && strings.Contains(stuck.err, "停不下来") })
	s.locked(func() {
		if s.notice != "" {
			t.Fatalf("told before every task answered: %s", s.notice)
		}
	})
	// The runtime ends the starting turn.
	s.locked(func() { starting.starting, starting.stopping = false, false })
	until(t, tt, s, func() bool { return s.notice != "" })
	s.locked(func() {
		n := s.notice
		if !strings.Contains(n, "批量停止：1 个完成，2 个没有完成。") || !strings.Contains(n, "「甲」：停不下来") ||
			!strings.Contains(n, "「丙」：没有在运行") || strings.Contains(n, "「乙」") {
			t.Fatalf("summary: %s", n)
		}
		if idle.stopping || idle.err != "" {
			t.Fatal("an idle task was touched")
		}
	})
	if !tt.HasText("批量停止：1 个完成") {
		t.Fatalf("the summary is not shown; texts: %v", tt.Texts())
	}
}

// Several tasks deleted from the sidebar's menu: asked first, naming how
// many, then gone, the others left.
func TestTaskBatchDeleteAsksFirst(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 1000)
	w, err := s.App.CreateWorkspace(context.Background(), "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"甲", "乙", "丙"} {
		at := time.Now().Add(-time.Duration(i) * time.Minute)
		if err := s.App.Tasks.Put(w.ID, tasks.Task{ID: "chat-" + name, Title: name, Runtime: "index", CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	s.reload()
	s.locked(func() { s.page = PageWaiting })
	until(t, tt, s, func() bool { return !s.bots.loading })
	clickWith(t, tt, ui.Cmd, "甲")
	clickWith(t, tt, ui.Cmd, "乙")
	see(t, tt, "已选 2 个任务")
	popMenu(t, tt, "乙", "删除…")
	see(t, tt, "删除 2 个任务？")
	if !tt.HasText("「甲」、「乙」") {
		t.Fatalf("the question does not name them; texts: %v", tt.Texts())
	}
	click(t, tt, "取消")
	s.locked(func() {
		if len(s.view(w.ID).tasks) != 3 {
			t.Fatal("deleted without a yes")
		}
	})
	popMenu(t, tt, "甲", "删除…")
	click(t, tt, "删除 2 个任务")
	v := s.view(w.ID)
	until(t, tt, s, func() bool { return v.tasks["chat-甲"] == nil && v.tasks["chat-乙"] == nil })
	s.saves.pending.Wait()
	for _, id := range []string{"chat-甲", "chat-乙"} {
		if _, ok := s.App.Tasks.Get(w.ID, id); ok {
			t.Fatalf("%s is still stored", id)
		}
	}
	if _, ok := s.App.Tasks.Get(w.ID, "chat-丙"); !ok {
		t.Fatal("deleted one that was not chosen")
	}
	wantPicked(t, s)
	s.locked(func() {
		if s.notice != "" {
			t.Fatalf("a clean delete reports: %s", s.notice)
		}
	})
}

// Approvals answered together on 待处理: 允许 lets the plain ones through
// once and leaves the one that deletes files to be answered on its own.
func TestInboxBatchAllowSkipsRisky(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-many"}
	r.status(s, "running")
	r.user(s, "整理一下")
	openPage(s, v, "chat-many")
	r.tool(s, "c1", "fetch", `{"url":"https://example.com"}`, "", false)
	r.tool(s, "c2", "bash", `{"command":"rm -rf build && go test ./..."}`, "", false)
	r.tool(s, "c3", "write", `{"file_path":"notes.md","content":"x"}`, "", false)
	var as []*approval
	for i, tool := range []string{"fetch", "bash", "write"} {
		id := string(rune('1' + i))
		as = append(as, &approval{runtimeID: "rt1", answer: make(chan string, 1),
			req: alrt.ApprovalRequest{RequestID: "r" + id, SessionID: "chat-many", ToolName: tool, CallID: "c" + id, Reason: "在工作区外"}})
	}
	s.locked(func() {
		v.approvals = append(v.approvals, as...)
		s.page = PageWaiting
	})
	click(t, tt, "要在工作区外访问网页")
	clickWith(t, tt, ui.Shift, "要在工作区外写入文件")
	see(t, tt, "已选 3 项审批")
	see(t, tt, "会删除文件或丢掉改动")
	see(t, tt, "需逐个处理")
	click(t, tt, "允许 2 项")
	for i, want := range []string{alrt.AllowedOnce, "", alrt.AllowedOnce} {
		got := ""
		select {
		case got = <-as[i].answer:
		default:
		}
		if got != want {
			t.Errorf("approval %d answered %q, want %q", i+1, got, want)
		}
	}
	s.locked(func() {
		if s.inboxSel != "ap:r2" || as[1].answered {
			t.Fatalf("the risky one is not left to answer: %q", s.inboxSel)
		}
		if ds := v.tasks["chat-many"].decided; len(ds) != 2 || ds[0].choice != "允许" {
			t.Fatalf("answers not kept: %+v", ds)
		}
	})
	tt.Frame()
	if tt.HasText("已选 ") {
		t.Fatal("still chosen")
	}

	// 拒绝 goes for the risky ones too.
	more := &approval{runtimeID: "rt1", answer: make(chan string, 1),
		req: alrt.ApprovalRequest{RequestID: "r4", SessionID: "chat-many", ToolName: "fetch", Reason: "在工作区外"}}
	s.locked(func() { v.approvals = append(v.approvals, more) })
	tt.Frame()
	clickWith(t, tt, ui.Cmd, "要在工作区外运行命令")
	clickWith(t, tt, ui.Cmd, "要在工作区外访问网页")
	see(t, tt, "已选 2 项审批")
	click(t, tt, "拒绝 2 项")
	for _, a := range []*approval{as[1], more} {
		got := ""
		select {
		case got = <-a.answer:
		default:
		}
		if got != alrt.Rejected {
			t.Errorf("%s answered %q", a.req.RequestID, got)
		}
	}
}

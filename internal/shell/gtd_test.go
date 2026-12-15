package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestGTDMenu(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1120, 760)
	w, err := s.App.CreateWorkspace(t.Context(), "产品迭代", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	s.mu.Lock()
	s.focus(w.ID)
	s.settings.SidebarGTD = true
	v := s.view(w.ID)
	tk := s.addTask(v, tasks.Task{ID: "chat-gtd", Title: "整理发布清单", GTD: tasks.GTDLater, CreatedAt: time.Unix(1, 0)})
	s.addTask(v, tasks.Task{ID: "chat-other", Title: "更新使用文档", CreatedAt: time.Unix(2, 0)}).starting = true
	s.mu.Unlock()
	s.saves.pending.Wait()
	tt.Frame()
	choose := func(label string, status tasks.GTDStatus) {
		t.Helper()
		if err := tt.RightClick("整理发布清单"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		r, ok := tt.Find("GTD 状态")
		if !ok {
			t.Fatalf("missing menu: %v", tt.Texts())
		}
		tt.Move(r.X+10, r.Y+6)
		tt.Frame()
		tt.Frame()
		if !tt.HasText(label) {
			boardClick(t, tt, "GTD 状态")
		}
		boardClick(t, tt, label)
		until(t, tt, s, func() bool { return !tk.gtdSaving && tk.meta.GTD == status })
		if got, ok := s.App.Tasks.Get(w.ID, tk.meta.ID); !ok || got.GTD != status {
			t.Fatalf("saved %+v", got)
		}
	}
	choose("下一步", tasks.GTDNext)
	checkOrder := func(first bool) {
		tt.Frame()
		a, ok := tt.Find("整理发布清单")
		b, ok2 := tt.Find("更新使用文档")
		if !ok || !ok2 || (a.Y < b.Y) != first {
			t.Fatalf("order: %v", tt.Texts())
		}
	}
	checkOrder(true)
	choose("以后再做", tasks.GTDLater)
	checkOrder(false)
	choose(wordWaitOthers, tasks.GTDWaiting)
	choose("已完成", tasks.GTDDone)
	tt.Frame()
	if tt.HasText("整理发布清单") {
		t.Fatal("completed task still visible")
	}
	boardClick(t, tt, "GTD 分组：已完成")
	tt.Frame()
	choose("自动判断", tasks.GTDAuto)
	checkOrder(true)
}

func TestGTDManualPriority(t *testing.T) {
	rank := func(m mark, st tasks.GTDStatus) int {
		return (sidebarSession{tk: &taskView{meta: tasks.Task{GTD: st}}, status: taskStatus{mark: m}}).priority()
	}
	order := []int{rank(markWait, tasks.GTDDone), rank(markFail, tasks.GTDLater), rank(markDone, tasks.GTDNext), rank(markStop, ""), rank(markRun, ""), rank(markRest, tasks.GTDWaiting), rank(markRest, tasks.GTDLater), rank(markRest, tasks.GTDDone)}
	for i, x := range order {
		if i != x {
			t.Fatal(order)
		}
	}
}

func TestGTDAutomaticTransitions(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.CreateWorkspace(t.Context(), "自动分组", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	s.mu.Lock()
	s.settings.SidebarGTD = true
	s.focus(w.ID)
	v := s.view(w.ID)
	tk := s.addTask(v, tasks.Task{ID: "chat-auto", Title: "检查构建"})
	s.mu.Unlock()
	check := func(group int, change func()) {
		t.Helper()
		s.mu.Lock()
		change()
		got := s.sidebarSession(v, tk).gtdGroup()
		s.mu.Unlock()
		tt.Frame()
		if got != group || !tt.HasText(gtdTitles[group]) || tt.HasText("检查构建") != (group != gtdDone) {
			t.Fatalf("want %s, got %s: %v", gtdTitles[group], gtdTitles[got], tt.Texts())
		}
	}
	check(gtdNext, func() {})
	check(gtdRunning, func() { tk.starting = true })
	check(gtdAttention, func() { a := &approval{}; a.req.SessionID = tk.meta.ID; v.approvals = []*approval{a} })
	check(gtdError, func() { v.approvals = nil; tk.starting = false; tk.err = "构建失败" })
	check(gtdRunning, func() { tk.err = ""; tk.session.Status = "running" })
	check(gtdDone, func() {
		tk.session.Status = "idle"
		tk.session.Entries = []*events.Entry{{Key: "reply", Kind: events.Assistant, Text: "构建完成"}}
	})
	check(gtdRunning, func() { tk.meta.GTD = tasks.GTDDone; tk.session.Status = "running" })
	check(gtdDone, func() { tk.session.Status = "idle" })
}

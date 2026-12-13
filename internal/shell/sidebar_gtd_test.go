package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

func TestSidebarGTD(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.CreateWorkspace(t.Context(), "产品迭代", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	s.mu.Lock()
	v := s.view(w.ID)
	s.focus(w.ID)
	titles := []string{"修复构建错误", "整理需求", "准备演示", "更新文档", "检查依赖", "生成周报", "整理反馈", "发布计划"}
	for i, title := range titles {
		tk := s.addTask(v, tasks.Task{ID: "chat-" + string(rune('a'+i)), Title: title, Runtime: "index", CreatedAt: time.Unix(int64(i+1), 0), Pinned: i == 1})
		if i == 0 {
			tk.err = "构建失败"
		}
		if i == 7 {
			tk.starting = true
		}
	}
	a := &approval{}
	a.req.SessionID = "chat-c"
	v.approvals = append(v.approvals, a)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText(titles[7]) || tt.HasText(titles[0]) {
		t.Fatal("old failure should start below the fold")
	}
	if err := tt.Click("GTD 排序"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.SidebarGTD })
	tt.Frame()
	var last float32
	for _, i := range []int{1, 2, 0, 6, 5, 4} {
		r, ok := tt.Find(titles[i])
		if !ok || r.Y <= last {
			t.Fatalf("wrong sidebar order at %s: %v", titles[i], tt.Texts())
		}
		last = r.Y
	}
	if err := tt.Click(titles[1]); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.stepTask(1)
	current := v.current
	s.mu.Unlock()
	if current != "chat-c" {
		t.Fatalf("next task = %s", current)
	}
	tt.SetSize(1280, 720)
	tt.Frame()
	if err := tt.Click("时间 排序"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return !st.SidebarGTD })
	tt.Frame()
	if !tt.HasText(titles[7]) || tt.HasText(titles[0]) {
		t.Fatal("creation order was not restored")
	}
}

func TestGTDOrder(t *testing.T) {
	for i, st := range []taskStatus{{markWait, ""}, {markFail, wordFailed}, {markStop, wordStopped}, {markRun, wordRunning}, {markDone, wordDone}} {
		if got := gtdRank(st); got != i {
			t.Errorf("%v ranked %d, want %d", st, got, i)
		}
	}
	if gtdRank(taskStatus{markRest, wordWaitRuntime}) != gtdRank(taskStatus{markRun, wordRunning}) {
		t.Error("runtime waits should rank with running tasks")
	}
}

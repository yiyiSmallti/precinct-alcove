package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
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
	boardClick(t, tt, "任务视图")
	if err := tt.Click("按状态"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.SidebarGTD })
	tt.Frame()
	var last float32
	// 看板's groups in its order (等你, 出错, 进行中, 未开始), the pinned
	// first in its group.
	for _, i := range []int{2, 0, 7, 1, 6, 5, 4, 3} {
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
	if current != "chat-g" {
		t.Fatalf("next task = %s", current)
	}
	tt.SetSize(1280, 720)
	tt.Frame()
	boardClick(t, tt, "任务视图")
	if err := tt.Click("按时间"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return !st.SidebarGTD })
	tt.Frame()
	if !tt.HasText(titles[7]) || tt.HasText(titles[0]) {
		t.Fatal("creation order was not restored")
	}
}

func TestGTDOrder(t *testing.T) {
	group := func(st taskStatus) int { return (sidebarSession{tk: &taskView{}, status: st}).group() }
	want := []int{groupWait, groupFail, groupStop, groupRun, groupDone, groupNew}
	for i, st := range []taskStatus{{markWait, ""}, {markFail, wordFailed}, {markStop, wordStopped}, {markRun, wordRunning}, {markDone, wordDone}, {markRest, ""}} {
		if got := group(st); got != want[i] {
			t.Errorf("%v grouped %d, want %d", st, got, want[i])
		}
	}
	if group(taskStatus{markRest, wordWaitRuntime}) != groupStop {
		t.Error("a task waiting on its runtime has begun: 看板 lists it under 已停止")
	}
}

func TestSidebarGTDAllWorkspaces(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{
		{ID: "home", Name: "个人项目", Dir: t.TempDir()},
		{ID: "org", Name: "团队空间", Owner: "cloister", Dir: t.TempDir()},
		{ID: "scratch", Name: "scratch", Dir: t.TempDir()},
	}
	s.scratchID = "scratch"
	s.wsFolded = map[string]bool{"org": true}
	s.focus("home")
	home, org, scratch := s.view("home"), s.view("org"), s.view("scratch")
	add := func(v *wsView, title string, at int64) *taskView {
		return s.addTask(v, tasks.Task{ID: "chat-shared", Title: title, Runtime: "index", CreatedAt: time.Unix(at, 0)})
	}
	add(home, "检查发布清单", 3)
	add(org, "修复同步错误", 1).err = "同步失败"
	add(scratch, "整理会议记录", 2)
	s.settings.SidebarGTD = true
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("任务视图") || tt.HasText("组织项目") || tt.HasText("团队空间") || tt.HasText(scratchName) || tt.HasText("显示更多") {
		t.Fatalf("unexpected GTD groups: %v", tt.Texts())
	}
	var last float32
	for _, title := range []string{"修复同步错误", "检查发布清单", "整理会议记录"} {
		r, ok := tt.Find(title)
		if !ok || r.Y <= last {
			t.Fatalf("wrong global order at %s: %v", title, tt.Texts())
		}
		last = r.Y
	}
	if err := tt.Click("修复同步错误"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range []*wsView{org, home, scratch, home, org} {
		if i > 0 && i <= 2 {
			s.stepTask(1)
		} else if i > 2 {
			s.stepTask(-1)
		}
		if s.page != pageWS+v.ws.ID || v.current != "chat-shared" {
			t.Fatalf("step %d opened %q, want %s", i, s.page, v.ws.ID)
		}
	}
	if !s.wsFolded["org"] {
		t.Fatal("GTD changed the project's folded state")
	}
}

func TestGTDGroupVisibility(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1180, 880)
	s.mu.Lock()
	s.settings.SidebarGTD = true
	s.workspaces = []workspace.Workspace{{ID: "one", Name: "个人项目", Dir: t.TempDir()}, {ID: "two", Name: "团队项目", Dir: t.TempDir(), Owner: "cloister"}}
	s.focus("one")
	a, b := s.view("one"), s.view("two")
	add := func(v *wsView, id, title string) *taskView {
		return s.addTask(v, tasks.Task{ID: id, Title: title, Runtime: "index"})
	}
	done := func(tk *taskView) {
		tk.session.Entries = []*events.Entry{{Key: "reply", Kind: events.Assistant, Text: "好了"}}
	}
	add(a, "chat-top", "本周计划").meta.Pinned = true
	add(b, "chat-release", "核对发布清单")
	add(a, "chat-review", "整理反馈")
	add(b, "chat-build", "运行集成测试").starting = true
	add(a, "chat-reply", "等待设计稿确认").err = "构建失败"
	done(add(a, "chat-done", "准备上周周报"))
	done(add(b, "chat-done", "更新使用指南"))
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if tt.HasText("准备上周周报") || tt.HasText("更新使用指南") || !tt.HasText("已完成") || !tt.HasText("核对发布清单") || !tt.HasText("整理反馈") {
		t.Fatal(tt.Texts())
	}
	for _, old := range []string{"置顶", "下一步", "在等别人", "以后再做"} {
		if tt.HasText("状态分组：" + old) {
			t.Fatalf("a group of the old set is back: %s; %v", old, tt.Texts())
		}
	}
	boardClick(t, tt, "状态分组：未开始")
	tt.Frame()
	if tt.HasText("核对发布清单") || tt.HasText("整理反馈") {
		t.Fatal("group did not collapse across workspaces")
	}
	s.mu.Lock()
	s.openTask(a, "chat-top")
	s.stepTask(1)
	if s.page != pageWS+"one" || a.current != "chat-reply" {
		t.Error("navigation entered hidden group")
	}
	s.mu.Unlock()
	boardClick(t, tt, "状态分组：已完成")
	tt.Frame()
	if !tt.HasText("准备上周周报") || !tt.HasText("更新使用指南") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "任务视图")
	boardClick(t, tt, "个人任务")
	tt.Frame()
	if !tt.HasText("准备上周周报") || tt.HasText("更新使用指南") {
		t.Fatal("scope filter ignored")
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
	tk := s.addTask(v, tasks.Task{ID: "chat-auto", Title: "检查构建", Runtime: "index"})
	s.mu.Unlock()
	check := func(group int, change func()) {
		t.Helper()
		s.mu.Lock()
		change()
		got := s.sidebarSession(v, tk).group()
		s.mu.Unlock()
		tt.Frame()
		title := taskGroups[group].title
		if got != group || !tt.HasText("状态分组："+title) || tt.HasText("检查构建") != (group != groupDone) {
			t.Fatalf("want %s, got %s: %v", title, taskGroups[got].title, tt.Texts())
		}
	}
	check(groupNew, func() {})
	check(groupRun, func() { tk.starting = true })
	check(groupWait, func() { a := &approval{}; a.req.SessionID = tk.meta.ID; v.approvals = []*approval{a} })
	check(groupFail, func() { v.approvals = nil; tk.starting = false; tk.err = "构建失败" })
	check(groupRun, func() { tk.err = ""; tk.session.Status = "running" })
	check(groupDone, func() {
		tk.session.Status = "idle"
		tk.session.Entries = []*events.Entry{{Key: "reply", Kind: events.Assistant, Text: "构建完成"}}
	})
}

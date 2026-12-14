package shell

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"testing"
)

func TestSidebarScope(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{
		{ID: "personal", Name: "个人开发", Dir: t.TempDir()},
		{ID: "team", Name: "团队协作", Dir: t.TempDir(), Owner: "cloister"},
		{ID: "team2", Name: "设计系统", Dir: t.TempDir(), Owner: "cloister"},
		{ID: "scratch", Name: "scratch", Dir: t.TempDir()},
	}
	s.scratchID = "scratch"
	s.focus("personal")
	s.addTask(s.view("personal"), tasks.Task{ID: "chat-one", Title: "整理读书笔记"})
	s.addTask(s.view("scratch"), tasks.Task{ID: "chat-two", Title: "计划周末行程"})
	s.addTask(s.view("team"), tasks.Task{ID: "chat-three", Title: "核对发布清单"})
	s.addTask(s.view("team2"), tasks.Task{ID: "chat-four", Title: "更新组件文档"})
	s.settings.SidebarGTD = true
	s.mu.Unlock()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	check := func(personal, org bool) {
		t.Helper()
		for _, title := range []string{"整理读书笔记", "计划周末行程"} {
			if tt.HasText(title) != personal {
				t.Fatalf("personal filter: %v", tt.Texts())
			}
		}
		for _, title := range []string{"核对发布清单", "更新组件文档"} {
			if tt.HasText(title) != org {
				t.Fatalf("org filter: %v", tt.Texts())
			}
		}
	}
	check(true, true)
	click("个人会话")
	check(true, false)
	click("组织会话")
	check(false, true)
	click("侧栏新任务")
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page != pageWS+"team" {
		t.Fatalf("wrong new task target: %q", page)
	}
	click("选择新任务文件夹")
	click("设计系统")
	s.mu.Lock()
	page = s.page
	s.settings.SidebarGTD = false
	s.mu.Unlock()
	if page != pageWS+"team2" {
		t.Fatalf("picker opened %q", page)
	}
	tt.Frame()
	check(false, true)
	click("个人会话")
	check(true, false)
	click("全部会话")
	check(true, true)
}

func TestSidebarAddFolderOnly(t *testing.T) {
	s, tt := newShell(t)
	first, err := s.App.CreateWorkspace(t.Context(), "已有项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	dir := t.TempDir()
	s.mu.Lock()
	s.PickFolder = func() (string, error) { return dir, nil }
	s.focus(first.ID)
	v := s.view(first.ID)
	s.addTask(v, tasks.Task{ID: "chat-active", Title: "进行中的会话"})
	v.current = "chat-active"
	count := len(s.workspaces)
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("工作区管理"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(s.workspaces) == count+1 && s.addedFolder != "" })
	s.mu.Lock()
	if s.page != pageWS+first.ID || v.current != "chat-active" {
		t.Error("adding a folder changed the current session")
	}
	s.mu.Unlock()
	if err := tt.Click("工作区管理"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.notice != "" })
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.workspaces) != count+1 {
		t.Error("duplicate folder was added")
	}
}

func TestNewSessionWorkspacePicker(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{
		{ID: "org", Name: "团队工作区", Owner: "cloister", Dir: t.TempDir()},
		{ID: "w1", Name: "precinct-alcove", Dir: t.TempDir()},
		{ID: "w2", Name: "个人笔记", Dir: t.TempDir()},
	}
	s.scope = scopePersonal
	s.settings.SidebarGTD = true
	s.newTask("w1")
	personal, org := s.view("w1"), s.view("org")
	setDraft(&personal.draft, "我的个人草稿")
	setDraft(&org.draft, "组织草稿")
	composerAttach[&personal.draft] = []string{"个人文件.txt"}
	defer delete(composerAttach, &personal.draft)
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	boardClick(t, tt, "选择工作区")
	p, pok := tt.Find("个人笔记")
	o, ook := tt.Find("团队工作区")
	if !pok || !ook || p.Y >= o.Y {
		t.Fatalf("workspace menu not grouped: %v", tt.Texts())
	}
	boardClick(t, tt, "团队工作区")
	s.mu.Lock()
	if s.page != pageWS+"org" || s.scope != scopeOrg || org.draft != "组织草稿" || len(composerAttach[&org.draft]) != 0 {
		t.Error("wrong organization destination or draft")
	}
	s.mu.Unlock()
	boardClick(t, tt, "选择工作区")
	boardClick(t, tt, "precinct-alcove")
	s.mu.Lock()
	if s.page != pageWS+"w1" || s.scope != scopePersonal || personal.draft != "我的个人草稿" || len(composerAttach[&personal.draft]) != 1 {
		t.Error("personal draft was not restored")
	}
	s.addTask(personal, tasks.Task{ID: "chat-test", Title: "历史会话"})
	s.openTask(personal, "chat-test")
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("选择工作区") {
		t.Error("existing conversation exposed the new-session picker")
	}
	boardClick(t, tt, "选择新任务文件夹")
	boardClick(t, tt, "precinct-alcove")
	s.mu.Lock()
	defer s.mu.Unlock()
	if personal.current != "" || personal.draft != "我的个人草稿" {
		t.Error("choosing the current workspace did not reopen its draft")
	}
}

package shell

import (
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"path/filepath"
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
	click("个人任务")
	check(true, false)
	click("组织任务")
	check(false, true)
	click("项目管理")
	if !tt.HasText("个人开发") || !tt.HasText("团队协作") || !tt.HasText("设计系统") {
		t.Fatalf("folder list followed session filter: %v", tt.Texts())
	}
	click("关闭目录列表")
	click("侧栏新任务")
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page != pageWS+"team" {
		t.Fatalf("wrong new task target: %q", page)
	}
	if _, ok := tt.Find("选择新任务文件夹"); ok {
		t.Fatal("sidebar still has a folder picker")
	}
	boardClick(t, tt, "选择目录")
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
	click("个人任务")
	check(true, false)
	click("全部任务")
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
	boardClick(t, tt, "项目管理")
	if !tt.HasText("已有项目") || !tt.HasText(first.Dir) {
		t.Fatalf("workspace directory missing: %v", tt.Texts())
	}
	boardClick(t, tt, "添加文件夹")
	until(t, tt, s, func() bool { return len(s.workspaces) == count+1 && s.addedFolder != "" })
	s.mu.Lock()
	if s.page != pageWS+first.ID || v.current != "chat-active" {
		t.Error("adding a folder changed the current session")
	}
	s.mu.Unlock()
	boardClick(t, tt, "项目管理")
	if !tt.HasText("已有项目") || !tt.HasText(first.Dir) {
		t.Fatalf("workspace directory missing: %v", tt.Texts())
	}
	boardClick(t, tt, "添加文件夹")
	until(t, tt, s, func() bool { return s.notice != "" })
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.workspaces) != count+1 {
		t.Error("duplicate folder was added")
	}
}

func TestNewSessionWorkspacePicker(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1200, 832)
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
	settings, hasSettings := tt.Find("运行设置")
	picker, hasPicker := tt.Find("选择目录")
	name, hasName := tt.Find("precinct-alcove")
	if !hasSettings || !hasPicker || !hasName || picker.X < settings.X+settings.W ||
		name.X < picker.X || name.Y < picker.Y || name.Y+name.H > picker.Y+picker.H {
		t.Fatalf("workspace name should be in the picker after settings: %v %v %v", settings, picker, name)
	}
	boardClick(t, tt, "显示右栏")
	tt.Frame()
	narrow, ok := tt.Find("选择目录")
	if !ok || narrow.W >= picker.W {
		t.Fatalf("directory picker should collapse to its icon beside the file pane: %v", narrow)
	}
	boardClick(t, tt, "选择目录")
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
	boardClick(t, tt, "选择目录")
	boardClick(t, tt, "precinct-alcove")
	s.mu.Lock()
	if s.page != pageWS+"w1" || s.scope != scopePersonal || personal.draft != "我的个人草稿" || len(composerAttach[&personal.draft]) != 1 {
		t.Error("personal draft was not restored")
	}
	s.addTask(personal, tasks.Task{ID: "chat-test", Title: "历史会话"})
	s.openTask(personal, "chat-test")
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find("选择目录"); ok {
		t.Error("existing conversation exposed the new-session picker")
	}
	boardClick(t, tt, "侧栏新任务")
	boardClick(t, tt, "选择目录")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if personal.current != "" || personal.draft != "我的个人草稿" {
		t.Error("new task did not reopen the current draft")
	}
}

func TestDeviceMenuKeepsTasksInPlace(t *testing.T) {
	s, _, tt := testDesk(t)
	tt.SetSize(1120, 760)
	for _, open := range []bool{false, true} {
		s.mu.Lock()
		s.settings.Interface.TasksOpen = open
		s.mu.Unlock()
		tt.Frame()
		tt.Frame()
		label := "展开任务列表"
		if open {
			label = "任务乙"
		}
		task := deskRect(t, tt, label)
		button := deskRect(t, tt, "切换设备")
		checkLayout := func() {
			t.Helper()
			if r := deskRect(t, tt, label); r != task {
				t.Errorf("%s moved from %v to %v", label, task, r)
			}
			if r := deskRect(t, tt, "切换设备"); r != button {
				t.Errorf("device switch moved from %v to %v", button, r)
			}
		}
		boardClick(t, tt, "切换设备")
		if r := deskRect(t, tt, "配对与管理设备…"); r.Y+r.H > button.Y {
			t.Errorf("device menu %v is not above %v", r, button)
		}
		checkLayout()
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		tt.Frame()
		if tt.HasText("配对与管理设备…") {
			t.Fatal("Escape did not close the device menu")
		}
		checkLayout()
	}
	boardClick(t, tt, "切换设备")
	boardClick(t, tt, "配对与管理设备…")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != PageSettings || s.prefs.tab != tabDevices || s.remote.switcherOpen {
		t.Error("device menu did not close and open device settings")
	}
}

func TestSidebarMultipleDevices(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1120, 760)
	s.mu.Lock()
	s.remote.peers = []mesh.PeerStatus{
		{Peer: mesh.TrustedPeer{DeviceID: "studio", DeviceName: "Mac Studio"}, Connected: true, Transport: mesh.TransportDirect},
		{Peer: mesh.TrustedPeer{DeviceID: "win", DeviceName: "Windows 工作站"}, Connected: true, Transport: mesh.TransportRelay},
		{Peer: mesh.TrustedPeer{DeviceID: "book", DeviceName: "MacBook Pro"}},
		{Peer: mesh.TrustedPeer{DeviceID: "phone", DeviceName: "手机", ControllerOnly: true}},
	}
	s.workspaces = []workspace.Workspace{
		{ID: "design", Name: "设计素材", Dir: "/Users/yi/Projects/design"},
		{ID: "notes", Name: "个人笔记", Dir: "/Users/yi/Documents/notes"},
		{ID: "client", Name: "Alcove 客户端", Dir: "/Users/yi/Team/precinct-alcove", Owner: "cloister"},
		{ID: "plugins", Name: "插件开发", Dir: "/Users/yi/Team/precinct-dovetail", Owner: "cloister"},
		{ID: "web", Name: "产品网站", Dir: "/Users/yi/Team/alcove-route", Owner: "cloister"},
	}
	s.focus("client")
	s.remote.switcherOpen = true
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Mac Studio") || !tt.HasText("Windows 工作站") || !tt.HasText("未连接") || tt.HasText("手机") {
		t.Fatalf("device menu: %v", tt.Texts())
	}
	s.mu.Lock()
	s.remote.activeID = "studio"
	s.remote.activeName = "Mac Studio"
	s.remote.activeRole = mesh.RoleReadOnly
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "项目管理")
	if !tt.HasText("Mac Studio · 5 个目录") || !tt.HasText("个人  2") || !tt.HasText("组织  3") || tt.HasText("添加文件夹") || tt.HasText("Windows 工作站") {
		t.Fatalf("remote directories: %v", tt.Texts())
	}
}

func TestComposerAddPersonalFolder(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	old, err := s.App.CreateWorkspace(t.Context(), "原工作区", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	s.mu.Lock()
	s.PickFolder = func() (string, error) { return dir, nil }
	s.settings.Interface.TasksOpen = false // the menu alone names the folder
	s.newTask(old.ID)
	v := s.view(old.ID)
	setDraft(&v.draft, "保留草稿")
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	boardClick(t, tt, "选择目录")
	oldRow, ok := tt.Find("原工作区")
	add, addOK := tt.Find("添加文件夹…")
	team, teamOK := tt.Find(addOrgFolder)
	if !ok || !addOK || !teamOK || oldRow.Y >= add.Y || add.Y >= team.Y {
		t.Fatalf("menu: %v", tt.Texts())
	}
	boardClick(t, tt, "添加文件夹…")
	until(t, tt, s, func() bool {
		w := s.find(s.curWS)
		return w != nil && workspace.SamePath(w.Dir, dir) && w.OwnerName() == workspace.Personal && s.page == pageWS+w.ID
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.draft != "保留草稿" {
		t.Fatal("old draft changed")
	}
}

// With an organization the switch to it stands in the sidebar, and takes an
// empty new task along; what is typed stays where it is.
func TestScopeSwitch(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{{ID: "personal", Name: "个人开发", Dir: t.TempDir()}}
	s.focus("personal")
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find("组织任务"); ok {
		t.Fatal("a switch with no organization to switch to")
	}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "team", Name: "团队协作", Dir: t.TempDir(), Owner: "cloister"})
	s.mu.Unlock()
	tt.Frame()
	page := func() string { s.mu.Lock(); defer s.mu.Unlock(); return s.page }
	boardClick(t, tt, "组织任务")
	if got := page(); got != pageWS+"team" {
		t.Fatalf("the empty new task stayed at %q", got)
	}
	boardClick(t, tt, "个人任务")
	if got := page(); got != pageWS+"personal" {
		t.Fatalf("and did not come back: %q", got)
	}
	s.mu.Lock()
	s.view("personal").draft = "还没写完"
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "组织任务")
	if got := page(); got != pageWS+"personal" {
		t.Fatalf("a draft was left for %q", got)
	}
	s.mu.Lock()
	s.workspaces = s.workspaces[:1]
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scope != scopeAll {
		t.Fatal("narrowed to an organization that is gone")
	}
}

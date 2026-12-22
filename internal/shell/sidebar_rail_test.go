package shell

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// openMore opens a page of 更多页面 by its name there.
func openMore(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	tt.Frame()
	boardClick(t, tt, "更多页面")
	boardClick(t, tt, name)
}

// clickBetween clicks what stands between a and b, beside or under each
// other: for a name the window shows twice, which Click would find first.
func clickBetween(t *testing.T, tt *ui.Tester, a, b string) {
	t.Helper()
	p, q := deskRect(t, tt, a), deskRect(t, tt, b)
	x, y := p.X+p.W/2, (p.Y+p.H+q.Y)/2
	if p.X+p.W <= q.X {
		x, y = (p.X+p.W+q.X)/2, p.Y+p.H/2
	}
	tt.ClickAt(x, y)
	tt.Frame()
}

// TestPagesAreInOneMenu: the window has no strip of buttons: its pages and the
// plugins' own are under 更多页面, which is lit while one of them is in front.
func TestPagesAreInOneMenu(t *testing.T) {
	s, tt := newShell(t)
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
	tt.SetSize(1280, 860)
	s.mu.Lock()
	s.plugins = append(s.plugins, host.Installed{Name: "@precinct/p", Version: "0.1.0", Capabilities: []string{"sidebar_item"}, Sidecar: "bin/p"})
	s.mu.Unlock()
	if err := s.Register("@precinct/p", sidecar.Contribution{ID: "nav", Type: "sidebar_item", Raw: json.RawMessage(`{"id":"nav","type":"sidebar_item","title":"插件页"}`)}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	for _, name := range []string{"更多页面", "通知记录", "收起侧栏"} {
		if r := deskRect(t, tt, name); r.X < 74 || r.X+r.W > sideW || r.Y+r.H/2 != 26 {
			t.Errorf("%s is at %v, not at the sidebar's head beside the window's buttons", name, r)
		}
	}
	for _, name := range []string{"自动化", "Issue", "历史", "技能", "MCP", "反馈", "插件页"} {
		if _, ok := tt.Find(name); ok {
			t.Errorf("%s shows unasked", name)
		}
	}
	for name, page := range map[string]string{"自动化": PageAutomations, "Issue": PageIssues, "插件页": pagePlugin + "@precinct/p", "设置": PageSettings} {
		openMore(t, tt, name)
		s.mu.Lock()
		if s.page != page {
			t.Errorf("%s opened %s", name, s.page)
		}
		s.page = PageTasks
		s.mu.Unlock()
		tt.Frame()
	}
}

// TestBoardCountSurvivesTheFold: 看板's count stays in sight with the
// sidebar folded away and opens 待处理; 看板 put away, the switch carries it.
func TestBoardCountSurvivesTheFold(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-1", Title: "检查构建日志", Runtime: "index"})
	v.tasks["chat-1"].err = "构建失败"
	s.sidebarOff = true
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if sidebarDrawn(tt) {
		t.Fatal("the sidebar is not folded")
	}
	boardClick(t, tt, "查看 1 件待处理事项")
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page != PageWaiting {
		t.Errorf("the count opened %s", page)
	}
	if _, ok := tt.Find("待处理 1 件"); ok {
		t.Error("the switch repeats the count 看板 shows")
	}
	// In the window only: saved, the settings load the workspaces again, and
	// the one this test made up is not on disk.
	s.mu.Lock()
	s.settings.Interface.HiddenNav = []string{navBoard}
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find("查看 1 件待处理事项"); ok {
		t.Error("看板 put away still shows")
	}
	deskRect(t, tt, "待处理 1 件")
}

// TestTasksFoldedUntilOpened: the sidebar is the bots'; the tasks are one
// line that says how many run and starts a new one, until the user opens
// them, and Alcove opened again has them open still.
func TestTasksFoldedUntilOpened(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.settings.Interface.TasksOpen = false
	s.addTask(v, tasks.Task{ID: "chat-run", Title: "正在跑的任务", Runtime: "index"}).starting = true
	s.page = PageAutomations // names no task itself
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("正在跑的任务") || tt.HasText("任务视图") {
		t.Fatalf("the tasks show unasked: %v", tt.Texts())
	}
	if !tt.HasText(wordRunning + " · 1") {
		t.Fatalf("the line does not say one runs: %v", tt.Texts())
	}
	deskRect(t, tt, "侧栏新任务")
	// Saved, the settings load the workspaces again, and the one this test
	// made up is not on disk: the list is there, without it.
	boardClick(t, tt, "展开任务列表")
	if !tt.HasText("任务视图") || tt.HasText("展开任务列表") {
		t.Fatalf("the tasks did not open: %v", tt.Texts())
	}
	s.saves.pending.Wait()
	if st, err := s.App.Settings(); err != nil || !st.Interface.TasksOpen {
		t.Fatalf("not remembered: %v", err)
	}
}

// TestOpensOnIndex: Alcove opens on Index's conversation once she is installed
// and a model can answer, on a task's page or the settings before, and leaves a
// page the user has gone to.
func TestOpensOnIndex(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	index := []host.Installed{{Name: dailySource, Title: "日常助手", Assistant: true, Sidecar: "bin/daily", Capabilities: []string{"inbox"}}}
	model := []credentials.Credential{{ID: "c"}}
	for _, c := range []struct {
		name    string
		plugins []host.Installed
		creds   []credentials.Credential
		at      string
		want    string
	}{
		{"ready", index, model, "", pageInbox + dailySource},
		{"no model", index, nil, "", PageSettings},
		{"no Index", nil, model, "", PageSettings},
		{"already elsewhere", index, model, PageTasks, PageTasks},
	} {
		s.plugins, s.creds, s.page, s.curWS, s.scratchID, s.workspaces, s.preparing = c.plugins, c.creds, c.at, "", "", nil, false
		if s.openFirst(); s.page != c.want {
			t.Errorf("%s: opened %q, want %q", c.name, s.page, c.want)
		}
	}
}

// TestSettingsInTheCorner: 设置 is one click away at the sidebar's foot, and
// stays there with the sidebar folded.
func TestSettingsInTheCorner(t *testing.T) {
	s, tt := newShell(t)
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
	tt.SetSize(1280, 800)
	for _, fold := range []bool{false, true} {
		s.mu.Lock()
		s.page = PageTasks
		s.mu.Unlock()
		tt.Frame()
		if fold {
			boardClick(t, tt, "收起侧栏")
		}
		tt.Frame()
		if r := deskRect(t, tt, "设置"); r.X+r.W > sideW || r.Y+r.H/2 < 800-footH {
			t.Errorf("folded %v: 设置 is at %v, not at the sidebar's foot", fold, r)
		}
		shot(t, tt, fmt.Sprintf("set-%v", fold))
		boardClick(t, tt, "设置")
		s.mu.Lock()
		if s.page != PageSettings {
			t.Errorf("folded %v: 设置 opened %s", fold, s.page)
		}
		s.prefs.tab = tabOther
		s.mu.Unlock()
		tt.Frame()
		tt.Frame()
		// The way back is beside the window's buttons, over the directory;
		// the page's own bar starts past it.
		if r := deskRect(t, tt, "返回"); r.X < 74 || r.X+r.W > settingsDirW || r.Y+r.H/2 != 26 {
			t.Errorf("folded %v: 返回 is at %v, not over the directory", fold, r)
		}
		shot(t, tt, fmt.Sprintf("set-page-%v", fold))
	}
}

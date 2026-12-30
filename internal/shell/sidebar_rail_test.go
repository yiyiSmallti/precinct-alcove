package shell

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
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
		// The way back leads 设置, on the line under the window's buttons.
		if r := deskRect(t, tt, "返回"); r.X != 8 || r.Y+r.H/2 != 52+16 {
			t.Errorf("folded %v: 返回 is at %v, not before 设置", fold, r)
		}
		shot(t, tt, fmt.Sprintf("set-page-%v", fold))
	}
}

func TestIndexCleanVisitAndHistory(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	withPlugin(s, "inbox")
	history := make([]savedEntry, 80)
	for i := range history {
		history[i].Item = &inboxItem{ID: fmt.Sprint(i), Kind: "message", Text: fmt.Sprintf("历史消息 %d", i)}
	}
	data, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	s.App.SaveInbox(dailySource, 1, 1, data)
	s.mu.Lock()
	s.plugins[0].Assistant = true
	s.creds = []credentials.Credential{{ID: "c"}}
	s.page = ""
	s.openFirst()
	s.mu.Unlock()

	check := func(step, text string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		r, ok := tt.Find(text)
		if !ok || r.H <= 0 || r.Y < 60 || r.Y+r.H > 700 {
			t.Fatalf("%s: %q not on screen (found %t, bounds %+v)", step, text, ok, r)
		}
	}
	clean := func(step string) {
		tt.Frame()
		tt.Frame()
		if !tt.HasText("查看历史消息") {
			t.Fatalf("%s missing history button", step)
		}
		if tt.HasText("历史消息 79") || tt.HasText("阅读期间的新消息") {
			t.Fatalf("%s showed an old conversation", step)
		}
		boardClick(t, tt, "查看历史消息")
	}
	clean("startup")
	check("history", "历史消息 79")
	shot(t, tt, "index-history")
	add := func(text string) {
		t.Helper()
		msg, err := json.Marshal(inboxItem{ID: text, Kind: "message", Text: text})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Inbox(dailySource, msg); err != nil {
			t.Fatal(err)
		}
	}
	add("末尾新消息")
	check("following", "末尾新消息")
	tt.Scroll(700, 300, 0, -10000)
	check("scroll back", "历史消息 0")
	add("阅读期间的新消息")
	check("reading", "历史消息 0")
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	s.openIndex()
	s.mu.Unlock()
	clean("sidebar")
	check("expanded", "阅读期间的新消息")
	s.mu.Lock()
	s.chat(dailySource).reader.jump("in:5")
	s.mu.Unlock()
	check("jump", "历史消息 5")
	s.OpenInbox(dailySource)
	check("notification", "阅读期间的新消息")
	tt.Scroll(700, 300, 0, -10000)
	check("scroll again", "历史消息 0")
	boardClick(t, tt, "协作进度")
	check("open panel while reading", "历史消息 0")
	boardClick(t, tt, "Index")
	clean("reselect")
	check("expanded", "阅读期间的新消息")
	tt.Scroll(700, 300, 0, -10000)
	check("scroll before sending", "历史消息 0")
	send := func(keep bool, text string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.settings.Chat.KeepPlaceOnSend = keep
		s.sendInbox(dailySource, s.chat(dailySource), text)
	}
	send(true, "发送后保留位置")
	check("keep on send", "历史消息 0")
	send(false, "发送后回到底部")
	check("default send", "发送后回到底部")
}

func TestIndexInboxModel(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	withPlugin(s, "inbox", "background")
	cr, err := s.App.Creds.Add("OpenAI", "openai", "", "sk-test", "gpt-6.1")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.App.Creds.SetModels(cr.ID, []string{"gpt-6.1", "gpt-6.1-mini"}); err != nil {
		t.Fatal(err)
	}
	creds, err := s.App.Creds.List()
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.App.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.DefaultCredential = cr.ID
	if err := s.App.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.plugins[0].Assistant = true
	s.plugins[0].Targets = []string{"daily"}
	rec := s.plugins[0]
	s.creds, s.settings = creds, st
	s.openIndex()
	s.chat(dailySource).input = "保留这条草稿"
	s.mu.Unlock()
	// Saving a model reloads the installed plugin list.
	if err := fsutil.WriteJSON(filepath.Join(s.App.Plugins.Dir, "installed.json"), map[string]host.Installed{dailySource: rec}, 0600); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	boardClick(t, tt, "模型")
	tt.Frame()
	shot(t, tt, "index-model-menu")
	boardClick(t, tt, "gpt-6.1-mini")
	until(t, tt, s, func() bool {
		p := s.settings.Bots.Models[bots.IndexID]
		return p.Credential == cr.ID && p.Model == "gpt-6.1-mini" && !s.botChatState(botPage(s.App.Identity.ID, bots.IndexID)).picking
	})
	tt.Frame()
	shot(t, tt, "index-model-picked")
	s.mu.Lock()
	draft := s.chat(dailySource).input
	s.mu.Unlock()
	if draft != "保留这条草稿" || !tt.HasText("gpt-6.1-mini") {
		t.Fatalf("Index lost its draft or model: %v", tt.Texts())
	}
	if _, model, err := s.App.BotRoute("maker"); err != nil || model != "gpt-6.1" {
		t.Fatalf("changed another bot's route: %s %v", model, err)
	}
	if !tt.HasText("跟随默认") {
		boardClick(t, tt, "模型")
	}
	boardClick(t, tt, "跟随默认")
	until(t, tt, s, func() bool {
		_, ok := s.settings.Bots.Models[bots.IndexID]
		return !ok && !s.botChatState(botPage(s.App.Identity.ID, bots.IndexID)).picking
	})
	if _, model, err := s.App.BotRoute(bots.IndexID); err != nil || model != "gpt-6.1" {
		t.Fatalf("default not restored: %s %v", model, err)
	}
}

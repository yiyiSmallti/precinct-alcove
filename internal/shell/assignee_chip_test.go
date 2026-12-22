package shell

// 新任务页的 交给：选了一个 bot 之后，交给 本身仍在那里——那是改回 Index 的
// 唯一路口；让开的只有权限、独立副本标记和右边的模型 chip。(queue-r5-states 0)
//
// Failure modes, written before the code:
//   - 交给 连自己一起藏起来，任务只能交给这个 bot，改不回 Index；
//   - 交回 Index 之后发送还走 bot 的卡片，而不是 Index 在这个文件夹里做。

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestNewTaskHandsBackToIndex: 交给 says who takes the task, and after a bot
// is picked it stays, naming the bot, so Index stays one click away.
func TestNewTaskHandsBackToIndex(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w1", Name: "季度报告", Dir: t.TempDir(), Profile: "ws-w1", Owner: "personal"})
	s.page = PageTasks
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
	tt.Frame()

	if err := tt.Click("在「季度报告」里新建任务"); err != nil {
		t.Fatalf("no way into the new-task page: %v", err)
	}
	until(t, tt, s, func() bool { return s.page == pageWS+"w1" })
	tt.Frame()
	if !tt.HasText("交给") {
		t.Fatalf("the new-task page has no 交给; texts: %v", tt.Texts())
	}

	// Hand it to Mason.
	if err := tt.Click("运行时"); err != nil {
		t.Fatalf("no 交给 chip: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("交给「Mason」"); err != nil {
		t.Fatalf("no Mason in 交给: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	// The chip is still there, naming Mason.
	if !tt.HasText("交给 Mason") {
		t.Fatalf("交给 vanished after handing the task to Mason; texts: %v", tt.Texts())
	}
	// A bot's task runs as the bot sets it: no permission chip, no model.
	if tt.HasText("工作区内放行") || tt.HasText("只读放行") {
		t.Fatalf("the permission chip still shows for Mason's task; texts: %v", tt.Texts())
	}

	// And back to Index, from the same chip.
	if err := tt.Click("运行时"); err != nil {
		t.Fatalf("交给 cannot be opened again: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("交给「" + s.agentName() + "」"); err != nil {
		t.Fatalf("no way back to %s: %v; texts: %v", s.agentName(), err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("交给 Mason") {
		t.Fatalf("交给 still says Mason; texts: %v", tt.Texts())
	}
	if !tt.HasText("交给 " + s.runtimeTitle(alrt.KindIndex)) {
		t.Fatalf("交给 does not name Index's runtime; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	draftBot := s.view("w1").draftBot
	s.mu.Unlock()
	if draftBot != "" {
		t.Fatalf("the draft still goes to a bot: %q", draftBot)
	}

	// Sending goes to Index: a task here, no card for Mason.
	before, err := s.App.Board.List()
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("消息"); err != nil {
		t.Fatalf("no composer: %v", err)
	}
	tt.Type("把 data/ 下的报表汇总成季度报告")
	tt.Key(0, ui.KeyEnter)
	until(t, tt, s, func() bool {
		v := s.view("w1")
		return len(v.tasks) == 1
	})
	s.mu.Lock()
	var kind string
	for _, tk := range s.view("w1").tasks {
		kind = tk.meta.RuntimeKind()
	}
	s.mu.Unlock()
	if kind != alrt.KindIndex {
		t.Fatalf("the new task runs on %q, not Index", kind)
	}
	after, err := s.App.Board.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("a card went out (%d cards, was %d)", len(after), len(before))
	}
}

func TestNewTaskLocalAgentOnce(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	report := &agents.Report{}
	for _, id := range []string{"claude", "codex", "agy"} {
		a, _ := agents.Get(id)
		report.Agents = append(report.Agents, agents.Status{Agent: a, Path: "/fake/" + id})
	}
	if _, err := s.App.SyncLocalAgentBots(report.InstalledAgents()); err != nil {
		t.Fatal(err)
	}
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.agents.report = report
	s.page = pageWS + v.ws.ID
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.contacts) >= 6 })
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("%v: %v", err, tt.Texts())
		}
		tt.Frame()
	}
	click("运行时")
	shot(t, tt, "task-assignee")
	for _, st := range report.Agents {
		if tt.HasText("交给「"+st.Title+"」") || !tt.HasText(st.Title+"（我的账号）") {
			t.Fatalf("duplicate or missing %s: %v", st.ID, tt.Texts())
		}
	}
	click("交给「Mason」")
	click("运行时")
	click("Codex（我的账号）")
	s.mu.Lock()
	bot, kind := v.draftBot, v.draftRuntime
	s.mu.Unlock()
	if bot != "" || kind != draftTerminal+"codex" {
		t.Fatalf("still assigned to %q, runtime %q", bot, kind)
	}

	// An owner-created bot with the same title remains a card destination.
	autoBot(t, s, "review", "Codex")
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading })
	click("运行时")
	click("交给「Codex」")
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.draftBot != s.App.Identity.ID+"/review" {
		t.Fatalf("same-name contact resolved to %q", v.draftBot)
	}
}

func TestCodexModelAndRuntimeSelection(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.page = pageWS + v.ws.ID
	s.settings.DefaultRuntime = "codex"
	s.creds = []credentials.Credential{{ID: "route", Label: "test", Provider: "custom", Model: "gateway/selected-model"}}
	s.agents.report = &agents.Report{}
	s.availRuntimes = []alrt.ProviderInfo{
		{Kind: "index", Title: "Index", Ready: true, Builtin: true},
		{Kind: "codex", Title: "Codex", Ready: true},
		{Kind: "codex-native", Title: "Codex（本机）", Mode: "native", Ready: true},
	}
	s.mu.Unlock()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	if !tt.HasText("Codex · 托管") || !tt.HasText("selected-model") {
		t.Fatal(tt.Texts())
	}
	click("运行时")
	click("Codex · 本机")
	if tt.HasText("selected-model") || !tt.HasText("跟随本机配置") || v.draftRuntime != "codex-native" {
		t.Fatal(tt.Texts(), v.draftRuntime)
	}
	click("运行时")
	click("交给「" + s.agentName() + "」")
	if !s.indexTask(v, nil) || !tt.HasText("交给 Index") {
		t.Fatal(tt.Texts(), v.draftRuntime)
	}
	click("运行时")
	click("Codex · 托管（默认）")
	if s.indexTask(v, nil) || s.nativeModel(v, nil) || !tt.HasText("selected-model") {
		t.Fatal(tt.Texts(), v.draftRuntime)
	}
}

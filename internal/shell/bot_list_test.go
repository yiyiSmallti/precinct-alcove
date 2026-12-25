package shell

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// withAssistant installs Index's assistant plugin in the test window.
func withAssistant(s *Shell) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins = append(s.plugins, host.Installed{
		Name: dailySource, Title: "日常助手", Assistant: true, Sidecar: "bin/daily",
		Capabilities: []string{"inbox"},
	})
}

// The Bot list is colleagues with names and specialties: the coding CLIs
// sitting beside it are executors, so the sidebar and other lists of people
// leave them out, while settings and 新任务 still offer them as executors.
func TestBotListHidesExecutorsKeepsSettingsAndNewTask(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	report := &agents.Report{}
	for _, id := range []string{"claude", "codex"} {
		a, ok := agents.Get(id)
		if !ok {
			t.Fatalf("missing %s in catalog", id)
		}
		report.Agents = append(report.Agents, agents.Status{Agent: a, Path: "/fake/" + id})
	}
	if _, err := s.App.SyncLocalAgentBots(report.InstalledAgents()); err != nil {
		t.Fatal(err)
	}
	taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.agents.report = report
	s.availRuntimes = []alrt.ProviderInfo{
		{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true},
		{Kind: "claude-code", Title: "Claude Code", Ready: true},
		{Kind: "codex", Title: "Codex", Ready: true},
	}
	s.page = PageTasks
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if s.bots.loading {
			return false
		}
		seen := map[string]bool{}
		for _, ct := range s.bots.contacts {
			seen[ct.ID] = true
		}
		return seen["claude"] && seen["codex"]
	})
	s.mu.Lock()
	for _, ct := range append(s.otherContacts(), s.sidebarBots()...) {
		if ct.Source == bots.SourceLocalAgent {
			t.Fatalf("local agent %s listed as a bot", ct.ID)
		}
	}
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("Claude Code") || tt.HasText("Codex") {
		t.Fatalf("the sidebar lists a coding CLI as a bot; texts: %v", tt.Texts())
	}

	// 设置 › 执行者 still lists both agents.
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("Claude Code") || !tt.HasText("Codex") {
		t.Fatalf("settings lost the executors; texts: %v", tt.Texts())
	}

	// 新任务's menu still offers both: 交给 for the runtimes and the
	// terminal rows for the installed CLIs.
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("新建"); err != nil {
		t.Fatalf("no 新任务 menu: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"交给 Claude Code", "交给 Codex · 托管", sessionItem("claude"), sessionItem("codex")} {
		if !tt.HasText(want) {
			t.Fatalf("新任务 lost %q; texts: %v", want, tt.Texts())
		}
	}
}

// Commands and @ mentions list people too, not the coding CLIs.
func TestContactListsSkipLocalAgents(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	home := s.App.Identity.ID
	s.bots.contacts = []app.Contact{
		{ID: "helper", Name: "小助手", Home: home, Signature: "整理资料"},
		{ID: "claude", Name: "Claude Code", Home: home, Source: bots.SourceLocalAgent, Avatar: app.LocalAgentAvatarPrefix + "claude"},
	}
	for _, cmd := range s.paletteDestinations() {
		if cmd.source == "bot" && strings.Contains(cmd.title, "Claude Code") {
			t.Fatalf("command palette lists local agent: %+v", cmd)
		}
	}
	for _, m := range s.mentionChoices(nil, nil, "") {
		if strings.Contains(m.name, "Claude Code") {
			t.Fatalf("@ mention lists local agent: %+v", m)
		}
	}
	if !slices.ContainsFunc(s.mentionChoices(nil, nil, "小助手"), func(m mention) bool { return m.name == "小助手" }) {
		t.Fatal("@ mention lost a real bot")
	}
	// Chat lookup indexes bot conversations, not local agent chats.
	s.bots.convs = map[string]bots.Conversation{
		botPage(home, "claude"): {Messages: []bots.Message{{From: "me", Text: "local-agent-secret"}}},
	}
	hits, err := s.chatSource()(t.Context(), "", "local-agent-secret")
	if err != nil || len(hits) != 0 {
		t.Fatalf("chat lookup returned local agent chat: %v, %v", hits, err)
	}
}

// 看板's executor filter leaves the coding CLIs out as bots; terminal rows
// keep naming the program they run.
func TestBoardFilterSkipsLocalAgents(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bots.contacts = []app.Contact{
		{ID: "maker", Name: "Loom", Source: bots.SourceFirstParty},
		{ID: "claude", Name: "Claude Code", Source: bots.SourceLocalAgent, Avatar: app.LocalAgentAvatarPrefix + "claude"},
	}
	rows := []taskRow{
		{key: "a", botName: "Loom"},
		{key: "b", botName: "Claude Code"},
		{key: "c", botName: "Claude Code · 终端"},
	}
	if got, want := s.boardFilterNames(rows), []string{"Loom", "Claude Code · 终端"}; !slices.Equal(got, want) {
		t.Fatalf("filter names = %v, want %v", got, want)
	}
}

// Index's sidebar row is only there while her assistant plugin is installed
// (or her runtime is on its way); a row that opens a page nothing can be
// sent to is not shown.
func TestIndexRowFollowsAssistantPlugin(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.contacts) > 0 })
	tt.Frame()
	if _, ok := tt.Find(s.agentName()); ok {
		t.Fatalf("Index is listed without her assistant plugin; texts: %v", tt.Texts())
	}

	withAssistant(s)
	tt.Frame()
	if _, ok := tt.Find(s.agentName()); !ok || !tt.HasText("在线 · 说一句就开始") {
		t.Fatalf("installed assistant has no Index row; texts: %v", tt.Texts())
	}

	// Her runtime listed but not ready yet: the row stays, saying so.
	s.mu.Lock()
	s.availRuntimes = []alrt.ProviderInfo{{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: false}}
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find(s.agentName()); !ok || !tt.HasText("正在准备 · 好了就能说话") {
		t.Fatalf("preparing Index is missing; texts: %v", tt.Texts())
	}

	// The assistant plugin is not complete yet while the runtime is
	// getting ready: still the row, still 正在准备.
	s.mu.Lock()
	s.plugins = nil
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find(s.agentName()); !ok || !tt.HasText("正在准备 · 好了就能说话") {
		t.Fatalf("preparing plugin has no Index row; texts: %v", tt.Texts())
	}

	// Ready runtime, no assistant: hidden again.
	s.mu.Lock()
	s.availRuntimes = nil
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find(s.agentName()); ok {
		t.Fatalf("Index without her plugin is listed once ready; texts: %v", tt.Texts())
	}
}

// With no bot to list (Index hidden too) the sidebar says so and offers 新 Bot.
func TestEmptyBotRosterOffersNewBot(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading })
	s.mu.Lock()
	s.bots.contacts = nil
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("还没有 Bot") {
		t.Fatalf("empty Bot list says nothing; texts: %v", tt.Texts())
	}
	if _, ok := tt.Find("新 Bot"); !ok {
		t.Fatalf("empty Bot list offers no 新 Bot; texts: %v", tt.Texts())
	}
	if err := tt.Click("新 Bot"); err != nil {
		t.Fatalf("新 Bot is not clickable: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	notice := s.notice
	s.mu.Unlock()
	if !strings.Contains(notice, "Loom") {
		t.Fatalf("新 Bot did not enter the bot flow; notice: %q", notice)
	}
}

// Viewing another device follows that device's plugin and runtime state,
// and keeps its coding CLIs out of the Bot list too.
func TestBotListFollowsRemoteDevice(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	s.mu.Lock()
	s.bots.contacts = []app.Contact{
		{ID: bots.IndexID, Name: "Index", Home: "local", Source: bots.SourceFirstParty},
		{ID: "maker", Name: "Loom", Home: "local", Source: bots.SourceFirstParty},
		{ID: "claude", Name: "Claude Code", Home: "peer", Source: bots.SourceLocalAgent, Avatar: app.LocalAgentAvatarPrefix + "claude"},
	}
	s.bots.loading = false
	s.mu.Unlock()

	// The remote device has no assistant plugin installed.
	snap := remoteSnap("r1")
	snap.AvailableRuntimes = []alrt.ProviderInfo{{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true}}
	s.mu.Lock()
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "peer", DeviceName: "Peer"}, snap)
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("Claude Code") {
		t.Fatalf("remote view lists a coding CLI; texts: %v", tt.Texts())
	}
	if _, ok := tt.Find(s.agentName()); ok {
		t.Fatalf("remote view lists Index without her plugin; texts: %v", tt.Texts())
	}

	// The remote device has the assistant plugin, its runtime preparing.
	snap = remoteSnap("r1")
	snap.Plugins = []mesh.PluginSnapshot{{Installed: host.Installed{
		Name: dailySource, Title: "日常助手", Assistant: true, Sidecar: "bin/daily", Capabilities: []string{"inbox"},
	}}}
	snap.AvailableRuntimes = []alrt.ProviderInfo{{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: false}}
	s.mu.Lock()
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "peer", DeviceName: "Peer"}, snap)
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find(s.agentName()); !ok || !tt.HasText("正在准备 · 好了就能说话") || tt.HasText("Claude Code") {
		t.Fatalf("remote Index or Bot list wrong; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	s.restoreLocalLocked()
	s.mu.Unlock()
}

// A local agent's old conversations were terminal sessions in the default
// folder; they stay in the sidebar's tasks and open, and their 新对话 button
// still reaches a fresh conversation.
func TestLocalAgentOldChatsStayReachable(t *testing.T) {
	s, tt := agentInSidebar(t)
	if tt.HasText("Antigravity CLI") {
		t.Fatalf("local agent is listed in the sidebar; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	scratch := s.scratchID
	s.mu.Unlock()
	now := time.Now().UTC()
	if err := s.App.Tasks.Put(scratch, tasks.Task{
		ID: "chat-old-agy", Title: "之前的 Antigravity 对话", Runtime: tasks.RuntimeTerminal,
		Terminal:  &tasks.Terminal{Program: "agy", Exited: true},
		CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	s.reload()
	until(t, tt, s, func() bool {
		v := s.views[scratch]
		return s.scratchID == scratch && v != nil && v.tasks["chat-old-agy"] != nil && !s.bots.loading
	})
	s.mu.Lock()
	s.page = PageAutomations
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("之前的 Antigravity 对话"); err != nil {
		t.Fatalf("old local agent session is not in the sidebar tasks: %v; texts: %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		v := s.views[scratch]
		return s.page == pageWS+scratch && v != nil && v.current == "chat-old-agy"
	})
	s.mu.Lock()
	ct, ok := s.contact(botPage(s.App.Identity.ID, "agy"))
	inFront := ok && s.localAgentInFront(ct)
	s.mu.Unlock()
	if !inFront {
		t.Fatalf("old session does not resolve to its local agent: %v", ok)
	}
	tt.Frame()
	if err := tt.Click("新对话"); err != nil {
		t.Fatalf("no way from the old conversation to a new one: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("选择目录启动") || tt.HasText("选择文件夹…") {
		t.Fatalf("the agent asks for a folder first; texts: %v", tt.Texts())
	}
	if _, ok := tt.Find("消息"); !ok {
		t.Fatalf("新对话 shows no empty conversation; texts: %v", tt.Texts())
	}
}

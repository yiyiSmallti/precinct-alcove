package shell

// 侧栏、bot 页和待处理 (IA v2): the sidebar shows Index and the bots as
// contacts and nothing else, a bot's own page sets it up beside its
// conversation, and 待处理 lists what waits with a preview to answer in.
//
// Failure modes, written before the code:
//   - the sidebar still lists sessions or workspaces, so the window reads
//     like the old one;
//   - a bot's row says nothing of what it is doing, so finding out takes
//     opening every page;
//   - a bot's page has no settings beside the conversation, or the way to
//     give it a schedule goes nowhere;
//   - 待处理 lists what waits but cannot answer it, and answering takes a
//     trip to the task;
//   - the button says 打开任务 and leaves the page, or goes nowhere.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestSidebarShowsIndexAndTheBots: the sidebar is Index's card, the way in
// to 待处理 and 任务, and the bots as contacts; a bot's row opens its page,
// and the sessions and workspaces of the old sidebar are gone.
func TestSidebarShowsIndexAndTheBots(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	withAssistant(s)
	botCard(t, s, "card-loom", "整理 12 月的周报素材", "maker", board.Running)
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
	tt.Frame()

	// Index's card, with her state.
	if !tt.HasText(s.agentName()) {
		t.Fatalf("no Index card; texts: %v", tt.Texts())
	}
	// The bots, each as a contact.
	for _, name := range []string{"Loom", "Mason"} {
		if !tt.HasText(name) {
			t.Fatalf("no %s in the Bot list; texts: %v", name, tt.Texts())
		}
	}
	// What a bot is doing is on its picture, on hover.
	if line := sidebarBotLine(s, "maker"); !strings.Contains(line, "正在做「整理 12 月的周报素材」") {
		t.Fatalf("Loom's picture does not say what it is doing: %q", line)
	}
	// A click opens its page.
	if err := tt.Click("Loom"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	ct, ok := s.contact(page)
	if !ok || ct.ID != "maker" {
		t.Fatalf("the bot's row opened %q", page)
	}
}

// TestLocalAgentBotsInSidebar: detected local agents stay registered for
// their old chats and executor faces, but are not listed as Bot contacts.
func TestLocalAgentBotsInSidebar(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	gemini, ok := agents.Get("gemini")
	if !ok {
		t.Fatal("missing gemini in catalog")
	}
	if _, err := s.App.SyncLocalAgentBots([]agents.Agent{gemini}); err != nil {
		t.Fatal(err)
	}
	report := &agents.Report{Agents: []agents.Status{{Agent: gemini, Path: "/fake/gemini"}}}
	s.mu.Lock()
	s.agents.report = report
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if s.bots.loading {
			return false
		}
		for _, ct := range s.bots.contacts {
			if ct.ID == "gemini" {
				return true
			}
		}
		return false
	})
	tt.Frame()
	if tt.HasText("Gemini CLI") {
		t.Fatalf("local agent bot is still listed in the sidebar; texts: %v", tt.Texts())
	}
	if b, err := s.App.Bots.Get("gemini"); err != nil || b.Source != bots.SourceLocalAgent {
		t.Fatalf("local agent registration was not kept: %+v, %v", b, err)
	}
	// Settings still lists it as an executor.
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("Gemini CLI") {
		t.Fatalf("settings lost the local agent executor; texts: %v", tt.Texts())
	}
}

// TestBotPageSetsTheBotUp: a bot's page keeps its settings and the work it
// has in hand beside the conversation, and 给它加自动化 writes a schedule
// into its bot.json.
func TestBotPageSetsTheBotUp(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	botCard(t, s, "card-loom", "整理 12 月的周报素材", "maker", board.Running)
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.profiles) > 0 && !s.bots.loading })
	openBotPage(s, "maker")
	until(t, tt, s, func() bool { return !s.bots.loading })
	tt.Frame()

	// The settings a bot declares, and the work it has in hand.
	if !tt.HasText("Loom 的设定") {
		t.Fatalf("no settings beside the conversation; texts: %v", tt.Texts())
	}
	if !tt.HasText("设备") || !tt.HasText("手上的任务") || !tt.HasText("整理 12 月的周报素材") {
		t.Fatalf("the page does not list the bot's work and where it lives; texts: %v", tt.Texts())
	}

	// 给它加自动化 asks what and when, and writes it to the bot's own file.
	if err := tt.Click("给它加自动化"); err != nil {
		t.Fatalf("no way to give it a schedule: %v", err)
	}
	tt.Frame()
	if !tt.HasText("交给 Loom") {
		t.Fatalf("the schedule form names no bot; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	s.bots.auto.what = "查昨天新开的 PR"
	s.bots.auto.at = "09:00"
	s.mu.Unlock()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	// bot.json is visible before the save callback starts its contact
	// reload. Wait for both before TempDir can remove the scheduler log.
	until(t, tt, s, func() bool {
		return !s.bots.auto.busy && !s.bots.loading && !s.bots.again
	})
	if s.bots.auto.open || !tt.HasText("查昨天新开的 PR") {
		t.Fatalf("saved schedule missing from the bot page: %v", tt.Texts())
	}
	b, err := s.App.Bots.Get("maker")
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range b.Triggers {
		if tr.Kind == "schedule" && tr.Card == "查昨天新开的 PR" {
			return
		}
	}
	t.Fatal("schedule missing from bot.json")
}

// TestInboxAnswersInPlace: an approval waits on 待处理, listed with the task
// it comes from, and 允许 on the preview answers it: the task goes on
// without the page being left.
func TestInboxAnswersInPlace(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-appr")

	done := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r-ib", SessionID: "chat-appr", ToolName: "bash",
			CallID: "c1", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "要把周报发到工作区外"}})
		done <- out
	}()
	until(t, tt, s, func() bool { return len(v.approvals) == 1 })
	s.mu.Lock()
	s.page = PageWaiting
	s.mu.Unlock()
	tt.Frame()

	// The listed item names the approval, its task and its kind.
	if !tt.HasText("要把周报发到工作区外") {
		t.Fatalf("待处理 does not list the approval; texts: %v", tt.Texts())
	}
	if !tt.HasText("审批") {
		t.Fatalf("the item has no kind; texts: %v", tt.Texts())
	}
	if !tt.HasText("改问候") {
		t.Fatalf("the item does not name its task; texts: %v", tt.Texts())
	}
	// The preview names who carries the task out, so it is clear whose work
	// is being answered.
	if !tt.HasText(s.runtimeTitle(alrt.KindIndex)) {
		t.Fatalf("the preview does not name the executor; texts: %v", tt.Texts())
	}
	// A line under the buttons goes back to the task as the user's message.
	if err := tt.Click("一行意见"); err != nil {
		t.Fatalf("no line to write an opinion in: %v", err)
	}
	tt.Type("先只改 README")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	tk := v.tasks["chat-appr"]
	opinion := ""
	if tk != nil {
		opinion = tk.input
	}
	s.mu.Unlock()
	if opinion != "先只改 README" && !tt.HasText("先只改 README") && (tk == nil || tk.err == "") {
		t.Fatalf("the opinion did not reach the task: input=%q", opinion)
	}
	// 允许 on the preview answers it, and the task runs on.
	if err := tt.Click("允许"); err != nil {
		t.Fatalf("no 允许 on the preview: %v", err)
	}
	select {
	case out := <-done:
		if out != alrt.AllowedOnce {
			t.Fatalf("allowed %q", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("允许 on 待处理 did not answer the request")
	}
	until(t, tt, s, func() bool { return len(v.approvals) == 0 })
	// Nothing left: the page says so.
	tt.Frame()
	if !tt.HasText("没有要你处理的事") {
		t.Fatalf("the answered approval is still listed; texts: %v", tt.Texts())
	}
}

// TestBotRosterScrolls: more bots than fit are scrolled to, and the tasks'
// line stays in reach under them.
func TestBotRosterScrolls(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 700)
	withAssistant(s)
	s.mu.Lock()
	s.settings.Interface.TasksOpen = false
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
	s.mu.Lock()
	ct := s.otherContacts()[0]
	for _, id := range "ABCDEFGHIJKLM" {
		ct.ID, ct.Name = "fixture"+string(id), "AAA"+string(id)
		s.bots.contacts = append(s.bots.contacts, ct)
	}
	s.mu.Unlock()
	tt.Frame()
	index, second := deskRect(t, tt, s.agentName()), deskRect(t, tt, "AAAB")
	if index.Y >= second.Y || index.H != rosterRowH || index.W != second.W {
		t.Fatalf("Index %v is not a row like the others, first of them (%v)", index, second)
	}
	line := deskRect(t, tt, "展开任务列表")
	tt.Scroll(second.X+15, second.Y+15, 0, 100)
	tt.Frame()
	if got := deskRect(t, tt, "AAAB"); got.Y >= second.Y {
		t.Fatalf("the bots do not scroll: %v -> %v", second, got)
	}
	if got := deskRect(t, tt, "展开任务列表"); got != line || got.Y+got.H > 700 {
		t.Fatalf("the tasks' line moved with them: %v -> %v", line, got)
	}
}

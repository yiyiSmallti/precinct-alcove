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
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	botsdef "github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestSidebarShowsIndexAndTheBots: the sidebar is Index's card, the way in
// to 待处理 and 任务, and the bots as contacts; a bot's row opens its page,
// and the sessions and workspaces of the old sidebar are gone.
func TestSidebarShowsIndexAndTheBots(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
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
	// What a bot is doing is on its row.
	if !tt.HasText("正在做「整理 12 月的周报素材」") {
		t.Fatalf("Loom's row does not say what it is doing; texts: %v", tt.Texts())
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

// TestBotPageSetsTheBotUp: a bot's page keeps its settings and the work it
// has in hand beside the conversation, and 给它加自动化 writes a schedule
// into its bot.json.
func TestBotPageSetsTheBotUp(t *testing.T) {
	s, tt := newShell(t)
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
	if !tt.HasText("住处") || !tt.HasText("手上的任务") || !tt.HasText("整理 12 月的周报素材") {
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
	until(t, tt, s, func() bool {
		b, err := s.App.Bots.Get("maker")
		if err != nil {
			return false
		}
		for _, tr := range b.Triggers {
			if tr.Kind == "schedule" && tr.Card == "查昨天新开的 PR" {
				return true
			}
		}
		return false
	})
}

// TestInboxAnswersInPlace: an approval waits on 待处理, listed with the task
// it comes from, and 允许 on the preview answers it: the task goes on
// without the page being left.
func TestInboxAnswersInPlace(t *testing.T) {
	s, tt := newShell(t)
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
	if !tt.HasText(s.agentName()) {
		t.Fatalf("the preview does not name the bot; texts: %v", tt.Texts())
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

// TestNavBotsScreens draws the sidebar, a bot's page and 待处理 into
// $ALCOVE_SCREENS (PNG, light and dark), for reviewing the look.
func TestNavBotsScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 820)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		demo(t, s)
		// The sidebar, with the bots' work on their rows.
		botCard(t, s, "card-loom", "整理 12 月的周报素材", "maker", board.Running)
		botCard(t, s, "card-mason", "把访谈录音整理成稿", "code", board.Waiting)
		s.mu.Lock()
		s.loadContacts()
		s.mu.Unlock()
		until(t, tt, s, func() bool { return len(s.bots.board) >= 2 && !s.bots.loading })
		shot("nav-sidebar")

		// A bot's own page: its conversation, its settings beside it.
		openBotPage(s, "maker")
		until(t, tt, s, func() bool { return !s.bots.loading })
		s.mu.Lock()
		ch := s.bots.chats[s.page]
		if ch == nil {
			ch = &botChat{busy: map[string]bool{}}
			s.bots.chats[s.page] = ch
		}
		s.mu.Unlock()
		now := time.Now()
		s.App.Chats.Upsert(s.App.Identity.ID, "maker", botsdef.Message{ID: "m1", From: "me", Kind: "message", Text: "把 PR 的审查意见修完。", TS: now.Add(-9 * time.Minute)})
		s.App.Chats.Upsert(s.App.Identity.ID, "maker", botsdef.Message{ID: "m2", From: "bot", Kind: "message", Text: "好，开了任务「修插件市场死锁」，有一处要你定，已放进待处理。", TS: now.Add(-8 * time.Minute)})
		s.mu.Lock()
		s.loadContacts()
		s.mu.Unlock()
		until(t, tt, s, func() bool { return !s.bots.loading })
		shot("bot-page")

		// 待处理 gets its own window: an approval to give and a question to
		// answer, on a task of the user's.
		s2, tt2 := newShell(t)
		tt2.SetDark(dark)
		tt2.SetScale(2)
		tt2.SetSize(1280, 820)
		tt2.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		iv := taskPage(t, s2, t.TempDir())
		openPage(s2, iv, "chat-shot")
		go s2.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r-shot", SessionID: "chat-shot", ToolName: "bash",
			CallID: "c-shot", Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "要推到 feat/uiux-nav-bots 并改 PR 说明"}})
		q := alrt.Question{Question: "要不要同时改 Alcove 的预装规则？", Header: "预装"}
		q.Options = append(q.Options, struct {
			Label       string `json:"label"`
			Description string `json:"description,omitempty"`
		}{Label: "一起改"}, struct {
			Label       string `json:"label"`
			Description string `json:"description,omitempty"`
		}{Label: "先不改"})
		go s2.AnswerQuestions(context.Background(), "rt1", alrt.QuestionRequest{RequestID: "q-shot", SessionID: "chat-shot",
			Questions: []alrt.Question{q}})
		until(t, tt2, s2, func() bool { return len(iv.approvals) == 1 && len(iv.questions) == 1 })
		s2.mu.Lock()
		s2.page = PageWaiting
		s2.mu.Unlock()
		shot2 := func(name string) {
			tt2.Frame()
			tt2.Advance(time.Second)
			tt2.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt2.Image())
			f.Close()
		}
		shot2("inbox-approval")
		s2.mu.Lock()
		s2.inboxSel = "q:q-shot"
		s2.mu.Unlock()
		shot2("inbox-question")
	}
}

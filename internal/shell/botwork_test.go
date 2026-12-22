package shell

// A bot's work in progress, said where the user is: at the end of its row in
// the sidebar's 助手, and in a 正在做 block over its own conversation. Both
// read the window's copy of the board alone, so they say what the task page
// does about the same cards.
// Failure modes, written before the code:
//   - a bot with cards at work reads as idle in the sidebar, so who is doing
//     something takes opening every bot's page;
//   - a wait of the user's hides behind work, or behind the unread count;
//   - a bot with nothing going says 0 在跑, which is noise in the sidebar;
//   - a bot's page lists cards that are over, or misses one that waits, or
//     says 正在做 with nothing under it.

import (
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
)

// botCard puts a card on the board, given to one of the first-party bots.
func botCard(t *testing.T, s *Shell, id, title, assignee, state string) {
	t.Helper()
	if _, err := s.App.Board.Put(board.Card{ID: id, Title: title, Assignee: assignee, Home: s.App.Identity.ID, Origin: "me", State: state}); err != nil {
		t.Fatal(err)
	}
}

// openBotPage shows a bot's conversation and reads it again.
func openBotPage(s *Shell, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ct := range s.bots.contacts {
		if ct.ID == id {
			s.page = botPage(ct.Home, ct.ID)
		}
	}
	s.loadContacts()
}

// TestBotWorkInTheSidebarAndItsPage: Loom has a card at work and Mason one
// waiting on the user. The sidebar's rows say so, and Loom's page lists the
// card as the task page does.
func TestBotWorkInTheSidebarAndItsPage(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	botCard(t, s, "card-loom", "整理 12 月的周报素材", "maker", board.Running)
	botCard(t, s, "card-mason", "把访谈录音整理成稿", "code", board.Waiting)
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.board) >= 2 && !s.bots.loading })
	tt.Frame()

	// The bots' pictures say on hover what each is doing: Loom the card it
	// is on, Mason the one waiting on the user, whose count is on its corner.
	if line := sidebarBotLine(s, "maker"); !strings.Contains(line, "正在做「整理 12 月的周报素材」") {
		t.Fatalf("Loom's picture does not say what it is doing: %q", line)
	}
	if line := sidebarBotLine(s, "code"); !strings.Contains(line, "件"+wordWaits) {
		t.Fatalf("Mason's picture does not say it waits: %q", line)
	}

	// Loom's page lists the cards it has in hand beside its conversation.
	openBotPage(s, "maker")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	tt.Frame()
	if !tt.HasText("手上的任务") {
		t.Fatalf("Loom's page says nothing about what it has in hand; texts: %v", tt.Texts())
	}
	if !tt.HasText("整理 12 月的周报素材") {
		t.Fatalf("Loom's page does not list its card; texts: %v", tt.Texts())
	}
	// A click on it goes where a click on the same row goes on the task
	// page: to the bot's conversation.
	if err := tt.Click("整理 12 月的周报素材"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	page := s.page
	ct, _ := s.contact(page)
	s.mu.Unlock()
	if page != botPage(ct.Home, "maker") {
		t.Fatalf("the card opened %q", page)
	}
}

// TestBotWithNothingGoingStaysQuiet: a bot whose cards are all over says
// nothing in the sidebar, and its page has no 正在做.
func TestBotWithNothingGoingStaysQuiet(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	botCard(t, s, "card-done", "整理 12 月的周报素材", "maker", board.Done)
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.board) >= 1 && !s.bots.loading })
	tt.Frame()

	for _, txt := range tt.Texts() {
		if txt == wordWaits || strings.HasSuffix(txt, " 在跑") {
			t.Fatalf("a bot with nothing going says %q; texts: %v", txt, tt.Texts())
		}
	}

	openBotPage(s, "maker")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	tt.Frame()
	if tt.HasText("手上的任务") {
		t.Fatalf("a bot with nothing going lists no tasks, but the page says 手上的任务; texts: %v", tt.Texts())
	}
}

// sidebarBotLine is what a bot's picture in the sidebar says on hover.
func sidebarBotLine(s *Shell, id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ct := range s.bots.contacts {
		if ct.ID == id {
			waiting, running := s.botWork(ct)
			return botLine(ct, waiting, running)
		}
	}
	return ""
}

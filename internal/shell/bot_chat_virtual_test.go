package shell

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func seedBotMessages(t *testing.T, s *Shell, botID string, count int) {
	t.Helper()
	home := s.App.Identity.ID
	base := time.Now().UTC().Add(-time.Duration(count) * time.Minute)
	for i := range count {
		from := "bot"
		if i%2 == 0 {
			from = "me"
		}
		m := bots.Message{
			ID:   fmt.Sprintf("m-%03d", i),
			From: from,
			Kind: "message",
			Text: fmt.Sprintf("bot-chat-line-%03d", i),
			TS:   base.Add(time.Duration(i) * time.Minute),
		}
		if _, err := s.App.Chats.Upsert(home, botID, m); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBotChatVirtualizesLongHistory(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)

	const total = 120
	seedBotMessages(t, s, "maker", total)

	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 0 && !s.bots.loading })

	openBotPage(s, "maker")
	until(t, tt, s, func() bool {
		cv, ok := s.bots.convs[s.page]
		return ok && len(cv.Messages) == total && !s.bots.loading
	})
	tt.Frame()

	// Starts at the end: the latest messages are mounted, while old off-screen
	// messages are not built at all.
	if !tt.HasText("bot-chat-line-118") {
		t.Fatalf("expected latest messages at end; texts sample: %v", tt.Texts())
	}
	if tt.HasText("bot-chat-line-000") {
		t.Fatalf("expected earliest message to be virtualized (not mounted)")
	}

	s.mu.Lock()
	ch := s.bots.chats[s.page]
	first, last := ch.list.Visible()
	atEnd := ch.list.AtEnd()
	s.mu.Unlock()
	if !atEnd {
		t.Fatalf("expected list to start at end; visible=[%d,%d)", first, last)
	}
	if first <= 50 || last != total-1 {
		t.Fatalf("expected visible window near end, got [%d,%d]", first, last)
	}

	// Scrolling to the top loads older messages and unloads newer ones.
	s.mu.Lock()
	ch.list.ScrollTo(0, ui.Start)
	s.mu.Unlock()
	tt.Frame()

	if !tt.HasText("bot-chat-line-000") {
		t.Fatalf("expected earliest message after scrolling to top")
	}
	// Check the second-to-last message (the very last message is also shown as
	// the contact's sidebar preview).
	if tt.HasText("bot-chat-line-118") {
		t.Fatalf("expected bottom messages to be unloaded when scrolled to top")
	}

	// New messages arriving while scrolled up keep the current view anchored.
	if _, err := s.App.Chats.Upsert(s.App.Identity.ID, "maker", bots.Message{
		ID:   "m-120",
		From: "bot",
		Kind: "message",
		Text: "bot-chat-line-120",
		TS:   time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.App.Chats.Upsert(s.App.Identity.ID, "maker", bots.Message{
		ID:   "m-121",
		From: "bot",
		Kind: "message",
		Text: "bot-chat-line-121",
		TS:   time.Now().UTC().Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		return len(s.bots.convs[s.page].Messages) == total+2 && !s.bots.loading
	})
	tt.Frame()

	if !tt.HasText("bot-chat-line-000") {
		t.Fatalf("expected view to stay anchored at top when new message arrives")
	}
	if tt.HasText("bot-chat-line-120") {
		t.Fatalf("did not expect list to jump to end while scrolled up")
	}

	// Returning to the end resumes FollowEnd for new messages and live drafts.
	s.mu.Lock()
	ch.list.ScrollToEnd()
	s.mu.Unlock()
	tt.Frame()

	if !tt.HasText("bot-chat-line-120") {
		t.Fatalf("expected latest messages after ScrollToEnd")
	}

	s.onBotDraft("maker", &app.BotDraft{Text: "streaming-reply-tail"})
	until(t, tt, s, func() bool { return s.bots.live["maker"] != nil })
	tt.Frame()

	if !tt.HasText("streaming-reply-tail") {
		t.Fatalf("expected live streaming draft to stay visible at end")
	}
}

func TestBotChatKeepsScrollPerBot(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)

	seedBotMessages(t, s, "maker", 100)
	seedBotMessages(t, s, "code", 100)

	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 0 && !s.bots.loading })

	// Open maker and scroll it to the top.
	openBotPage(s, "maker")
	until(t, tt, s, func() bool { return len(s.bots.convs[s.page].Messages) == 100 && !s.bots.loading })
	tt.Frame()

	s.mu.Lock()
	s.bots.chats[s.page].list.ScrollTo(0, ui.Start)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("bot-chat-line-000") {
		t.Fatalf("expected maker at top")
	}

	// Switch to code: it should independently start at the end.
	openBotPage(s, "code")
	until(t, tt, s, func() bool { return len(s.bots.convs[s.page].Messages) == 100 && !s.bots.loading })
	tt.Frame()
	if !tt.HasText("bot-chat-line-098") || tt.HasText("bot-chat-line-000") {
		t.Fatalf("expected code bot to start at end independently")
	}

	// Switch back to maker: it should still be at the top.
	openBotPage(s, "maker")
	until(t, tt, s, func() bool { return !s.bots.loading })
	tt.Frame()
	s.mu.Lock()
	mFirst, mLast := s.bots.chats[s.page].list.Visible()
	mEnd := s.bots.chats[s.page].list.AtEnd()
	s.mu.Unlock()
	if !tt.HasText("bot-chat-line-000") || tt.HasText("bot-chat-line-098") || mFirst != 0 || mEnd {
		t.Fatalf("expected maker to preserve its scrolled-up position; visible=[%d,%d] atEnd=%v has0=%v has98=%v",
			mFirst, mLast, mEnd, tt.HasText("bot-chat-line-000"), tt.HasText("bot-chat-line-098"))
	}
}

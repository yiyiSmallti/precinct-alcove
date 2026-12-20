package shell

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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

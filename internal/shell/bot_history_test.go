package shell

import (
	"fmt"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestBotCleanVisit(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 800)
	seedBotMessages(t, s, "code", 4)
	s.mu.Lock()
	home := s.App.Identity.ID
	page := botPage(home, "code")
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { _, ok := s.contact(page); return ok && !s.bots.loading })

	open := func() {
		s.mu.Lock()
		ct, _ := s.contact(page)
		s.openBot(ct)
		s.mu.Unlock()
		until(t, tt, s, func() bool { return len(s.bots.convs[page].Messages) >= 4 && !s.bots.loading })
		tt.Frame()
	}
	open()
	if tt.HasText("bot-chat-line-002") || !tt.HasText("查看历史消息") || !tt.HasText("2 条未读") {
		t.Fatalf("initial visit: %v", tt.Texts())
	}
	shot(t, tt, "bot-clean")
	if _, err := s.App.Chats.Upsert(home, "code", bots.Message{ID: "new", From: "me", Text: "接着做刚才的工作"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.convs[page].Messages) == 5 && !s.bots.loading })
	tt.Frame()
	if !tt.HasText("接着做刚才的工作") || tt.HasText("bot-chat-line-002") {
		t.Fatalf("new message: %v", tt.Texts())
	}
	boardClick(t, tt, "查看历史消息")
	if !tt.HasText("bot-chat-line-002") || !tt.HasText("接着做刚才的工作") {
		t.Fatalf("expanded: %v", tt.Texts())
	}
	shot(t, tt, "bot-expanded")
	boardClick(t, tt, "收起历史消息")
	if tt.HasText("bot-chat-line-002") || !tt.HasText("接着做刚才的工作") {
		t.Fatal("collapse lost current exchange")
	}
	open()
	if !tt.HasText("在下面给它发消息，它接的活会出现在「看板」里。") {
		t.Fatal("reopening retained old messages on screen")
	}
	boardClick(t, tt, "在对话中查找")
	if !tt.HasText("bot-chat-line-002") {
		t.Fatal("search did not reveal the history")
	}
}

func TestIndexHistoryRetentionAndPaging(t *testing.T) {
	s, _ := newShell(t)
	withPlugin(s, "inbox")
	s.mu.Lock()
	s.plugins[0].Assistant = true
	ch := s.chat(dailySource)
	ch.entries = append(ch.entries, &chatEntry{out: &outgoing{id: "pending", state: outFailed}})
	for i := range bots.DirectHistory + 1 {
		ch.entries = append(ch.entries, &chatEntry{item: &inboxItem{ID: fmt.Sprint(i), Kind: "message"}})
	}
	s.saveChat(dailySource, ch)
	s.mu.Unlock()
	s.inboxSaves.Wait()
	restored := chat{byID: map[string]*chatEntry{}}
	restored.restore(s.App.LoadInbox(dailySource))
	if len(restored.entries) != bots.DirectHistory+1 || restored.entries[0].out.id != "pending" || restored.entries[1].item.ID != "1" {
		t.Fatalf("saved %d entries", len(restored.entries))
	}
	restored.visit.hidden = len(restored.entries)
	first := func() int { return restored.visit.indexStart(&restored.reader) }
	if first() != len(restored.entries) {
		t.Fatal("restored history visible by default")
	}
	restored.visit.history = true
	if first() != len(restored.entries)-100 {
		t.Fatal("expected latest page")
	}
	restored.visit.earlier = 100
	if first() != len(restored.entries)-200 {
		t.Fatal("expected previous page")
	}
	restored.reader.openFind("older")
	if first() != 0 {
		t.Fatal("search did not cover earlier pages")
	}
}

func TestBotVisitAcrossReloads(t *testing.T) {
	v := botVisit{after: "boundary"}
	view := func(ids ...string) []bots.Message {
		var cv bots.Conversation
		for _, id := range ids {
			cv.Messages = append(cv.Messages, bots.Message{ID: id})
		}
		return v.visible(cv).Messages
	}
	if len(view("stale")) != 0 {
		t.Fatal("flashed the stale cache")
	}
	if got := view("old", "boundary", "one"); len(got) != 1 || got[0].ID != "one" {
		t.Fatal("new arrival missing")
	}
	if got := view("one", "two"); len(got) != 2 {
		t.Fatal("trimming the boundary hid current messages")
	}
}

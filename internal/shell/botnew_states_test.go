package shell

// 新建 bot 的两个谎 (queue-r5-states 7)：bot 已经回了，就不再挂「排队中，还没
// 送到它那里」；第 1/5 问还没答完，就不出「加为联系人？」的结果卡。

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// TestBotAsksAndAnswers: what counts as a question, and as an answer to it.
func TestBotAsksAndAnswers(t *testing.T) {
	question := bots.Message{From: "bot", Kind: "question", Text: "（1/5）你想让这个新 bot 帮你做什么？"}
	choice := bots.Message{From: "bot", Card: json.RawMessage(`{"kind":"choice","options":["甲","乙"]}`)}
	plain := bots.Message{From: "bot", Kind: "message", Text: "做好了。"}
	me := func(text string) bots.Message { return bots.Message{From: "me", Text: text} }

	if !botAsks(question) || !botAsks(choice) || botAsks(plain) || botAsks(me("在吗")) {
		t.Fatal("botAsks misreads a message")
	}
	if !botUnanswered([]bots.Message{me("做个 bot"), question}) {
		t.Fatal("a question with no answer reads answered")
	}
	if botUnanswered([]bots.Message{me("做个 bot"), question, me("整理新闻")}) {
		t.Fatal("an answered question reads unanswered")
	}
	if !botAnswered([]bots.Message{me("做个 bot"), question}, 0) {
		t.Fatal("a reply under a message reads as no reply")
	}
}

// TestBotNewTellsTheTruth: mid-interview, nothing is queued and nothing is
// ready to add; once the bot finishes, the card waits for the owner.
func TestBotNewTellsTheTruth(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 1100)
	home := s.App.Identity.ID
	base := time.Now().UTC().Add(-time.Minute)
	for _, m := range []bots.Message{
		{ID: "m1", From: "me", Kind: "message", Text: "我想做一个新的 bot。", Status: "queued", TS: base},
		{ID: "m2", From: "bot", Kind: "question", TS: base.Add(time.Second),
			Text: "（1/5）你想让这个新 bot 帮你做什么？\n1. 每天整理新闻\n2. 盯着网页变化",
			Card: json.RawMessage(`{"kind":"choice","question":"你想让这个新 bot 帮你做什么？","options":["每天整理新闻","盯着网页变化"],"round":1,"of":5}`)},
	} {
		if _, err := s.App.Chats.Upsert(home, "maker", m); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 0 && !s.bots.loading })
	openBotPage(s, "maker")
	until(t, tt, s, func() bool {
		cv, ok := s.bots.convs[s.page]
		return ok && len(cv.Messages) == 2 && !s.bots.loading
	})
	// loadContacts keeps the drafts it read; this test writes them itself.
	draft := []bots.Page{{Stamp: "r1.1.", Draft: "news", ID: "news", Name: "晨报",
		Signature: "每天早上 8 点整理一页", Source: bots.SourceSelf, Version: 1,
		Items: []bots.PermItem{{Key: "send", Label: "能往外发什么", Value: "不往外发"}},
		Check: bots.CheckResult{OK: true}}}
	s.mu.Lock()
	s.bots.drafts = draft
	s.mu.Unlock()
	tt.Frame()

	// Loom asked and has not been answered: the first line is not on its way,
	// and nothing is ready to add.
	if tt.HasText("排队中，还没送到它那里") {
		t.Fatalf("a message Loom already answered still says 排队中; texts: %v", tt.Texts())
	}
	if tt.HasText("加为联系人？") {
		t.Fatalf("the result card shows mid-interview; texts: %v", tt.Texts())
	}

	// The owner answers: the interview is over, and the card waits.
	if _, err := s.App.Chats.Upsert(home, "maker", bots.Message{ID: "m3", From: "me", Kind: "message",
		Text: "每天整理新闻", TS: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		cv, ok := s.bots.convs[s.page]
		return ok && len(cv.Messages) == 3 && !s.bots.loading
	})
	s.mu.Lock()
	s.bots.drafts = draft
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("加为联系人？") {
		t.Fatalf("the result card does not show once the interview is over; texts: %v", tt.Texts())
	}
}

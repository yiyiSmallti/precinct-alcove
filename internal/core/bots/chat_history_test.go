package bots

import (
	"fmt"
	"testing"
)

func TestDirectHistoryRestart(t *testing.T) {
	c := Chats{Dir: t.TempDir()}
	conv := Conversation{Home: "home", Bot: "code"}
	conv.Messages = append(conv.Messages, Message{ID: "queued", From: "me", Status: "queued"})
	for i := range DirectHistory {
		conv.Messages = append(conv.Messages, Message{ID: fmt.Sprint(i), From: "bot"})
	}
	if err := c.saveLocked(conv); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Upsert("home", "code", Message{ID: "new", From: "bot"}); err != nil {
		t.Fatal(err)
	}
	restored, err := (&Chats{Dir: c.Dir}).Get("home", "code")
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Messages) != 5001 || restored.Messages[0].ID != "queued" || restored.Messages[1].ID != "1" || restored.Last().ID != "new" {
		t.Fatalf("incorrect recent window, %d messages", len(restored.Messages))
	}
}

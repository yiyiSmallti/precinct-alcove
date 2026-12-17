package bots

import (
	"errors"
	"testing"
)

func TestRemoveContactRollback(t *testing.T) {
	chats := Chats{Dir: t.TempDir()}
	if _, err := chats.Upsert("home", "helper", Message{ID: "old", Status: "queued"}); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("failed")
	if err := chats.RemoveContact("home", "helper", true, func() error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if c, err := chats.Get("home", "helper"); err != nil || len(c.Messages) != 1 || c.Messages[0].ID != "old" {
		t.Fatalf("lost history: %+v %v", c, err)
	}
	if err := chats.RemoveContact("home", "..", false, func() error { t.Fatal("unsafe key"); return nil }); err == nil {
		t.Fatal("accepted invalid key")
	}
}

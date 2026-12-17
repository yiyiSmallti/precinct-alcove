package tasks

import (
	"path/filepath"
	"testing"
)

// A task's seed and marks live beside its transcript, the oldest marks go
// first past the bound, and they go with the task.
func TestChatSeedAndMarks(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Path: filepath.Join(dir, "tasks.json"), Dir: filepath.Join(dir, "t")}
	if err := s.Put("ws", Task{ID: "chat-a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSeed("ws", "chat-a", "之前的对话"); err != nil || s.Seed("ws", "chat-a") != "之前的对话" {
		t.Fatal("seed", err)
	}
	for i := 0; i < maxMarks+2; i++ {
		if err := s.AddChatMark("ws", "chat-a", ChatMark{ID: string(rune('a' + i%26)), Text: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if m := s.ChatMarks("ws", "chat-a"); len(m) != maxMarks || m[0].ID != "c" {
		t.Fatalf("marks %d %+v", len(m), m[0])
	}
	if err := s.Remove("ws", "chat-a"); err != nil {
		t.Fatal(err)
	}
	if s.Seed("ws", "chat-a") != "" || s.ChatMarks("ws", "chat-a") != nil {
		t.Fatal("left behind")
	}
	s.DropSeed("ws", "chat-a") // nothing there: no error
}

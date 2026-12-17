package review

import (
	"strings"
	"testing"
	"time"
)

func TestNotePlace(t *testing.T) {
	text := "# 标题\n\n先说 apple。\n再说 apple。\n"
	second := strings.LastIndex(text, "apple")
	n := NewNote("1", text, second, second+5, " 改成梨 ", time.Now())
	if n.Line != 4 || n.Text != "改成梨" || text[n.Start:n.End] != "apple" {
		t.Fatalf("new note = %+v", n)
	}
	// Lines put above it, and one like it: its surroundings tell.
	now := "apple 在前\n" + text
	if got := n.Place(now); got.Lost || got.Start != strings.LastIndex(now, "apple") || got.Line != 5 {
		t.Fatalf("after an edit above = %+v", got)
	}
	if got := n.Place("没有了"); !got.Lost || got.Line != 4 || got.Quote != "apple" {
		t.Fatalf("lost = %+v", got)
	}
	// Back again, it is found again.
	if got := n.Place("没有了").Place(text); got.Lost || got.Start != second {
		t.Fatalf("back = %+v", got)
	}
	if got := (Note{}).Place("abc"); !got.Lost {
		t.Fatalf("an empty quote is nowhere: %+v", got)
	}
}

func TestNotesStoreAndMessage(t *testing.T) {
	s := Store{Dir: t.TempDir() + "/notes"}
	if ns, err := s.Notes("file:a"); err != nil || len(ns) != 0 {
		t.Fatalf("none yet: %v, %v", ns, err)
	}
	text := "一\n二\n三\n"
	a := NewNote("1", text, 0, len("一\n二"), "合成一句", time.Now())
	b := NewNote("2", text, len("一\n二\n"), len("一\n二\n三"), "删掉", time.Now())
	b.SentAt = time.Now()
	if err := s.SaveNotes("file:a", []Note{a, b}); err != nil {
		t.Fatal(err)
	}
	ns, err := s.Notes("file:a")
	if err != nil || len(ns) != 2 || ns[0].Quote != "一\n二" || !ns[1].Sent() {
		t.Fatalf("read back: %+v, %v", ns, err)
	}
	msg := NotesMessage("doc/a.md", ns)
	for _, want := range []string{"doc/a.md:1-2\n> 一\n> 二\n\n合成一句"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("no %q in %q", want, msg)
		}
	}
	if strings.Contains(msg, "删掉") {
		t.Fatalf("a sent note went again: %q", msg)
	}
	if NotesMessage("a.md", ns[1:]) != "" {
		t.Fatal("a message with nothing to say")
	}
	if err := s.SaveNotes("file:a", nil); err != nil {
		t.Fatal(err)
	}
	if ns, err := s.Notes("file:a"); err != nil || len(ns) != 0 {
		t.Fatalf("after removing all: %v, %v", ns, err)
	}
}

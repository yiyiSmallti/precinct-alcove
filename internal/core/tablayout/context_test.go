package tablayout

import "testing"

func TestLayoutContextAndTerminalRestore(t *testing.T) {
	a := Tab{Kind: Task, TaskID: "a"}
	screen := Tab{Kind: Terminal, TaskID: "a"}
	l := New(a)
	left := l.Root
	right := l.Split(left, Right)
	l.Open(right, screen)
	bottom := l.Split(right, Down)
	l.Open(bottom, l.NewPage())
	empty := l.Split(bottom, Right)
	path := Path(t.TempDir(), "ws")
	if err := Save(path, l); err != nil {
		t.Fatal(err)
	}
	restored, err := Load(path)
	if err != nil || restored.Group(empty.ID).ContextTask() != "a" || restored.Group(bottom.ID).ContextTask() != "a" {
		t.Fatal("lost source", err)
	}
	snapshot := l.Clone()
	l.Close(screen.Key(), true)
	if g, _ := l.Find(a.Key()); g != left {
		t.Fatal("closing screen removed conversation")
	}
	l.Reopen()
	if !l.valid() || !snapshot.valid() || snapshot.Group(right.ID).Active != screen.Key() {
		t.Fatal("aliased tree/history")
	}
	if validTab(Tab{Kind: Terminal}) {
		t.Fatal("anonymous PTY accepted")
	}
}

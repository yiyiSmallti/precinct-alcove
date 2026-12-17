package tasks

import (
	"path/filepath"
	"testing"
)

func TestSpacePlacement(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "tasks.json")}
	a, b, c := Ref{"a", "same"}, Ref{"b", "same"}, Ref{"b", "other"}
	for _, r := range []Ref{a, b, c} {
		if err := s.Put(r.Workspace, Task{ID: r.ID}); err != nil {
			t.Fatal(err)
		}
	}
	p := Placement{Parent: b, Status: "review", Sleeping: true}
	if err := s.Place(a, p); err != nil {
		t.Fatal(err)
	}
	if err := s.Place(b, Placement{Parent: c}); err != nil {
		t.Fatal(err)
	}
	if err := s.Place(c, Placement{Parent: a}); err == nil {
		t.Fatal("cycle")
	}
	if err := s.Put(a.Workspace, Task{ID: a.ID, Title: "new"}); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Get(a.Workspace, a.ID); x.Placement != p {
		t.Fatal(x)
	}
	if err := s.Remove(b.Workspace, b.ID); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Get(a.Workspace, a.ID); x.Placement.Parent != (Ref{}) {
		t.Fatal(x)
	}
}

package sched

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoveDependencyLetsTheTaskGoOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.log")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := openTest(t, path, &now)
	submit(t, s, Spec{ID: "one", Kind: "node", Record: true})
	submit(t, s, Spec{ID: "two", Kind: "node", Record: true})
	submit(t, s, Spec{ID: "ask", Kind: "question", Gate: true})
	submit(t, s, Spec{ID: "work", Kind: "work", DependsOn: []string{"one", "two", "ask"}})
	_, err := s.Settle("fail", "one", "me", Permanent, "")
	must(t, err)

	_, err = s.RemoveDependency("r1", "work", "one")
	must(t, err)
	if _, err = s.RemoveDependency("r2", "work", "one"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("removing what is not there: %v", err)
	}
	if _, err = s.RemoveDependency("r3", "work", "ask"); !errors.Is(err, ErrState) {
		t.Fatalf("removing a question: %v", err)
	}
	_, err = s.SettleGate("answer", "ask", "好")
	must(t, err)
	if len(s.Ready()) != 0 {
		t.Fatal("started before the other prerequisite")
	}
	_, err = s.RemoveDependency("r4", "work", "two")
	must(t, err)
	must(t, s.Close())

	s = openTest(t, path, &now)
	if r := s.Ready(); len(r) != 1 || r[0].ID != "work" {
		t.Fatalf("ready = %+v", r)
	}
	start(t, s, "work")
	if _, err = s.RemoveDependency("r5", "work", "ask"); !errors.Is(err, ErrState) {
		t.Fatalf("removing from a running task: %v", err)
	}
}

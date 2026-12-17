package sched

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestGateHoldsDependentsUntilSettled(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "tasks.log")
	open := func() *Scheduler {
		s, err := Open(path, Options{Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	must := func(_ Task, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Configure("limits", Limits{Global: 1}); err != nil {
		t.Fatal(err)
	}
	must(s.Submit("busy", Spec{ID: "busy", Kind: "x", Device: "d"}))
	busy, err := s.Claim("c", "busy", "w")
	must(busy, err)
	must(s.Submit("work", Spec{ID: "work", Kind: "x", Device: "d"}))
	for _, id := range []string{"one", "two"} {
		must(s.Submit(id, Spec{ID: id, Kind: "gate", Gate: true}))
		must(s.AddDependency("dep/"+id, "work", id))
	}
	if q := s.Queue(); len(q) != 1 || q[0].ID != "work" || q[0].Position != 1 || q[0].Reason != "等待问题得到回答" {
		t.Fatal("a gate takes a place in the queue", q)
	}
	if _, err := s.Claim("no", "one", "w"); !errors.Is(err, ErrNotReady) {
		t.Fatal("a gate was claimed", err)
	}
	if _, err := s.SettleGate("no2", "work", ""); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	// Answered over the limit and across a restart.
	must(s.SettleGate("a1", "one", "好"))
	s.Close()
	s = open()
	defer s.Close()
	must(s.SettleGate("a1", "one", "好")) // the same answer again
	if _, err := s.SettleGate("a1b", "one", "不"); !errors.Is(err, ErrState) {
		t.Fatal("a second answer", err)
	}
	must(s.Finish("f", "busy", busy.Active().Lease, Success, ""))
	if len(s.Ready()) != 0 {
		t.Fatal("ready with a question open")
	}
	must(s.SettleGate("a2", "two", "好"))
	if r := s.Ready(); len(r) != 1 || r[0].ID != "work" {
		t.Fatal(r)
	}
	// A question may also hold a retry.
	work, err := s.Claim("c2", "work", "w")
	must(work, err)
	must(s.Finish("f2", "work", work.Active().Lease, Transient, ""))
	must(s.Submit("three", Spec{ID: "three", Kind: "gate", Gate: true}))
	must(s.AddDependency("dep/three", "work", "three"))
	if _, err := s.AddDependency("late", "work", "busy"); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
	if running, queued := s.Load("d"); running != 0 || queued != 1 {
		t.Fatal(running, queued)
	}
	if running, queued := s.Load("other"); running+queued != 0 {
		t.Fatal(running, queued)
	}
}

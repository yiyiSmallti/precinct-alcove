package sched

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordsHoldNoCapacityAndGateDependents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.log")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := openTest(t, path, &now)
	must(t, s.Configure("limits", Limits{Global: 1}))
	submit(t, s, Spec{ID: "busy", Kind: "work"})
	start(t, s, "busy")
	submit(t, s, Spec{ID: "gate", Kind: "gate", Record: true})
	submit(t, s, Spec{ID: "node", Kind: "node", Record: true, DependsOn: []string{"gate"}})
	submit(t, s, Spec{ID: "next", Kind: "work", DependsOn: []string{"node"}})

	if q := s.Queue(); len(q) != 1 || q[0].ID != "next" || q[0].Position != 1 {
		t.Fatalf("queue = %+v, want only the real work", q)
	}
	if _, err := s.Claim("claim-gate", "gate", "w"); !errors.Is(err, ErrState) {
		t.Fatalf("claiming a record: %v", err)
	}
	if _, err := s.Settle("early", "node", "me", Success, ""); !errors.Is(err, ErrNotReady) {
		t.Fatalf("settling past an open gate: %v", err)
	}
	// The only place is taken: a record is settled all the same.
	done, err := s.Settle("answer", "gate", "me", Success, "方案 A")
	must(t, err)
	if done.State != Succeeded || done.Runs[0].Result != "方案 A" || done.Runs[0].Worker != "me" {
		t.Fatalf("settled = %+v", done)
	}
	if again, err := s.Settle("answer", "gate", "me", Success, "方案 A"); err != nil || again.State != Succeeded {
		t.Fatalf("replay = %+v, %v", again, err)
	}
	if _, err := s.Settle("answer2", "gate", "me", Success, "方案 B"); !errors.Is(err, ErrState) {
		t.Fatalf("a second answer: %v", err)
	}
	if _, err := s.Settle("work", "next", "me", Success, ""); !errors.Is(err, ErrState) {
		t.Fatalf("settling real work: %v", err)
	}
	_, err = s.Settle("node", "node", "me", Success, "")
	must(t, err)
	must(t, s.Close())

	s = openTest(t, path, &now)
	if g, _ := s.Get("gate"); g.State != Succeeded || !g.Record {
		t.Fatalf("after a restart: %+v", g)
	}
	if q := s.Queue(); len(q) != 1 || q[0].Reason != "已达到全局并发上限" {
		t.Fatalf("queue after a restart = %+v", q)
	}
}

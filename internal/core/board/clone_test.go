package board

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Readers keep a card while a bot finishes it. Run with -race as well: the
// assertions catch the shared slice even without it.
func TestCardsShareNothingWithStore(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "cards.json")}
	in := Card{ID: "c", Title: "t", State: Running, Runs: []Run{{Device: "d"}}, Answers: []Answer{{ID: "a"}},
		Deliverable: &Deliverable{Summary: "old"}, Hand: &Hand{Candidates: []Candidate{{Why: []string{"old"}}}, Executors: []HandExec{{Executor: "old"}}}}
	put, err := s.Put(in)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get("c")
	list, _ := s.List()
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 100 {
			for _, c := range []Card{in, put, got, list[0]} {
				_ = c.Runs[0].Result + c.Deliverable.Summary
			}
		}
	})
	out, err := s.Update("c", func(c *Card) error {
		c.Runs[0].Ended, c.Runs[0].Result = time.Now(), "done"
		c.Answers[0].Delivered = true
		c.Deliverable.Summary = "new"
		c.Hand.Candidates[0].Why[0] = "new"
		c.Hand.Executors[0].Executor = "new"
		return nil
	})
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []Card{in, put, got, list[0]} {
		if c.Runs[0].Result != "" || c.Answers[0].Delivered || c.Deliverable.Summary != "old" || c.Hand.Candidates[0].Why[0] != "old" || c.Hand.Executors[0].Executor != "old" {
			t.Errorf("copy %d changed: %+v", i, c)
		}
	}
	out.Runs[0].Result = "caller"
	if now, _ := s.Get("c"); now.Runs[0].Result != "done" {
		t.Fatal("caller reached into the store")
	}
}

// The fields of a card handed on in a group (For, Blocks, WaitHand, Held)
// are saved with omitempty, so an older file reads as before and a card
// without them is written as before; Held is the copy's own.
func TestHandoffFieldsJSONAndClone(t *testing.T) {
	var old Card
	if err := json.Unmarshal([]byte(`{"id":"c","title":"t","assignee":"a","home":"h","origin":"me","state":"queued","depth":1,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.For != "" || old.Blocks || old.WaitHand || old.Held != nil {
		t.Fatalf("old file gained fields: %+v", old)
	}
	b, _ := json.Marshal(old)
	for _, key := range []string{`"for"`, `"blocks"`, `"waitHand"`, `"held"`} {
		if strings.Contains(string(b), key) {
			t.Fatalf("empty handoff field written: %s", b)
		}
	}
	c := Card{For: "card-a", Blocks: true, WaitHand: true, Held: []string{"card-b"}}
	b, _ = json.Marshal(c)
	var back Card
	if json.Unmarshal(b, &back) != nil || back.For != "card-a" || !back.Blocks || !back.WaitHand || !slices.Equal(back.Held, []string{"card-b"}) {
		t.Fatalf("round trip: %s -> %+v", b, back)
	}
	// AwaitingHand is the wait on handed-on work; AwaitingCheck is the
	// checker's, and one is never the other.
	c.State = Waiting
	if !c.AwaitingHand() || c.AwaitingCheck() {
		t.Fatal("a card waiting on its hands read as a check")
	}
	c.Checker, c.Review = "index", true
	if !c.AwaitingCheck() || !c.AwaitingHand() {
		t.Fatal("both waits lost")
	}
	c.State = Running
	if c.AwaitingHand() {
		t.Fatal("a running card read as waiting")
	}
	// clone shares nothing with the store's Held.
	s := &Store{Path: t.TempDir() + "/cards.json"}
	c.State, c.ID = Waiting, "c"
	if _, err := s.Put(c); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get("c")
	got.Held[0] = "changed"
	if now, _ := s.Get("c"); now.Held[0] != "card-b" {
		t.Fatal("caller reached into the store's Held")
	}
}

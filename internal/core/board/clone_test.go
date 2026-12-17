package board

import (
	"path/filepath"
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

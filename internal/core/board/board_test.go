package board

import (
	"errors"
	"path/filepath"
	"testing"
)

// A card handed out stays as it was: neither an update nor a refused one
// reaches into it, or into the store.
func TestUpdateLeavesHandedOutCardsAlone(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "board.json")}
	old, err := s.Put(Card{ID: "a", Title: "t", State: Running, Runs: []Run{{}}, Answers: []Answer{{ID: "1"}},
		Hand: &Hand{State: HandOpen, Executors: []HandExec{{SessionID: "x"}}}})
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("refused")
	for _, want := range []error{refused, nil} {
		_, err = s.Update("a", func(c *Card) error {
			c.Runs[0].Result, c.Answers[0].Delivered = "done", true
			c.Hand.State, c.Hand.Executors[0].Tokens = HandStopping, 5
			return want
		})
		if !errors.Is(err, want) {
			t.Fatal(err)
		}
		stored, err := s.Get("a")
		if err != nil {
			t.Fatal(err)
		}
		changed := func(c Card) bool {
			return c.Runs[0].Result != "" || c.Answers[0].Delivered || c.Hand.State != HandOpen || c.Hand.Executors[0].Tokens != 0
		}
		if changed(old) || changed(stored) != (want == nil) {
			t.Fatal(old, stored)
		}
	}
}

package board

import "time"

// Retire cancels every unfinished card that home keeps for assignee, whose
// contact is being deleted, in one write. The cards are returned as they
// were, so the caller can tell the brain, or put them back.
func (s *Store) Retire(home, assignee, note string) ([]Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	var before []Card
	for _, c := range s.cards {
		// The same ID on another device is another bot: its card only waits here.
		if c.Assignee == assignee && (c.Home == home || c.Home == "") && !c.Pending && !Terminal(c.State) {
			before = append(before, *c)
		}
	}
	if len(before) == 0 {
		return nil, nil
	}
	now := time.Now().UTC()
	for _, c := range before {
		c.State, c.Question, c.Note, c.UpdatedAt = Cancelled, "", note, now
		s.cards[c.ID] = &c
	}
	if err := s.saveLocked(); err != nil {
		s.restoreLocked(before)
		return nil, err
	}
	return before, nil
}

// Restore undoes Retire.
func (s *Store) Restore(cards []Card) error {
	if len(cards) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}
	s.restoreLocked(cards)
	return s.saveLocked()
}

func (s *Store) restoreLocked(cards []Card) {
	for _, c := range cards {
		s.cards[c.ID] = &c
	}
}

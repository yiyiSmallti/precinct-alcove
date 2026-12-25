package board

import "slices"

// clone is a card that shares nothing with c. Cards leave the store's lock by
// value, and Update's callback edits runs and answers in place: a shared
// slice would be read and written at once.
func (c Card) clone() Card {
	c.Runs = slices.Clone(c.Runs)
	c.Answers = slices.Clone(c.Answers)
	c.Needs = slices.Clone(c.Needs)
	c.Checks = slices.Clone(c.Checks)
	c.Held = slices.Clone(c.Held)
	c.Due = clonePtr(c.Due)
	c.CheckAt = clonePtr(c.CheckAt)
	c.Deliverable = clonePtr(c.Deliverable)
	if c.Deliverable != nil {
		c.Deliverable.Paths = slices.Clone(c.Deliverable.Paths)
	}
	c.Project = clonePtr(c.Project)
	if c.Hand = clonePtr(c.Hand); c.Hand != nil {
		c.Hand.Executors = slices.Clone(c.Hand.Executors)
		c.Hand.Candidates = slices.Clone(c.Hand.Candidates)
		for i := range c.Hand.Candidates {
			c.Hand.Candidates[i].Why = slices.Clone(c.Hand.Candidates[i].Why)
		}
	}
	return c
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

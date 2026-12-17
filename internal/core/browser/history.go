package browser

import (
	"slices"
	"time"
)

// ClearSince removes visits including the boundary. A zero time clears all.
func (l *Library) ClearSince(since time.Time) []Entry {
	var removed []Entry
	l.History = slices.DeleteFunc(l.History, func(e Entry) bool {
		if e.At.Before(since) {
			return false
		}
		removed = append(removed, e)
		return true
	})
	return removed
}

// RestoreHistory merges a single undo into visits made since the clear.
// Keep a newer visit's title and timestamp if the URL has been reopened.
func (l *Library) RestoreHistory(removed []Entry) {
	seen := make(map[string]bool, len(l.History))
	for _, e := range l.History {
		seen[e.URL] = true
	}
	for _, e := range removed {
		if !seen[e.URL] {
			l.History = append(l.History, e)
			seen[e.URL] = true
		}
	}
	slices.SortStableFunc(l.History, func(a, b Entry) int { return b.At.Compare(a.At) })
	l.History = l.History[:min(len(l.History), 500)]
}

package shell

import (
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
)

// The browser's tools work the same in the side column, in a main tab and
// in a window of its own. What differs is where a page opens next to this
// one, and which conversation a design note is for.

// deskWebGroup is the group whose front tab shows t, or the one its window
// returns to; nil when t shows in a side column, or not at all.
func (s *Shell) deskWebGroup(v *wsView, t *browserTab) *tabs.Node {
	d := &v.desk
	if d.layout == nil {
		return nil
	}
	for _, w := range d.windows {
		if w.browser == t {
			if n := d.layout.Group(w.group); n != nil {
				return n
			}
			return d.layout.Group(d.layout.Focus)
		}
	}
	var found *tabs.Node
	d.layout.Root.Leaves(func(n *tabs.Node) {
		if d.layout.Zoom && n.ID != d.layout.Focus {
			return
		}
		if q := n.Selected(); q != nil && q.Kind == tabs.Browser && s.webTabOf(v.ws.ID, q.Resource) == t {
			found = n
		}
	})
	return found
}

// webShowing reports whether t is on screen in v.
func (s *Shell) webShowing(v *wsView, t *browserTab) bool {
	if s.views[v.ws.ID] != v {
		return false
	}
	if t.window != nil {
		return s.deskWebGroup(v, t) != nil
	}
	if s.page != pageWS+v.ws.ID {
		return false
	}
	if s.deskWebGroup(v, t) != nil {
		return true
	}
	front := s.sideOf(v).front()
	return s.sideShown(v) && front != nil && front.kind == tabBrowser && s.webTabOf(v.ws.ID, front.id) == t
}

// designInputFor is the draft a design note on t goes to. Selecting a
// browser's main tab leaves no task current; the note is for the task the
// tab was opened beside.
func (s *Shell) designInputFor(v *wsView, t *browserTab) *string {
	if v == nil {
		return nil
	}
	if n := s.deskWebGroup(v, t); n != nil {
		return s.designDraft(v, n.ContextTask())
	}
	return s.designInput(v)
}

// openWebProfile opens the page id where from is: beside it in its group of
// main tabs, or in the side column.
func (s *Shell) openWebProfile(v *wsView, from *browserTab, id string) {
	n := s.deskWebGroup(v, from)
	if n == nil {
		s.sideOpen(v, sideTab{kind: tabBrowser, id: id})
		return
	}
	d, t := &v.desk, tabs.Tab{Kind: tabs.Browser, Resource: id}
	if w := d.windows[t.Key()]; w != nil {
		w.focus()
		return
	}
	d.edit(func() { d.layout.Open(n, t) })
	if from.window != nil && s.MainWindow != nil {
		go s.MainWindow.Focus()
		s.MainWindow.Invalidate()
	}
}

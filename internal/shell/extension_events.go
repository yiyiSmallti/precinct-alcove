package shell

// Keep observations local to this window. Only event names reach the
// plugin, never workspace names, file contents or session identifiers.
//
// The first look at anything only notes it: what was there when the window
// opened, switched device or opened a saved task has not just happened.
type extensionObservations struct {
	source     string // the device whose lists these are
	ready      bool
	focus      string
	workspaces map[string]string // id → owner
	tasks      map[string]string // workspace and task → status
	font       string
}

func (s *Shell) observeExtensions(font string) {
	// Another device's lists say nothing about this one's, and the local
	// ones are nothing until they were read.
	if !s.localExtensions() || s.remote.activeID == "" && !s.ext.listed {
		return
	}
	o := &s.ext.observed
	if o.source != s.remote.activeID || !o.ready {
		*o = extensionObservations{source: s.remote.activeID, ready: true, font: font,
			workspaces: map[string]string{}, tasks: map[string]string{}}
		for _, w := range s.workspaces {
			o.workspaces[w.ID] = w.OwnerName()
		}
	}
	if font != o.font {
		o.font = font
		s.extensionEvent("editor.typography.changed")
	}
	s.observeWorkspaces(o)
	s.observeTasks(o)
}

func (s *Shell) observeWorkspaces(o *extensionObservations) {
	here := map[string]bool{}
	var created, removed []string
	for _, w := range s.workspaces {
		here[w.ID] = true
		delete(s.ext.removing, w.ID) // it stayed: the removal failed
		if _, known := o.workspaces[w.ID]; !known {
			created = append(created, w.OwnerName())
		}
		o.workspaces[w.ID] = w.OwnerName()
	}
	for id, owner := range o.workspaces {
		// One waiting on its undo, or whose removal is still going on, is
		// not gone yet.
		if here[id] || s.hiddenWS[id] || s.ext.removing[id] && s.views[id] != nil {
			continue
		}
		delete(o.workspaces, id)
		delete(s.ext.removing, id)
		removed = append(removed, owner)
	}
	if len(created) > 0 {
		s.extensionEvent("workspace.created", created...)
		s.extensionEvent("workspace.create.after", created...)
	}
	if len(removed) > 0 {
		s.extensionEvent("workspace.removed", removed...)
	}
	w := s.find(s.curWS)
	if w == nil {
		return // none chosen yet, or between two
	}
	if o.focus != "" && o.focus != w.ID {
		s.extensionEvent("workspace.changed", w.OwnerName())
	}
	o.focus = w.ID
}

func (s *Shell) observeTasks(o *extensionObservations) {
	var changed []string
	now := make(map[string]string, len(o.tasks))
	for id, v := range s.views {
		for _, t := range v.tasks {
			if t.session == nil || t.term != nil {
				continue
			}
			key, status := id+"\x00"+t.meta.ID, t.session.Status
			last, known := o.tasks[key]
			// Neither a status read back from the saved transcript nor a view
			// made anew is a change.
			if known && status != "" && last != status && (last != "" || status == "running") {
				changed = append(changed, v.ws.OwnerName())
			}
			now[key] = status
		}
	}
	o.tasks = now
	if len(changed) > 0 {
		s.extensionEvent("agent.status.changed", changed...)
	}
}

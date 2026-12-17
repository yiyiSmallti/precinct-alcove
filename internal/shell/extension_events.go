package shell

import (
	"maps"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

// Keep observations local to this window. Only event names reach the
// plugin, never workspace names, file contents or session identifiers.
type extensionObservations struct {
	focus      map[string]string
	workspaces map[string]bool
	tasks      map[*taskView]string
	font       string
	ready      bool
}

func (s *Shell) observeExtensions(active []host.Installed, font string) {
	o := &s.ext.observed
	var workspace, task, typography bool
	var focus map[string]string
	for _, r := range active {
		for _, h := range r.Contributes.Hooks {
			switch h.Event {
			case "workspace.changed":
				if focus == nil {
					focus = map[string]string{}
				}
				id := r.Name + "#" + r.SHA256
				if last, ok := o.focus[id]; !ok || last != s.curWS {
					s.runExtension(r, h.Command, h.Event)
				}
				focus[id] = s.curWS
			case "workspace.created", "workspace.removed", "workspace.create.after":
				workspace = true
			case "agent.status.changed":
				task = true
			case "editor.typography.changed":
				typography = true
			}
		}
	}
	o.focus = focus
	if typography && o.ready && o.font != font {
		s.extensionEvent("editor.typography.changed")
	}
	o.ready, o.font = typography, font
	if workspace {
		now := make(map[string]bool, len(s.workspaces))
		for _, w := range s.workspaces {
			now[w.ID] = true
		}
		if o.workspaces != nil {
			if hasNewWorkspace(now, o.workspaces) {
				s.extensionEvent("workspace.created")
				s.extensionEvent("workspace.create.after")
			}
			if hasNewWorkspace(o.workspaces, now) {
				s.extensionEvent("workspace.removed")
			}
		}
		o.workspaces = now
	} else {
		o.workspaces = nil
	}
	if !task {
		o.tasks = nil
		return
	}
	now := map[*taskView]string{}
	for _, v := range s.views {
		for _, t := range v.tasks {
			if t.session != nil && t.term == nil {
				now[t] = t.session.Status
			}
		}
	}
	if o.tasks != nil && !maps.Equal(o.tasks, now) {
		s.extensionEvent("agent.status.changed")
	}
	o.tasks = now
}

func hasNewWorkspace(after, before map[string]bool) bool {
	for id := range after {
		if !before[id] {
			return true
		}
	}
	return false
}

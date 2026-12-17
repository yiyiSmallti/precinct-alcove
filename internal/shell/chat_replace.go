package shell

import (
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// replaceTask moves what the window keeps by task id to the task a rewind
// put in old's place: its subtasks, its tabs and windows, and the draft typed
// on the board.
func (s *Shell) replaceTask(v *wsView, old, id string) {
	ws := v.ws.ID
	from, to := tasks.Ref{Workspace: ws, ID: old}, tasks.Ref{Workspace: ws, ID: id}
	for _, list := range s.index {
		for i := range list {
			if list[i].Placement.Parent == from {
				list[i].Placement.Parent = to
			}
		}
	}
	for _, o := range s.views {
		for _, t := range o.tasks {
			if t.meta.Placement.Parent == from {
				t.meta.Placement.Parent = to
			}
		}
	}
	key := "t:" + ws + "/"
	if draft := s.previewDrafts[key+old]; draft != nil {
		s.previewDrafts[key+id] = draft
		delete(s.previewDrafts, key+old)
	}
	d := &v.desk
	if d.layout == nil {
		return
	}
	d.layout.ReplaceTask(old, id)
	for k, w := range d.windows {
		if w.tab.TaskID == old && w.win != nil {
			delete(d.windows, k)
			w.tab.TaskID = id
			d.windows[w.tab.Key()] = w
		}
	}
	for k := range d.pages {
		if p := strings.SplitN(k, "\x00", 3); len(p) == 3 && p[1] == old {
			d.release(k)
		}
	}
	d.dirty = true
}

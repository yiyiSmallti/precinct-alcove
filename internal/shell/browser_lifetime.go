package shell

import "strings"

// A profile page can appear in more than one task's column. Folding a
// column or closing just one of those references must keep it alive.
func (v *wsView) usesWebTab(id string) bool {
	if v == nil {
		return false
	}
	if v.homeSide.find(id) != nil {
		return true
	}
	for _, tk := range v.tasks {
		if tk.side.find(id) != nil {
			return true
		}
	}
	return false
}

// Called under s.mu. Detach first, then destroy without waiting on the UI
// thread while holding the lock. A nil owner retires the whole workspace.
func (s *Shell) detachExtraWeb(ws string, owner *wsView) []*browserTab {
	var retired []*browserTab
	for key, tab := range s.extraWeb {
		if id, ok := strings.CutPrefix(key, ws+"|"); ok && !owner.usesWebTab(id) && !(owner != nil && s.holdsWebTab(ws, id)) {
			delete(s.extraWeb, key)
			tab.resetTools()
			retired = append(retired, tab)
		}
	}
	return retired
}

// holdWeb keeps a removed task's pages while the removal can be undone, so
// that undoing brings back the page and not an empty tab.
func (s *Shell) holdWeb(v *wsView, t *taskView) {
	if s.heldWeb == nil {
		s.heldWeb = map[*taskView]string{}
	}
	s.heldWeb[t] = v.ws.ID
}

func (s *Shell) dropHeldWeb(t *taskView) {
	delete(s.heldWeb, t)
	s.releaseStrayWeb()
}

func (s *Shell) holdsWebTab(ws, id string) bool {
	for t, in := range s.heldWeb {
		if in == ws && t.side.find(id) != nil {
			return true
		}
	}
	return false
}

func (s *Shell) releaseUnusedWeb(v *wsView) {
	for _, tab := range s.detachExtraWeb(v.ws.ID, v) {
		go tab.view.Destroy()
	}
}

func (s *Shell) detachBrowser(ws string) []*browserTab {
	retired := s.detachExtraWeb(ws, nil)
	if tab := s.browsers[ws]; tab != nil {
		delete(s.browsers, ws)
		tab.resetTools()
		retired = append(retired, tab)
	}
	return retired
}

// releaseStrayWeb retires the pages of workspaces and tasks that left with
// a device switch or a remote snapshot. The local views set aside while a
// device is shown still own theirs. Called under s.mu.
func (s *Shell) releaseStrayWeb() {
	for _, tab := range s.detachStrayWeb() {
		go tab.view.Destroy()
	}
}

func (s *Shell) detachStrayWeb() []*browserTab {
	owner := func(ws string) (*wsView, bool) {
		if v := s.views[ws]; v != nil {
			return v, true
		}
		if loc := s.remote.local; loc != nil {
			if v := loc.views[ws]; v != nil {
				return v, true
			}
			for _, w := range loc.workspaces {
				if w.ID == ws {
					return nil, true
				}
			}
		}
		return nil, s.find(ws) != nil
	}
	var retired []*browserTab
	for key := range s.extraWeb {
		ws, _, _ := strings.Cut(key, "|")
		v, _ := owner(ws)
		retired = append(retired, s.detachExtraWeb(ws, v)...)
	}
	for ws := range s.browsers {
		if _, known := owner(ws); !known {
			retired = append(retired, s.detachBrowser(ws)...)
		}
	}
	return retired
}

package shell

import (
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"

	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
)

// A profile page can appear in more than one task's column, in a main tab
// or in a window of its own. Folding a column or closing just one of those
// references must keep it alive.
func (v *wsView) usesWebTab(id string) bool {
	return v != nil && (v.sideUsesWeb(id) || v.desk.usesWeb(id))
}

func (d *workspaceDesk) usesWeb(id string) bool {
	key := tabs.Tab{Kind: tabs.Browser, Resource: id}.Key()
	if d.windows[key] != nil {
		return true
	}
	if d.layout == nil {
		return false
	}
	g, _ := d.layout.Find(key)
	return g != nil
}

func (v *wsView) sideUsesWeb(id string) bool {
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

// destroy ends a retired page, along with the window it was moved to: that
// window has nothing else to show, and could not move a dead page back.
func (t *browserTab) destroy() {
	t.downloads.close()
	t.dialog.drop()
	if t.view != nil {
		webnative.Forget(t.view)
		t.view.Destroy()
	}
	if t.window != nil {
		t.window.Destroy()
	}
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
	for key := range s.asleep {
		if id, ok := strings.CutPrefix(key, ws+"|"); ok && id != "web" && !owner.usesWebTab(id) && !(owner != nil && s.holdsWebTab(ws, id)) {
			delete(s.asleep, key)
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
		go tab.destroy()
	}
}

func (s *Shell) detachBrowser(ws string) []*browserTab {
	retired := s.detachExtraWeb(ws, nil)
	if tab := s.detachMainWeb(ws); tab != nil {
		retired = append(retired, tab)
	}
	return retired
}

func (s *Shell) detachMainWeb(ws string) *browserTab {
	delete(s.asleep, webKey(ws, "web"))
	tab := s.browsers[ws]
	if tab != nil {
		delete(s.browsers, ws)
		tab.resetTools()
	}
	return tab
}

// webOwner is the view whose tabs keep ws's pages, and whether ws is known
// at all: it may have no view yet. Called under s.mu.
func (s *Shell) webOwner(ws string) (*wsView, bool) {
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

// releaseStrayWeb retires the pages of workspaces and tasks that left with
// a device switch or a remote snapshot. The local views set aside while a
// device is shown still own theirs. Called under s.mu.
func (s *Shell) releaseStrayWeb() {
	for _, tab := range s.detachStrayWeb() {
		go tab.destroy()
	}
}

func (s *Shell) detachStrayWeb() []*browserTab {
	var retired []*browserTab
	for key := range s.extraWeb {
		ws, _, _ := strings.Cut(key, "|")
		v, _ := s.webOwner(ws)
		retired = append(retired, s.detachExtraWeb(ws, v)...)
	}
	for key := range s.asleep {
		ws, id, _ := strings.Cut(key, "|")
		v, known := s.webOwner(ws)
		if !known {
			retired = append(retired, s.detachBrowser(ws)...)
		} else if id != "web" {
			retired = append(retired, s.detachExtraWeb(ws, v)...)
		}
	}
	for ws := range s.browsers {
		if _, known := s.webOwner(ws); !known {
			retired = append(retired, s.detachBrowser(ws)...)
		}
	}
	for ws := range s.browserQueues {
		if _, known := s.webOwner(ws); !known {
			s.dropBrowserQueue(ws)
		}
	}
	return retired
}

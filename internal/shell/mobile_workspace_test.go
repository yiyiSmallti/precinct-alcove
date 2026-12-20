package shell

import "testing"

func TestAdoptPhoneWorkspace(t *testing.T) {
	s, _ := newShell(t)
	// A phone uses App.CreateWorkspace after the window has loaded.
	w, err := s.App.CreateWorkspace(t.Context(), "手机新建", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.runtimeView("phone", w.ID)
	if v == nil || v.ws.ID != w.ID || s.find(w.ID) == nil {
		t.Fatal("first event for the phone's new project was dropped")
	}
	n := len(s.workspaces)
	if s.runtimeView("second", w.ID) != v || len(s.workspaces) != n {
		t.Fatal("duplicate workspace or view")
	}
	if s.runtimeView("gone", "missing") != nil {
		t.Fatal("adopted missing workspace")
	}
}

func TestAdoptPhoneWorkspaceWhileMirroring(t *testing.T) {
	s, _ := newShell(t)
	w, err := s.App.CreateWorkspace(t.Context(), "手机新建", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remote.activeID = "other"
	s.remote.local = &localSnapshot{views: s.views, byRuntime: s.byRuntime, index: s.index, workspaces: s.workspaces}
	s.workspaces = nil
	s.withLocalState(func() {
		if v := s.runtimeView("phone", w.ID); v == nil || v.ws.ID != w.ID {
			t.Fatal("missed local event")
		}
	})
	if len(s.workspaces) != 0 || s.remote.local.views[w.ID] == nil {
		t.Fatal("workspace leaked across computers")
	}
}

package shell

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

func TestLocalAgentDirectoryLaunch(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	t.Cleanup(func() {
		s.HangUpTerminals()
		s.saves.pending.Wait()
	})

	agy, ok := agents.Get("agy")
	if !ok {
		t.Fatal("missing agy in catalog")
	}
	if _, err := s.App.SyncLocalAgentBots([]agents.Agent{agy}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := s.App.CreateWorkspace(context.Background(), "demo-repo", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if s.bots.loading || s.views[w.ID] == nil {
			return false
		}
		for _, ct := range s.bots.contacts {
			if ct.ID == "agy" {
				return true
			}
		}
		return false
	})
	tt.Frame()

	if err := tt.Click("Antigravity CLI"); err != nil {
		t.Fatalf("click local agent in sidebar: %v", err)
	}
	until(t, tt, s, func() bool { return !s.bots.loading })
	tt.Frame()

	if !tt.HasText("选择目录启动") || !tt.HasText("demo-repo") {
		t.Fatalf("expected directory picker listing demo-repo; texts: %v", tt.Texts())
	}
	if tt.HasText("模型") || tt.HasText("执行者") {
		t.Fatalf("local CLI agent page must not show LLM bot settings; texts: %v", tt.Texts())
	}

	if err := tt.Click("在 demo-repo 中启动"); err != nil {
		t.Fatalf("click workspace directory: %v", err)
	}
	tt.Frame()

	s.mu.Lock()
	page := s.page
	v := s.views[w.ID]
	var tk *taskView
	if v != nil && v.current != "" {
		tk = v.tasks[v.current]
	}
	s.mu.Unlock()

	if page != pageWS+w.ID {
		t.Fatalf("page = %q, want %q", page, pageWS+w.ID)
	}
	if tk == nil || !tk.isTerminal() || tk.meta.Terminal == nil || tk.meta.Terminal.Program != "agy" {
		t.Fatalf("expected terminal session for agy, got %#v", tk)
	}
}

func TestLocalAgentPickFolderLaunch(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	t.Cleanup(func() {
		s.HangUpTerminals()
		s.saves.pending.Wait()
	})

	agy, ok := agents.Get("agy")
	if !ok {
		t.Fatal("missing agy in catalog")
	}
	if _, err := s.App.SyncLocalAgentBots([]agents.Agent{agy}); err != nil {
		t.Fatal(err)
	}
	pickedDir := t.TempDir()
	wantDir := filepath.Clean(pickedDir)
	if resolved, rerr := filepath.EvalSymlinks(wantDir); rerr == nil {
		wantDir = filepath.Clean(resolved)
	}
	s.PickFolder = func() (string, error) { return pickedDir, nil }

	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if s.bots.loading {
			return false
		}
		for _, ct := range s.bots.contacts {
			if ct.ID == "agy" {
				return true
			}
		}
		return false
	})
	tt.Frame()

	if err := tt.Click("Antigravity CLI"); err != nil {
		t.Fatalf("click local agent in sidebar: %v", err)
	}
	until(t, tt, s, func() bool { return !s.bots.loading })
	tt.Frame()

	if err := tt.Click("选择文件夹…"); err != nil {
		t.Fatalf("click folder picker button: %v", err)
	}

	until(t, tt, s, func() bool {
		for _, w := range s.workspaces {
			wDir := filepath.Clean(w.Dir)
			if resolved, rerr := filepath.EvalSymlinks(wDir); rerr == nil {
				wDir = filepath.Clean(resolved)
			}
			if wDir == wantDir {
				v := s.views[w.ID]
				if v != nil && v.current != "" {
					tk := v.tasks[v.current]
					return tk != nil && tk.isTerminal() && tk.meta.Terminal != nil && tk.meta.Terminal.Program == "agy" && s.page == pageWS+w.ID
				}
			}
		}
		return false
	})
}

// Simulate a successful CLI lookup arriving after the window closed.
func TestLocalAgentLateLaunchAfterQuit(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	ts := &termState{gen: 1, launching: true}
	tk := &taskView{term: ts, meta: tasks.Task{ID: "late", Terminal: &tasks.Terminal{Program: "agy"}}}
	s.HangUpTerminals()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startProgram(v, tk, ts.gen, false, "")
	if ts.launching || ts.run != 0 || ts.term != nil {
		t.Fatal("started a terminal after shutdown")
	}
}

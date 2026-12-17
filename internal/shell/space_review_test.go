package shell

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func spaceReviewFixture(t *testing.T, s *Shell) (*workspace.Workspace, tasks.Task) {
	t.Helper()
	ctx := context.Background()
	dir, err := worktree.CreateProject(ctx, t.TempDir(), "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.App.CreateWorkspace(ctx, "项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := s.App.PrepareWorktree(w, "chat-parent")
	if err != nil {
		t.Fatal(err)
	}
	parent := tasks.Task{ID: wt.Name, Title: "父任务", Worktree: wt}
	if err = s.App.Tasks.Put(w.ID, parent); err != nil {
		t.Fatal(err)
	}
	s.reload()
	offSettings(s)
	return w, parent
}

func TestSpaceWorkspaceRemovalReview(t *testing.T) {
	s, tt := newShell(t)
	w, parent := spaceReviewFixture(t, s)
	if err := os.WriteFile(filepath.Join(w.Dir, ".git", "info", "exclude"), []byte(".personal\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent.Worktree.Path, ".personal")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.removeWorkspaceUndoable(s.view(w.ID))
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.space.sheet != nil && !s.space.sheet.busy })
	if !tt.HasText("含被忽略的本地文件") || !tt.HasText("保留副本和分支") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "关闭工作区管理")
	s.mu.Lock()
	if s.pendingUndo != nil || s.find(w.ID) == nil {
		s.mu.Unlock()
		t.Fatal("removed before confirmation")
	}
	s.removeWorkspaceUndoable(s.view(w.ID))
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.space.sheet != nil && !s.space.sheet.busy })
	boardClick(t, tt, "确认移除工作区")
	s.mu.Lock()
	s.commitUndo()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.views[w.ID] == nil })
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal(err)
	}
	if _, err := s.App.Workspaces.Find(w.ID); err == nil {
		t.Fatal("workspace not removed")
	}
}

func TestSpaceDiscardParentThenPlaceChild(t *testing.T) {
	s, tt := newShell(t)
	w, parent := spaceReviewFixture(t, s)
	ref := tasks.Ref{Workspace: w.ID, ID: "chat-child"}
	child := tasks.Task{ID: ref.ID, Title: "子任务", Placement: tasks.Placement{Parent: tasks.Ref{Workspace: w.ID, ID: parent.ID}}}
	if err := s.App.Tasks.Put(w.ID, child); err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	v := s.view(w.ID)
	s.forgetDiscard(v, v.tasks[parent.ID], true)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.space.sheet != nil && !s.space.sheet.busy })
	boardClick(t, tt, "确认丢弃并删除")
	until(t, tt, s, func() bool { return v.tasks[parent.ID] == nil })
	s.mu.Lock()
	s.assignSpaceStatus(ref, "in-review")
	s.mu.Unlock()
	s.saves.pending.Wait()
	got, ok := s.App.Tasks.Get(w.ID, ref.ID)
	if !ok || got.Placement.Parent.ID != "" || got.Placement.Status != "in-review" {
		t.Fatal(got)
	}
}

func TestSpaceSleepDuringTerminalLaunch(t *testing.T) {
	s, tt := newShell(t)
	w, parent := spaceReviewFixture(t, s)
	ref := tasks.Ref{Workspace: w.ID, ID: parent.ID}
	s.mu.Lock()
	tk := s.spaceTask(ref)
	tk.meta.Terminal = &tasks.Terminal{Program: "shell"}
	tk.term = &termState{launching: true}
	s.openSpace(spaceSleep, ref)
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "确认休眠")
	s.mu.Lock()
	defer s.mu.Unlock()
	if tk.meta.Placement.Sleeping || s.space.sheet == nil || s.space.sheet.msg == "" || s.space.sheet.busy {
		t.Fatal("sleep accepted during launch")
	}
}

func TestSpaceLateCloneOnlyUpdatesLocal(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openSpace(spaceClone, tasks.Ref{})
	d := s.space.sheet
	d.open = false
	s.saveLocalLocked()
	s.remote.activeID = "other"
	s.workspaces = []workspace.Workspace{{ID: "remote"}}
	s.index = map[string][]tasks.Task{"remote": {{ID: "remote-task"}}}
	s.settings.ReasoningEffort = "remote-setting"
	s.acceptSpaceProject(d, workspace.Workspace{ID: "new-local"})
	if len(s.workspaces) != 1 || s.find("remote") == nil || len(s.index["remote"]) != 1 || s.settings.ReasoningEffort != "remote-setting" {
		t.Fatal("remote view overwritten")
	}
	s.restoreLocalLocked()
	if s.find("new-local") == nil || s.curWS == "new-local" {
		t.Fatal("missing local project or stole focus")
	}
}

func TestSpaceLateSettingsReloadDoesNotRewindEffort(t *testing.T) {
	s, _ := newShell(t)
	// Deliver the reload of the first save after the second slider step.
	old := s.settingsSaved.Load()
	s.mu.Lock()
	s.settings.ReasoningEffort = "high"
	s.settingsSaved.Add(1)
	s.mu.Unlock()
	s.reloadAt(old)
	s.mu.Lock()
	defer s.mu.Unlock()
	if got := s.settings.ReasoningEffort; got != "high" {
		t.Fatalf("late reload restored %q", got)
	}
}

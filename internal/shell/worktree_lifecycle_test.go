package shell

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

func copyTestProject(t *testing.T, yaml string) (*Shell, *ui.Tester, *wsView) {
	t.Helper()
	s, tt := newShell(t)
	t.Cleanup(s.ClosePreviewServer)
	w, err := s.App.Workspaces.Create("隔离测试", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "start", "--allow-empty"}} {
		if b, err := exec.Command("git", append([]string{"-C", w.Dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "alcove.yaml"), []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspaces = append(s.workspaces, *w)
	v := s.view(w.ID)
	s.focus(w.ID)
	return s, tt, v
}

func clickCopyAction(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	tt.Frame()
	if err := tt.Click(label); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
}

func TestCopyRetryRestoredTask(t *testing.T) {
	s, tt, v := copyTestProject(t, "scripts: {setup: echo ok}\n")
	want := app.WorktreeDraft{Base: "HEAD", Branch: "feature/restore", Sparse: "one", Once: true}
	s.mu.Lock()
	v.wtOptions.draft = want
	s.send(v, nil, "首次发送")
	tk := v.tasks[v.current]
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.copyReviews) > 0 })
	clickCopyAction(t, tt, "取消")
	until(t, tt, s, func() bool { return !tk.starting })
	s.saves.pending.Wait()
	m, ok := s.App.Tasks.Get(v.ws.ID, tk.meta.ID)
	if !ok || m.PendingWorktree == nil || *m.PendingWorktree != want || m.Worktree != nil {
		t.Fatal(m)
	}
	s.mu.Lock()
	delete(v.tasks, m.ID)
	tk = s.addTask(v, m)
	s.send(v, tk, "继续")
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.copyReviews) > 0 || !tk.starting })
	clickCopyAction(t, tt, "信任并继续")
	until(t, tt, s, func() bool { return !tk.starting })
	s.saves.pending.Wait()
	got, ok := s.App.Tasks.Get(v.ws.ID, m.ID)
	if !ok || got.PendingWorktree != nil || got.Worktree == nil || got.Worktree.Branch != want.Branch {
		t.Fatal(got)
	}
}

func TestCopyStopOrRemoveDuringSetup(t *testing.T) {
	for _, action := range []string{"stop", "remove"} {
		t.Run(action, func(t *testing.T) {
			setup := "echo yes > \"$ALCOVE_ROOT_PATH/started\"; sleep 30; echo no > \"$ALCOVE_ROOT_PATH/finished\""
			if runtime.GOOS == "windows" {
				setup = "echo yes > \"%ALCOVE_ROOT_PATH%/started\" & ping -n 31 127.0.0.1 >nul & echo no > \"%ALCOVE_ROOT_PATH%/finished\""
			}
			s, tt, v := copyTestProject(t, "scripts:\n  setup: |\n    "+setup+"\n")
			s.mu.Lock()
			s.send(v, nil, "不要执行")
			tk := v.tasks[v.current]
			s.mu.Unlock()
			until(t, tt, s, func() bool { return len(s.copyReviews) > 0 })
			clickCopyAction(t, tt, "信任并继续")
			until(t, tt, s, func() bool { _, err := os.Stat(filepath.Join(v.ws.Dir, "started")); return err == nil || !tk.starting })
			s.mu.Lock()
			if !tk.starting {
				s.mu.Unlock()
				t.Fatal(tk.err)
			}
			if action == "stop" {
				s.stop(v, tk)
			} else {
				s.removeTask(v, tk)
			}
			s.mu.Unlock()
			until(t, tt, s, func() bool { return !tk.starting })
			s.mu.Lock()
			failed := tk.meta.Worktree == nil || tk.runtimeID != "" || tk.sending != "" || tk.stopping || !strings.Contains(tk.err, "已停止")
			s.mu.Unlock()
			if failed {
				t.Fatal(tk.meta, tk.err)
			}
			if _, err := os.Stat(filepath.Join(v.ws.Dir, "finished")); !os.IsNotExist(err) {
				t.Fatal("script completed")
			}
			if action == "remove" {
				until(t, tt, s, func() bool { return s.space.sheet != nil && !s.space.sheet.busy })
				clickCopyAction(t, tt, "确认移除")
				s.mu.Lock()
				s.commitUndo()
				s.mu.Unlock()
				until(t, tt, s, func() bool { return len(s.hiddenTasks) == 0 })
				if _, ok := s.App.Tasks.Get(v.ws.ID, tk.meta.ID); ok {
					t.Fatal("removed task returned")
				}
				if _, err := os.Stat(tk.meta.Worktree.Path); !os.IsNotExist(err) {
					t.Fatal("checkout remained", err)
				}
			}
		})
	}
}

func TestCopyWorkspaceRemovalCancelReview(t *testing.T) {
	s, tt, v := copyTestProject(t, "")
	info, err := s.App.PrepareDesktopWorktree(&v.ws, "chat-a", app.WorktreeDraft{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v.ws.Dir, "alcove.yaml"), []byte("scripts: {archive: echo ok}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: info.Name, Worktree: info})
	s.removeWorkspaceUndoable(v)
	if s.pendingUndo != nil || s.space.sheet == nil {
		s.mu.Unlock()
		t.Fatal("no confirmation")
	}
	s.mu.Unlock()
	s.saves.pending.Wait()
	until(t, tt, s, func() bool { return s.space.sheet != nil && !s.space.sheet.busy })
	clickCopyAction(t, tt, "关闭工作区管理")
	s.mu.Lock()
	s.removeWorkspaceUndoable(v)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.space.sheet != nil && !s.space.sheet.busy })
	clickCopyAction(t, tt, "确认移除工作区")
	s.mu.Lock()
	s.commitUndo()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.copyReviews) > 0 })
	clickCopyAction(t, tt, "取消")
	until(t, tt, s, func() bool { return s.find(v.ws.ID) != nil && strings.Contains(s.notice, "无法移除工作区") })
	if _, ok := s.App.Tasks.Get(v.ws.ID, info.Name); !ok {
		t.Fatal("task lost")
	}
	if _, err := os.Stat(info.Path); err != nil {
		t.Fatal(err)
	}
}

func TestCopyArchiveAllowsOtherSaves(t *testing.T) {
	for _, fail := range []bool{false, true} {
		var ts transcriptSaves
		entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			_ = ts.remove([]string{"a", "a-meta"}, 2, func() error {
				close(entered)
				<-release
				if fail {
					return errors.New("failed")
				}
				return nil
			})
		}()
		<-entered
		saved := make(chan struct{})
		go ts.write("b", 1, func() { close(saved) })
		select {
		case <-saved:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("unrelated writes blocked")
		}
		close(release)
		<-done
		wrote := false
		ts.write("a-meta", 1, func() { wrote = true })
		if wrote != fail {
			t.Fatal("incorrect tombstone", fail, wrote)
		}
	}
}

// Quitting stops the setup script and records the checkout before Alcove
// goes, so the task does not come back without it.
func TestCopyQuitDuringSetup(t *testing.T) {
	setup := "echo yes > \"$ALCOVE_ROOT_PATH/started\"; sleep 30; echo no > \"$ALCOVE_ROOT_PATH/finished\""
	if runtime.GOOS == "windows" {
		setup = "echo yes > \"%ALCOVE_ROOT_PATH%/started\" & ping -n 31 127.0.0.1 >nul & echo no > \"%ALCOVE_ROOT_PATH%/finished\""
	}
	s, tt, v := copyTestProject(t, "scripts:\n  setup: |\n    "+setup+"\n")
	s.mu.Lock()
	s.send(v, nil, "不要执行")
	tk := v.tasks[v.current]
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.copyReviews) > 0 })
	clickCopyAction(t, tt, "信任并继续")
	until(t, tt, s, func() bool {
		_, err := os.Stat(filepath.Join(v.ws.Dir, "started"))
		return err == nil || !tk.starting
	})
	start := time.Now()
	s.HangUpTerminals()
	if time.Since(start) > 20*time.Second {
		t.Fatal("quit waited for the script")
	}
	got, ok := s.App.Tasks.Get(v.ws.ID, tk.meta.ID)
	if !ok || got.Worktree == nil || got.PendingWorktree != nil {
		t.Fatalf("checkout not recorded: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(v.ws.Dir, "finished")); !os.IsNotExist(err) {
		t.Fatal("script completed")
	}
	until(t, tt, s, func() bool { return !tk.starting })
	s.mu.Lock()
	defer s.mu.Unlock()
	if tk.runtimeID != "" {
		t.Fatal("started an executor while quitting")
	}
}

// Cleaning from the space sheet asks about the archive script on top of it.
func TestCopySpaceCleanupAsksArchive(t *testing.T) {
	s, tt, v := copyTestProject(t, "")
	info, err := s.App.PrepareDesktopWorktree(&v.ws, "chat-a", app.WorktreeDraft{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v.ws.Dir, "alcove.yaml"), []byte("scripts: {archive: echo ok}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.App.Tasks.Put(v.ws.ID, tasks.Task{ID: info.Name, Title: "可清理", Worktree: info, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.openSpace(spaceDisk, tasks.Ref{})
	s.mu.Unlock()
	for _, answer := range []string{"取消", "信任并继续"} {
		until(t, tt, s, func() bool { return s.space.sheet != nil && !s.space.sheet.busy })
		clickCopyAction(t, tt, "选择干净且已合并")
		clickCopyAction(t, tt, "查看清理风险")
		clickCopyAction(t, tt, "确认永久清理")
		until(t, tt, s, func() bool { return len(s.copyReviews) > 0 })
		clickCopyAction(t, tt, answer)
		until(t, tt, s, func() bool { return len(s.space.cleaning) == 0 })
		if _, err := os.Stat(info.Path); (err == nil) != (answer == "取消") {
			t.Fatal(answer, err)
		}
	}
}

package shell

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func TestSpaceDragAndSleep(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.CreateWorkspace(context.Background(), "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ref := tasks.Ref{Workspace: w.ID, ID: "chat-test"}
	if err = s.App.Tasks.Put(w.ID, tasks.Task{ID: ref.ID, Title: "整理记录", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s.reload()
	offSettings(s)
	s.mu.Lock()
	s.openPersonalWorkspace(w.ID)
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "工作区管理")
	boardClick(t, tt, spaceStatus)
	src, ok := tt.Find("拖动 整理记录")
	if !ok {
		t.Fatal(tt.Texts())
	}
	dst, ok := tt.Find("调整顺序 待审核")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.Press(src.X+5, src.Y+5)
	tt.Move(src.X+20, src.Y+5)
	tt.Move(dst.X+10, dst.Y+5)
	tt.Release(dst.X+10, dst.Y+5)
	tt.Frame()
	s.saves.pending.Wait()
	if m, _ := s.App.Tasks.Get(w.ID, ref.ID); m.Placement.Status != "in-review" {
		t.Fatalf("drop failed: %+v frame %v", m, tt.Texts())
	}
	s.mu.Lock()
	s.openSpace(spaceSleep, ref)
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "确认休眠")
	until(t, tt, s, func() bool { return s.spaceTask(ref).meta.Placement.Sleeping })
	s.saves.pending.Wait()
	if m, _ := s.App.Tasks.Get(w.ID, ref.ID); !m.Placement.Sleeping {
		t.Fatal("not persisted")
	}
	boardClick(t, tt, "工作区管理")
	boardClick(t, tt, spaceStatus)
	boardClick(t, tt, "唤醒 整理记录")
	s.saves.pending.Wait()
	if m, _ := s.App.Tasks.Get(w.ID, ref.ID); m.Placement.Sleeping {
		t.Fatal("still sleeping")
	}
}

// Removing a status asks first: 取消 keeps it, 移除 takes out that one only,
// and a task given the status meanwhile keeps it.
func TestSpaceRemoveStatusAsks(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.CreateWorkspace(context.Background(), "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ref := tasks.Ref{Workspace: w.ID, ID: "chat-status"}
	if err = s.App.Tasks.Put(w.ID, tasks.Task{ID: ref.ID, Title: "整理记录", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s.reload()
	offSettings(s)
	s.mu.Lock()
	s.openSpace(spaceStatus, tasks.Ref{})
	n := len(s.space.options.Columns)
	s.mu.Unlock()
	tt.Frame()
	has := func() bool {
		for _, col := range s.space.options.Columns {
			if col.ID == "in-review" {
				return true
			}
		}
		return false
	}

	boardClick(t, tt, "移除 待审核")
	if !tt.HasText("移除这个状态？") || !has() {
		t.Fatalf("removed without asking: %v", tt.Texts())
	}
	boardClick(t, tt, "取消")
	s.mu.Lock()
	if s.ask != nil || !has() || s.space.sheet == nil {
		t.Fatal("取消 did not keep the status and the dialog")
	}
	s.mu.Unlock()

	boardClick(t, tt, "移除 待审核")
	s.mu.Lock()
	s.assignSpaceStatus(ref, "in-review")
	s.ask.run()
	kept, saving := has(), s.space.saving
	s.assignSpaceStatus(ref, "")
	s.ask = nil
	s.mu.Unlock()
	if !kept || saving {
		t.Fatal("removed a status a task uses")
	}

	tt.Frame()
	boardClick(t, tt, "移除 待审核")
	boardClick(t, tt, "移除")
	until(t, tt, s, func() bool { return !s.space.saving && !has() })
	s.mu.Lock()
	if got := len(s.space.options.Columns); got != n-1 {
		t.Fatalf("%d statuses left of %d", got, n)
	}
	s.mu.Unlock()
	s.saves.pending.Wait()
}

func TestSpaceNativeFlow(t *testing.T) {
	s, tt := newShell(t)
	p := t.TempDir()
	dir, err := worktree.CreateProject(context.Background(), p, "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.App.CreateWorkspace(context.Background(), "项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := s.App.PrepareWorktree(w, "chat-clean")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.App.Tasks.Put(w.ID, tasks.Task{ID: wt.Name, Title: "可清理", CreatedAt: time.Now(), UpdatedAt: time.Now(), Worktree: wt}); err != nil {
		t.Fatal(err)
	}
	s.reload()
	offSettings(s)
	tt.Frame()
	boardClick(t, tt, "工作区管理")
	boardClick(t, tt, spaceDisk)
	until(t, tt, s, func() bool { return s.space.sheet != nil && !s.space.sheet.busy })
	boardClick(t, tt, "选择干净且已合并")
	boardClick(t, tt, "查看清理风险")
	if _, err = os.Stat(filepath.Join(wt.Path, ".git")); err != nil {
		t.Fatal("removed before confirmation")
	}
	boardClick(t, tt, "确认永久清理")
	until(t, tt, s, func() bool { return !s.space.sheet.busy })
	if _, err = os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Fatalf("checkout remains %v", tt.Texts())
	}
	boardClick(t, tt, spaceRules)
	if !tt.HasText("保存规则") {
		t.Fatal(tt.Texts())
	}
}

func TestSpaceProjectAndRepos(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	dir := t.TempDir()
	tt.Frame()
	boardClick(t, tt, "工作区管理")
	boardClick(t, tt, spaceNew)
	s.mu.Lock()
	s.space.sheet.parent = dir
	s.space.sheet.name = "project"
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "新建项目并打开")
	until(t, tt, s, func() bool { return s.space.sheet == nil || !s.space.sheet.busy })
	s.mu.Lock()
	id := s.curWS
	s.mu.Unlock()
	w, err := s.App.Workspaces.Find(id)
	if err != nil || w.Name != "project" {
		t.Fatalf("project %v %v %v", w, err, tt.Texts())
	}
	ref := tasks.Ref{Workspace: id, ID: "chat-parent"}
	wt, err := s.App.PrepareWorktree(w, ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.App.Tasks.Put(id, tasks.Task{ID: ref.ID, Title: "父任务", Worktree: wt, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	boardClick(t, tt, "工作区管理")
	boardClick(t, tt, spaceClone)
	s.mu.Lock()
	s.space.sheet.source = w.Dir
	s.space.sheet.parent = dir
	s.space.sheet.name = "another"
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "克隆仓库并打开")
	until(t, tt, s, func() bool { return s.space.sheet == nil || !s.space.sheet.busy })
	s.mu.Lock()
	childWS := s.curWS
	s.mu.Unlock()
	child, err := s.App.AttachRepository(ref, childWS)
	if err != nil {
		t.Fatal(err)
	}
	for i, info := range []*worktree.Info{wt, child.Worktree} {
		if err = os.WriteFile(filepath.Join(info.Path, []string{"main.txt", "child.txt"}[i]), []byte("test\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.reload()
	s.mu.Lock()
	s.openSpace(spaceRepos, ref)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.space.sheet.busy })
	if !tt.HasText("main.txt") || !tt.HasText("child.txt") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "展开 child.txt")
	boardClick(t, tt, "解除关联")
	until(t, tt, s, func() bool { return !s.space.sheet.busy })
	s.saves.pending.Wait()
	if m, _ := s.App.Tasks.Get(childWS, child.ID); m.Placement.Parent.ID != "" || tt.HasText("child.txt") {
		t.Fatalf("still associated: %v", tt.Texts())
	}
	s.mu.Lock()
	s.removeTask(s.views[id], s.views[id].tasks[ref.ID])
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.space.sheet.busy })
	if !tt.HasText("确认移除") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "关闭工作区管理")
	if _, err = os.Stat(wt.Path); err != nil {
		t.Fatal("removed after cancel")
	}
}

func TestSpaceAutomaticRechecksAndCleans(t *testing.T) {
	s, tt := newShell(t)
	root, err := worktree.CreateProject(context.Background(), t.TempDir(), "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.App.CreateWorkspace(context.Background(), "自动清理", root)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-72 * time.Hour)
	for _, id := range []string{"chat-expired", "chat-pinned", "chat-visited"} {
		wt, err := s.App.PrepareWorktree(w, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{filepath.Join(wt.Path, ".git"), wt.Path} {
			if err = os.Chtimes(p, past, past); err != nil {
				t.Fatal(err)
			}
		}
		m := tasks.Task{ID: id, Title: id, Worktree: wt, CreatedAt: past, UpdatedAt: past, Pinned: id == "chat-pinned"}
		if id == "chat-visited" {
			m.Placement.Visited = time.Now()
		}
		if err = s.App.Tasks.Put(w.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	s.reload()
	offSettings(s)
	s.mu.Lock()
	s.openSpace(spaceRules, tasks.Ref{})
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "没有新增提交，且未活动天数达到")
	boardClick(t, tt, "保存规则")
	if o, e := s.App.SpaceOptions(); e != nil || o.Enabled() {
		t.Fatal("enabled before consent")
	}
	boardClick(t, tt, "确认授权自动清理")
	until(t, tt, s, func() bool { return s.space.sheet != nil && s.space.sheet.page == spaceDisk && !s.space.sheet.busy })
	boardClick(t, tt, "关闭工作区管理")
	tt.Frame()
	s.mu.Lock()
	s.scheduleSpace(time.Millisecond)
	s.mu.Unlock()
	t.Cleanup(func() { s.mu.Lock(); defer s.mu.Unlock(); s.space.timer.Stop() })
	until(t, tt, s, func() bool { return s.space.lastRun != "" })
	list, err := s.App.Tasks.List(w.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("after cleanup: %+v, %v, %s", list, err, s.space.lastRun)
	}
	if _, ok := s.App.Tasks.Get(w.ID, "chat-expired"); ok {
		t.Fatal("wrong task removed")
	}
}

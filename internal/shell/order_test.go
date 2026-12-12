package shell

// 侧栏项目下的任务按新建时间排：新的在上，任务一有输出也不跳；看板照旧按最近
// 活动排。(queue-friction-fixes 3)

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// drawnAbove reports whether the first element labelled x is drawn above y.
func drawnAbove(t *testing.T, tt *ui.Tester, x, y string) bool {
	t.Helper()
	ra, ok := tt.Find(x)
	if !ok {
		t.Fatalf("no element shows %q; texts: %v", x, tt.Texts())
	}
	rb, ok := tt.Find(y)
	if !ok {
		t.Fatalf("no element shows %q; texts: %v", y, tt.Texts())
	}
	return ra.Y < rb.Y
}

// TestSidebarKeepsItsOrder: a task that takes a turn stays in its place in
// the sidebar, and a task made after it stands above it.
func TestSidebarKeepsItsOrder(t *testing.T) {
	s, tt := newShell(t)
	v, a, b := taskDrafts(t, s, tt)
	s.mu.Lock()
	now := time.Now().UTC()
	a.meta.CreatedAt, b.meta.CreatedAt = now.Add(-2*time.Minute), now.Add(-time.Minute)
	s.mu.Unlock()
	tt.Frame()
	if !drawnAbove(t, tt, "任务 chat-b", "任务 chat-a") {
		t.Fatalf("the newer task is not above the older one; texts: %v", tt.Texts())
	}
	// The older task answers a turn: the sidebar does not move it, though the
	// board would show it first.
	r := &ev{sid: "chat-a"}
	r.status(s, "running")
	tt.Frame()
	r.status(s, "idle")
	tt.Frame()
	s.mu.Lock()
	updatedLater := a.meta.UpdatedAt.After(b.meta.UpdatedAt)
	s.mu.Unlock()
	if !updatedLater {
		t.Fatalf("the turn did not touch the task's activity time")
	}
	if !drawnAbove(t, tt, "任务 chat-b", "任务 chat-a") {
		t.Fatalf("the task that took a turn jumped up; texts: %v", tt.Texts())
	}
	// A task made now stands first.
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-c", Title: "刚开的任务", Runtime: alrt.KindIndex, CreatedAt: now, UpdatedAt: now})
	s.mu.Unlock()
	tt.Frame()
	if !drawnAbove(t, tt, "刚开的任务", "任务 chat-b") {
		t.Fatalf("the newest task is not at the top; texts: %v", tt.Texts())
	}
}

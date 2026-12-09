package shell

// 等你处理 for the panel's tasks: a task waiting to start or on a decision is
// listed and counted, tells the user once while the window is not in front
// (not again on the next push, again when it waits on something new), and
// not while it is in front or its plugin is offline.
//
// Failure modes: not counted in the sidebar; a notification on every push;
// none for a new question of the same task; one while the user looks; an
// offline plugin's buttons offered.

import (
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestWaitingPanelTasks(t *testing.T) {
	s, _ := newShell(t)
	var mu sync.Mutex
	var told []string
	s.Notify = func(plugin, title, subtitle, body string) {
		mu.Lock()
		told = append(told, subtitle+"|"+body)
		mu.Unlock()
	}
	front := false
	s.Active = func() bool { return front }
	tasks := []app.PanelTask{
		{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{ID: "t1", Title: "整理报表", State: "awaiting_start", Actions: []sidecar.PanelAction{{ID: "start", Label: "开工"}}}},
		{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{ID: "t2", Title: "迁移接口", State: "waiting", Actions: []sidecar.PanelAction{{ID: "gate-1:keep", Label: "保留"}}}},
		{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{ID: "t3", Title: "跑着的", State: "running"}},
		{Plugin: "@p/off", Offline: true, PanelTask: sidecar.PanelTask{ID: "t4", Title: "离线的", State: "waiting", Actions: []sidecar.PanelAction{{ID: "gate-1:x", Label: "x"}}}},
	}
	s.mu.Lock()
	s.panelTasks = func() []app.PanelTask { return tasks }
	s.mu.Unlock()
	count := func() []string {
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), told...)
	}

	s.PanelTasksChanged()
	if got := count(); len(got) != 2 || got[0] != "等你确认开工|整理报表" || got[1] != "等你做个决定|迁移接口" {
		t.Fatalf("first push told %q", got)
	}
	s.mu.Lock()
	n := s.waitingTotal()
	s.mu.Unlock()
	if n != 2 {
		t.Fatalf("waitingTotal %d, want the two live waiting tasks", n)
	}
	s.PanelTasksChanged()
	if got := count(); len(got) != 2 {
		t.Fatalf("the same tasks told again: %q", got)
	}
	// A new question of t2 tells again.
	tasks[1].Actions = []sidecar.PanelAction{{ID: "gate-2:a", Label: "A"}}
	s.PanelTasksChanged()
	if got := count(); len(got) != 3 || got[2] != "等你做个决定|迁移接口" {
		t.Fatalf("a new question told %q", got)
	}
	// While the window is in front, nothing pops up.
	front = true
	tasks[0].Actions = []sidecar.PanelAction{{ID: "start2", Label: "开工"}}
	s.PanelTasksChanged()
	if got := count(); len(got) != 3 {
		t.Fatalf("told while in front: %q", got)
	}
}

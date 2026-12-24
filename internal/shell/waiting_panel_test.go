package shell

// 等你处理 for the panel's tasks: a task waiting to start or on a decision is
// listed and counted, tells the user once while the window is not in front
// (not again on the next push, again when it waits on something new), and
// not while it is in front or its plugin is offline.
//
// Failure modes: not counted in the sidebar; a notification on every push;
// none for a new question of the same task; one while the user looks; an
// offline plugin's buttons offered; told again after Alcove or the plugin
// restarted; not told again when a card that was answered asks again.

import (
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestWaitingPanelTasks(t *testing.T) {
	s, _ := newShell(t)
	var mu sync.Mutex
	var told []string
	s.Notify = func(plugin, title, subtitle, body string) {
		if plugin != waitingNote {
			t.Errorf("a click would open %q, not 等你处理", plugin)
		}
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
	// The notifications arrive on goroutines of their own, in any order:
	// wait for want of them, then a moment for any extra.
	count := func(want int) []string {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			n := len(told)
			mu.Unlock()
			if n >= want {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), told...)
		sort.Strings(out)
		return out
	}

	s.notePanelTasks()
	if got := count(2); len(got) != 2 || got[0] != "等你做个决定|迁移接口" || got[1] != "等你确认开工|整理报表" {
		t.Fatalf("first push told %q", got)
	}
	s.mu.Lock()
	n := s.waitingSummary("").n
	s.mu.Unlock()
	if n != 2 {
		t.Fatalf("waitingTotal %d, want the two live waiting tasks", n)
	}
	s.notePanelTasks()
	if got := count(3); len(got) != 2 {
		t.Fatalf("the same tasks told again: %q", got)
	}
	// A new question of t2 tells again.
	tasks[1].Actions = []sidecar.PanelAction{{ID: "gate-2:a", Label: "A"}}
	s.notePanelTasks()
	if got := count(3); len(got) != 3 || got[0] != "等你做个决定|迁移接口" || got[1] != "等你做个决定|迁移接口" {
		t.Fatalf("a new question told %q", got)
	}
	// While the window is in front, nothing pops up.
	front = true
	tasks[0].Actions = []sidecar.PanelAction{{ID: "start2", Label: "开工"}}
	s.notePanelTasks()
	if got := count(4); len(got) != 3 {
		t.Fatalf("told while in front: %q", got)
	}
}

// TestWaitingPanelNotToldAgain: what was told stays told across a restart
// of Alcove (panel-seen.json) and of a plugin (its rows gone, then pushed
// again), while a row restored from before the restart shows; a card that
// was answered and asks again is told again, as is a row gone for longer
// than panelSeenGrace.
func TestWaitingPanelNotToldAgain(t *testing.T) {
	s, _ := newShell(t)
	var mu sync.Mutex
	var told []string
	s.Notify = func(plugin, title, subtitle, body string) {
		mu.Lock()
		told = append(told, body)
		mu.Unlock()
	}
	s.Active = func() bool { return false }
	plugin := app.PanelTask{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{ID: "t1", Title: "迁移接口", State: "waiting", Actions: []sidecar.PanelAction{{ID: "gate-1:keep", Label: "保留"}}}}
	card := app.PanelTask{Plugin: app.BoardPlugin, PanelTask: sidecar.PanelTask{ID: "card-1", Title: "目录结构", State: "waiting", Actions: []sidecar.PanelAction{{ID: "cancel", Label: "取消"}}}}
	var tasks []app.PanelTask
	push := func(list ...app.PanelTask) {
		s.mu.Lock()
		tasks = list
		s.panelTasks = func() []app.PanelTask { return tasks }
		s.mu.Unlock()
		s.notePanelTasks()
	}
	// The notifications go out on goroutines of their own: wait for want,
	// then a moment for any extra.
	expect := func(step string, want ...string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			n := len(told)
			mu.Unlock()
			if n >= len(want) {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		mu.Lock()
		got := append([]string(nil), told...)
		told = nil
		mu.Unlock()
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s: told %q, want %q", step, got, want)
		}
	}
	restart := func() {
		s.saves.pending.Wait()
		s.mu.Lock()
		s.panelSeen = nil
		s.mu.Unlock()
	}

	push(plugin, card)
	expect("first push", "迁移接口", "目录结构")
	// Alcove restarts: the plugin's row shows restored until it pushes again,
	// the card is the board's own.
	restart()
	restored := plugin
	restored.Restored = true
	push(restored, card)
	expect("after a restart")
	// The plugin's handshake drops its rows, then it pushes them again.
	push(card)
	push(plugin, card)
	expect("after the plugin restarted")
	// Restarted before the plugin pushed at all: its row is not in the panel.
	restart()
	push(card)
	push(plugin, card)
	expect("after a restart, the plugin late")
	// The card is answered and runs, then asks again: told again.
	running := card
	running.State = "running"
	running.Actions = nil
	push(plugin, running)
	push(plugin, card)
	expect("the card asks again", "目录结构")
	// The plugin's row gone for longer than the grace: told again.
	push(card)
	s.mu.Lock()
	for k := range s.panelSeen {
		if strings.HasPrefix(k, plugin.Plugin+"\x00") {
			s.panelSeen[k] = time.Now().Add(-panelSeenGrace - time.Minute)
		}
	}
	s.mu.Unlock()
	push(card)
	push(plugin, card)
	expect("gone past the grace", "迁移接口")
}

func TestWaitingPanelStoppedWorker(t *testing.T) {
	s, _ := newShell(t)
	task := app.PanelTask{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{
		ID: "ticket", WorkspaceID: "isolated", Title: "整理材料", State: "waiting",
		Attempts: []sidecar.PanelAttempt{{ID: "prior"}, {ID: "run", Summary: "你停下了这一轮"}},
		Actions:  []sidecar.PanelAction{{ID: "retry-id", Label: "继续", Style: "primary"}, {ID: "cancel", Label: "取消", Style: "danger"}},
	}}
	id := app.TaskSessionID(task.Plugin, "run")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.index = map[string][]tasks.Task{"isolated": {{ID: app.TaskSessionID(task.Plugin, "prior")}}, "elsewhere": {{ID: id}}}
	if s.panelWorkSession(&task) != "" {
		t.Fatal("linked to a different attempt or project")
	}
	s.index["isolated"] = append(s.index["isolated"], tasks.Task{ID: id})
	if s.panelWorkSession(&task) != id {
		t.Fatal("session missing")
	}
	tt := only(s, func(c *ui.Context, pal *palette) { s.waitingPanelRow(c, pal, &task, true) })
	tt.Frame()
	for _, label := range []string{"打开任务", "继续", "取消"} {
		if !tt.HasText(label) {
			t.Fatal(label, tt.Texts())
		}
	}
	shot(t, tt, "waiting-stopped")
	task.Attempts = append(task.Attempts, sidecar.PanelAttempt{ID: "retry", RetryOf: "run"})
	if s.panelWorkSession(&task) != id {
		t.Fatal("resumed session missing")
	}
}

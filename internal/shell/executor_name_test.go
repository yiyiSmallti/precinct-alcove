package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The built-in executor has its own name and mark, never the assistant's,
// even when the user renamed her.
func TestBuiltinExecutorName(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	s.soul.Name, s.soul.Custom = "小麦", true
	s.availRuntimes = []alrt.ProviderInfo{
		{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true},
	}
	s.mu.Unlock()

	for _, kind := range []string{"index", "", "dsh"} {
		if got := s.runtimeTitle(kind); got != "内置执行者" {
			t.Errorf("runtimeTitle(%q) = %q, want 内置执行者", kind, got)
		}
	}
	v := taskPage(t, s, t.TempDir())
	tk := s.addTask(v, tasks.Task{ID: "chat-builtin", Title: "检查构建", Runtime: "index"})
	legacy := s.addTask(v, tasks.Task{ID: "chat-old", Title: "旧任务", Runtime: "dsh"})
	if got := s.executorName(tk); got != "内置执行者" {
		t.Errorf("executorName(index) = %q", got)
	}
	if got := s.executorName(legacy); got != "内置执行者" {
		t.Errorf("executorName(dsh) = %q", got)
	}
	if got := s.taskWho(tk); got != "内置执行者" {
		t.Errorf("taskWho(index) = %q", got)
	}
	if got := s.panelExecutorLabel(alrt.KindIndex); got != "内置执行者" {
		t.Errorf("panelExecutorLabel(index) = %q", got)
	}
	if got := s.agentName(); got != "小麦" {
		t.Fatalf("assistant name changed: %q", got)
	}
}

// indexWork counts Index's own work on the built-in executor, not the user's
// own conversation; indexWaiting keeps only her share while 待处理 still
// shows the user's failed run.
func TestIndexWorkOwnership(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	own := s.addTask(v, tasks.Task{ID: "chat-own", Title: "自己的任务", Runtime: "index"})
	own.starting = true
	her := s.addTask(v, tasks.Task{ID: app.TaskSessionID(dailySource, "run"), Title: "派出的任务", Source: dailySource, Runtime: "index"})
	her.starting = true
	v.current = ""
	s.mu.Unlock()

	if w := s.indexWork(); w.running != 1 {
		t.Fatalf("indexWork running = %d, want only the dispatched task", w.running)
	}
	if s.indexMoodNow() != faceWork {
		t.Fatalf("Index mood = %v, want faceWork from her dispatched task", s.indexMoodNow())
	}

	// The user's own failed run is not Index's to claim, but stays in 待处理.
	s.mu.Lock()
	own.starting = false
	own.err = "模型服务现在很忙，这一轮没跑完"
	s.faces.indexMoodOK = false
	s.mu.Unlock()
	if got := s.indexWaiting().n; got != 0 {
		t.Fatalf("indexWaiting = %d, want 0 for the user's own failed task", got)
	}
	if got := s.waitingSummary("").n; got != 1 {
		t.Fatalf("待处理 = %d, want the user's failed task still listed", got)
	}
	if got := s.indexMoodNow(); got != faceWork {
		t.Fatalf("Index mood = %v, want still faceWork while her task runs", got)
	}

	// Her dispatched task failing is hers, and counted.
	s.mu.Lock()
	her.starting = false
	her.err = "模型服务现在很忙，这一轮没跑完"
	s.faces.indexMoodOK = false
	s.mu.Unlock()
	if got := s.indexWaiting().n; got != 1 {
		t.Fatalf("indexWaiting = %d, want her failed task", got)
	}
	if got := s.waitingSummary("").n; got != 2 {
		t.Fatalf("待处理 = %d, want both failed tasks", got)
	}
	if got := s.indexMoodNow(); got != faceWait {
		t.Fatalf("Index mood = %v, want faceWait for her failed task", got)
	}
}

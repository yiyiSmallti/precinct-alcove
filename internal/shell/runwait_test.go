package shell

// 运行时要因新设置重启、但旧任务还占着时，新消息排队等它，不再直接失败：
// 任务显示「等待运行时」，界面写「等当前任务结束后开始」并列出占着的任务，
// 也可以「现在重启」（先确认，会中断占着的任务）。(queue-friction-fixes 5)

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// fakeBusy stands in for the runtime a prompt waits for.
type fakeBusy struct {
	exited chan struct{}
	stop   atomic.Bool
	on     []string
}

func (f *fakeBusy) Exited() <-chan struct{}  { return f.exited }
func (f *fakeBusy) Running() []string        { return f.on }
func (f *fakeBusy) Stop(time.Duration) error { f.stop.Store(true); close(f.exited); return nil }

// TestWaitsForBusyRuntime: a message that needs the runtime restarted waits
// for it, says so, names the task in the way, and lets the user restart now.
func TestWaitsForBusyRuntime(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v, _ := steerTask(t, s, tt, "chat-a")
	s.mu.Lock()
	busy := &fakeBusy{exited: make(chan struct{}), on: []string{"chat-a"}}
	s.mu.Unlock()

	// B is the task whose message waits: nothing has run on it yet.
	s.mu.Lock()
	b := s.addTask(v, tasks.Task{ID: "chat-b", Title: "装好插件再跑", Runtime: alrt.KindIndex})
	s.openTask(v, "chat-b")
	s.mu.Unlock()
	tt.Frame()
	if !s.App.WaitForRuntime(v.ws.ID, "chat-b", "把插件包装好再跑", string(alrt.KindIndex), 0, busy) {
		t.Fatal("the message did not wait for the runtime")
	}
	tt.Frame()
	for _, want := range []string{"等当前任务结束后开始", "现在重启"} {
		if !tt.HasText(want) {
			t.Fatalf("the window does not say %q; texts: %v", want, tt.Texts())
		}
	}
	s.mu.Lock()
	st, ok := s.statusOf(v, b)
	s.mu.Unlock()
	if !ok || st.word != wordWaitRuntime {
		t.Fatalf("status %q (ok %v), want %q", st.word, ok, wordWaitRuntime)
	}
	// 现在重启 asks first: it interrupts the tasks that hold the runtime.
	if err := tt.Click("现在重启"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("会中断正在跑的任务") {
		t.Fatalf("现在重启 does not say what it costs; texts: %v", tt.Texts())
	}
	if busy.stop.Load() {
		t.Fatal("现在重启 stopped the runtime before the user said yes")
	}
	if err := tt.Click("现在重启"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !busy.stop.Load() {
		if time.Now().After(deadline) {
			t.Fatal("现在重启 did not stop the runtime")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The runtime is gone: nothing waits for it any more.
	deadline = time.Now().Add(10 * time.Second)
	for len(s.App.RuntimeWaits()) > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting on a runtime that went: %v", s.App.RuntimeWaits())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

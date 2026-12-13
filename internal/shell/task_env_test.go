package shell

// 停止、出错、执行环境不在了分开说 (queue-r5-states 1)：用户自己停下的任务
// 只说「你停下了这一轮」和一个「继续」，不同时再挂一条「执行环境不在了」的
// 横幅；执行环境真不在了，就说一句人话、给一个主按钮，输入框真的禁用，
// 占位文字不重复横幅。

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// TestStoppedByUser: only the user's own stop reads as one; the other
// aborts say who or what stopped the turn.
func TestStoppedByUser(t *testing.T) {
	for _, c := range []struct {
		name string
		e    *events.Entry
		want bool
	}{
		{"user stop", &events.Entry{Kind: events.Notice, Text: "你停下了这一轮"}, true},
		{"user stop with why", &events.Entry{Kind: events.Notice, Text: "你停下了这一轮（切到终端）"}, true},
		{"parent stop", &events.Entry{Kind: events.Notice, Text: "上级任务停下了这一轮"}, false},
		{"error", &events.Entry{Kind: events.Notice, Text: "连接中断了（529 overloaded）"}, false},
		{"user message", &events.Entry{Kind: events.User, Text: "你停下了这一轮"}, false},
		{"nothing", nil, false},
	} {
		if got := stoppedByUser(c.e); got != c.want {
			t.Errorf("%s: stoppedByUser = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestTaskEnvSpeaksOnce: a task whose executor is gone names it once, and a
// turn the user stopped says only that, with the way on.
func TestTaskEnvSpeaksOnce(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	// Two legacy tasks: one the user stopped, one that just ended.
	stopped := &ev{sid: "chat-stop"}
	stopped.user(s, "把 9 月的发票按部门汇总")
	stopped.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "aborted", "reason": map[string]string{"kind": "user"}}})
	quiet := &ev{sid: "chat-quiet"}
	quiet.user(s, "整理一下 notes/")
	s.mu.Lock()
	for _, sid := range []string{"chat-stop", "chat-quiet"} {
		if tk := v.tasks[sid]; tk != nil {
			tk.meta.Runtime = "dsh"
		}
	}
	s.openTask(v, "chat-stop")
	stopTk := v.tasks["chat-stop"]
	quietTk := v.tasks["chat-quiet"]
	s.mu.Unlock()
	tt.Frame()

	// The user's own stop: that, and 继续.
	if !tt.HasText("你停下了这一轮") {
		t.Fatalf("the stop is not said; texts: %v", tt.Texts())
	}
	if !tt.HasText("继续") {
		t.Fatalf("the stop has no way on; texts: %v", tt.Texts())
	}
	if tt.HasText("运行环境已经不在了") {
		t.Fatalf("the stop and the missing executor are said at once; texts: %v", tt.Texts())
	}
	if s.envBlocks(stopTk) {
		t.Fatal("a task the user stopped is treated as one whose executor stops it")
	}

	// One that ended with nothing to say: the executor is what stops it, in
	// one sentence, with one button, and an input that takes nothing.
	s.mu.Lock()
	s.openTask(v, "chat-quiet")
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("Index 运行环境已经不在了") {
		t.Fatalf("the missing executor is not said; texts: %v", tt.Texts())
	}
	if !tt.HasText("重新安装 Index 运行环境") {
		t.Fatalf("the missing executor has no way out; texts: %v", tt.Texts())
	}
	if tt.HasText("运行时就绪后可继续原任务") || tt.HasText("旧版运行时") {
		t.Fatalf("the box repeats the notice or names an internal runtime; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	blocked := s.envBlocks(quietTk)
	s.mu.Unlock()
	if !blocked {
		t.Fatal("a task whose executor is gone does not say so")
	}
	if err := tt.Click("消息"); err != nil {
		t.Fatalf("no box to be disabled: %v", err)
	}
	tt.Type("这个字不该进得去")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	entered := quietTk.input
	s.mu.Unlock()
	if entered != "" {
		t.Fatalf("the disabled box took input: %q", entered)
	}
}

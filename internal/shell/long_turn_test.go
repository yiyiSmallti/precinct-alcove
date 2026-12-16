package shell

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestLongTurnResume(t *testing.T) {
	for _, kind := range []string{"codex", "codex-native", "claude-code", "claude-code-native", "pi", "index", "dsh"} {
		t.Run(kind, func(t *testing.T) {
			s, _ := newShell(t)
			v := openWorkspace(s, "rt1")
			const sid = "chat-long"
			s.mu.Lock()
			tk := s.addTask(v, tasks.Task{ID: sid, Runtime: kind})
			tk.session.Restore(events.Snapshot{Seq: 400, Entries: []events.Entry{{Kind: events.Assistant, Text: "之前的结果"}}})
			tk.runtimeID = "rt1" // sendLocalWithMode binds the process before prompting.
			s.mu.Unlock()
			r := &ev{sid: sid}
			r.status(s, "running")
			r.user(s, "继续上次的任务")
			r.say(s, 1, 1, "新结果")
			r.seq = 1
			r.say(s, 1, 1, "重复的回复")
			r.emit(s, "turn/end", map[string]any{"reason": map[string]string{"kind": "error", "message": "timeout"}})
			r.status(s, "idle")
			s.saves.pending.Wait()
			var snap events.Snapshot
			if err := s.App.Tasks.LoadTranscript("w1", sid, &snap); err != nil {
				t.Fatal(err)
			}
			if kind == "index" || kind == "dsh" {
				if len(snap.Entries) != 1 || snap.Seq != 400 {
					t.Fatalf("replayed persisted events: %+v", snap)
				}
				return
			}
			es := snap.Entries
			if len(es) != 4 || es[0].Text != "之前的结果" || es[1].Kind != events.User || es[2].Text != "新结果" || es[3].Kind != events.Notice || !es[3].IsError {
				t.Fatalf("lost or duplicated resumed turn: %+v", snap)
			}
		})
	}
}

func TestLongTurnQuietProgress(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	now := time.Now()
	s.mu.Lock()
	s.clock = func() time.Time { return now }
	s.mu.Unlock()
	r := &ev{sid: "chat-silent"}
	r.status(s, "running")
	r.user(s, "检查项目")
	r.say(s, 1, 1, "正在检查")
	s.mu.Lock()
	s.openTask(v, r.sid)
	now = now.Add(12 * time.Minute)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("已运行 12 分钟 · 过去 12 分钟没有新输出") {
		t.Fatalf("quiet task looks finished: %v", tt.Texts())
	}
	r.tool(s, "c1", "bash", "{}", "ok", true)
	tt.Frame()
	if tt.HasText("没有新输出") || !v.tasks[r.sid].session.Running() {
		t.Fatalf("task did not resume normally: %v", tt.Texts())
	}
	r.say(s, 1, 2, "检查完成")
	r.emit(s, "turn/end", map[string]any{"reason": map[string]string{"kind": "completed"}})
	// Exiting after turn/end but before idle must not synthesize an error.
	s.OnExit(alrt.Key{}, "rt1", nil)
	tt.Frame()
	if !tt.HasText("检查完成") || endedShort(v.tasks[r.sid].session) != nil {
		t.Fatalf("completed task marked interrupted: %v", tt.Texts())
	}
}

func TestLongTurnProcessExit(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-interrupted"}
	r.status(s, "running")
	r.user(s, "检查项目")
	r.tool(s, "c1", "bash", "{}", "", false)
	r.emit(s, "assistant/live-chunk", json.RawMessage(`{"turn":1,"step":1,"chunk":{"type":"text-delta","text":"已完成第一步"}}`))
	s.OnExit(alrt.Key{Kind: "index"}, "rt1", nil)
	s.saves.pending.Wait()
	var snap events.Snapshot
	if err := s.App.Tasks.LoadTranscript("w1", r.sid, &snap); err != nil {
		t.Fatal(err)
	}
	es := snap.Entries
	if len(es) != 4 || !es[1].Done || !es[1].IsError || es[2].Text != "已完成第一步" || es[3].Kind != events.Notice || !strings.Contains(es[3].Text, "退出") {
		t.Fatalf("unexpected transcript after exit: %+v", snap)
	}
	if tk := v.tasks[r.sid]; tk.session.Running() || len(tk.stepAt) != 0 || !tk.turnAt.IsZero() {
		t.Fatal("exited process still shown as active")
	}
}

func TestLongTurnExitDetails(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-signal"}
	r.status(s, "running")
	r.user(s, "检查项目")
	s.mu.Lock()
	s.openTask(v, r.sid)
	s.mu.Unlock()
	s.OnExit(alrt.Key{Kind: "index"}, "rt1", errors.New("signal: killed"))
	tt.Frame()
	if !tt.HasText("运行时提前退出") || !tt.HasText("重试") || tt.HasText(wordIdle) {
		t.Fatalf("interruption not reported: %v", tt.Texts())
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("signal: killed") {
		t.Fatalf("missing process exit cause: %v", tt.Texts())
	}
}

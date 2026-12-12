package shell

// 什么都没做的回合不算「已完成」：状态是「停下了 · 没有动手」并给「继续」，
// 回合的一行摘要小字写实际答话的模型，和芯片选的不一致时标出来。
// (queue-friction-fixes 4)

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestDidNothingShapes: the shapes of a turn, and which of them moved nothing.
func TestDidNothingShapes(t *testing.T) {
	const long = "连接池省下的是每次请求重新握手的时间。一个请求跑 5 毫秒的查询，却要付 50 毫秒去拿连接，这笔账不划算。" +
		"池子在启动时开一批连接，请求借用一条、用完还回去，下一个请求接着用。流量高峰时它也有用：池满了请求排队等，而不是把数据库的连接数打满。"
	for _, c := range []struct {
		name  string
		shape turnShape
		want  bool
	}{
		{"说了句接着干就结束", turnShape{Asked: true, Reply: "好的，接着干"}, true},
		{"一个字没说", turnShape{Asked: true}, true},
		{"只复述计划", turnShape{Asked: true, Reply: "我先读一遍 queue-friction-fixes.md，看明白这七条要什么。接下来我会逐条先写测试再改代码。"}, true},
		{"动手了", turnShape{Asked: true, Calls: 1, Reply: "改好了"}, false},
		{"没发的不是要求", turnShape{Asked: false, Reply: "好的"}, false},
		{"反问用户不是卡住", turnShape{Asked: true, Reply: "你好！有什么我可以帮你的吗？"}, false},
		{"长回答是答话", turnShape{Asked: true, Reply: long}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.shape.didNothing(); got != c.want {
				t.Fatalf("didNothing %v, want %v", got, c.want)
			}
		})
	}
	for _, msg := range []string{"你好", "你好！", "Hi", "hello!", "谢谢", "ok", "在吗？"} {
		if isRequest(msg) {
			t.Fatalf("isRequest(%q) = true, want false", msg)
		}
	}
	if !isRequest("把这个函数重构一下") {
		t.Fatal("expected work request to be recognized by isRequest")
	}
}

// TestTurnThatDidNothingStops: a turn that answered 「接着干」 without calling a
// tool leaves the task stuck in 「没有动手」, with 继续 to send it on.
func TestTurnThatDidNothingStops(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-worker"}
	r.user(s, "把 dogfood 里 7 个用着不顺的问题修完")
	tt.Frame()
	s.mu.Lock()
	v.tasks["chat-worker"].meta.Runtime = alrt.KindIndex
	s.openTask(v, "chat-worker")
	s.mu.Unlock()
	tt.Frame()
	r.status(s, "running")
	r.say(s, 1, 1, "好的，接着干")
	r.status(s, "idle")
	tt.Frame()
	s.mu.Lock()
	st, ok := s.statusOf(v, v.tasks["chat-worker"])
	s.mu.Unlock()
	if !ok || st.word != wordIdle {
		t.Fatalf("status %q (ok %v), want %q", st.word, ok, wordIdle)
	}
	if !tt.HasText(wordIdle) {
		t.Fatalf("the window does not say %q; texts: %v", wordIdle, tt.Texts())
	}
	if !tt.HasText("继续") {
		t.Fatalf("no 继续 button; texts: %v", tt.Texts())
	}
	// A turn that did work is 已完成 as before.
	r2 := &ev{sid: "chat-worker", seq: r.seq}
	r2.status(s, "running")
	r2.tool(s, "call-1", "bash", `{"command":"ls"}`, "a.txt", true)
	r2.say(s, 2, 1, "改好了")
	r2.status(s, "idle")
	tt.Frame()
	s.mu.Lock()
	st, ok = s.statusOf(v, v.tasks["chat-worker"])
	s.mu.Unlock()
	if !ok || st.word != wordDone {
		t.Fatalf("a turn that ran a tool is %q, want %q", st.word, wordDone)
	}
}

// TestTurnShowsTheModelThatAnswered: the turn's line names the model the
// reply came from, and marks it when the chip asked for another one.
func TestTurnShowsTheModelThatAnswered(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	s.mu.Lock()
	s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-flash"}}
	s.mu.Unlock()
	r := &ev{sid: "chat-model"}
	r.user(s, "改一下 README")
	tt.Frame()
	s.mu.Lock()
	v.tasks["chat-model"].meta.Runtime = alrt.KindIndex
	s.openTask(v, "chat-model")
	s.mu.Unlock()
	tt.Frame()
	r.status(s, "running")
	r.tool(s, "call-1", "bash", `{"command":"ls"}`, "README.md", true)
	r.emit(s, "assistant/message", map[string]any{
		"turn": 1, "step": 2, "model": "opencode-zen-free/muse-ember-1.1-free",
		"message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": "改好了"}}},
	})
	r.status(s, "idle")
	tt.Frame()
	if !tt.HasText("muse-ember-1.1-free") {
		t.Fatalf("the turn's line does not name the model that answered; texts: %v", tt.Texts())
	}
	if !tt.HasText("实际") {
		t.Fatalf("the answer's model is not marked against the chip's; texts: %v", tt.Texts())
	}
}

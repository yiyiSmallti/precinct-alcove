package shell

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestReasoningStreamKeepsItsHeight feeds a long reasoning in a line at a
// time, as a model writes one, and checks the conversation stays one line
// while it comes: the line of what is going on keeps its height and its
// place, and the thinking itself is not on screen, neither as it streams
// nor once the reply landed, until its line is opened. (The live window the
// thinking used to fill is gone with the folding: one line says it now.)
func TestReasoningStreamKeepsItsHeight(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 900)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-think"}
	r.status(s, "running")
	r.user(s, "看看 CI 为什么一直是红的")
	s.mu.Lock()
	s.page, v.current = pageWS+v.ws.ID, "chat-think"
	s.mu.Unlock()
	live := func(data map[string]any) {
		data["sessionId"] = "chat-think"
		b, _ := json.Marshal(data)
		s.OnEvent("rt1", alrt.Event{Method: "session.live", Params: b})
	}
	think := func(text string) {
		live(map[string]any{"kind": "chunk", "turn": 1, "step": 1, "attempt": "a1",
			"chunk": map[string]any{"type": "reasoning-delta", "index": 0, "text": text}})
	}
	// A reasoning as DeepSeek writes one: many lines, each long enough to
	// wrap, so that showing it would change the conversation's height.
	line := func(i int) string {
		return fmt.Sprintf("第 %d 步：先看这条失败是不是偶发的，再看它和上一次的改动有没有关系，最后把这几个测试跑一遍确认。\n", i)
	}
	// The reply's head row: 正在思考 until the thinking comes, then 思考 N
	// 秒 in its place.
	window := func() (h, y float32) {
		t.Helper()
		for _, x := range tt.Texts() {
			if strings.HasPrefix(x, "思考") || x == wordThinking {
				r, _ := tt.Find(x)
				return r.H, r.Y
			}
		}
		t.Fatalf("no line of what is going on; texts: %v", tt.Texts())
		return 0, 0
	}
	think(line(1))
	tt.Frame()
	high, top := window()
	if high > 25 {
		t.Fatalf("the line of what is going on is %v high, want one line", high)
	}
	if tt.HasText("第 1 步：先看") {
		t.Fatalf("the thinking is on screen while it comes; texts: %v", tt.Texts())
	}
	for i := 2; i <= 20; i++ {
		think(line(i))
		tt.Frame()
		if h, y := window(); h != high || y != top {
			t.Fatalf("after %d lines the line is %v high at %v, was %v high at %v", i, h, y, high, top)
		}
	}
	if tt.HasText("第 1 步：先看") {
		t.Fatalf("the thinking is on screen as it comes; texts: %v", tt.Texts())
	}
	// The model is done thinking: the reply lands where the line of what is
	// going on was, and the thinking is one folded line that opens to its
	// text, so the reply does not jump up in a wall of raw thinking.
	text := ""
	for i := 1; i <= 20; i++ {
		text += line(i)
	}
	r.emit(s, "assistant/message", map[string]any{"turn": 1, "step": 1, "message": map[string]any{"role": "assistant", "content": []map[string]string{
		{"type": "reasoning", "text": text},
		{"type": "text", "text": "是偶发失败。"},
	}}})
	r.status(s, "idle")
	tt.Frame()
	if tt.HasText(wordThinking) {
		t.Fatalf("the line of what is going on outlived the turn; texts: %v", tt.Texts())
	}
	if !tt.HasText("是偶发失败。") {
		t.Fatalf("the reply is not there; texts: %v", tt.Texts())
	}
	if tt.HasText("第 1 步：先看") {
		t.Fatalf("the thinking shows without opening its line; texts: %v", tt.Texts())
	}
	clickLine(t, tt, "思考")
	tt.Frame()
	if !tt.HasText("第 1 步：先看这条失败") {
		t.Fatalf("the opened line does not show the thinking; texts: %v", tt.Texts())
	}
}

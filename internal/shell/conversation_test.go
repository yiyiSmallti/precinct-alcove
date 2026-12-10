package shell

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestReasoningStreamKeepsItsHeight feeds a long reasoning in a line at a
// time, as a model writes one, and checks the block under 思考中 keeps its
// height and its place as the text comes: the newest of it shows at the
// bottom of a window of a fixed height, the rest is cut, and what follows
// the window does not move from frame to frame. The window then closes
// over a moment once the reasoning is done, rather than in one frame.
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
	// wrap, so that cutting it by lines would change the block's height.
	line := func(i int) string {
		return fmt.Sprintf("第 %d 步：先看这条失败是不是偶发的，再看它和上一次的改动有没有关系，最后把这几个测试跑一遍确认。\n", i)
	}
	window := func() (h, y float32) {
		t.Helper()
		r, ok := tt.Find("思考的内容")
		if !ok {
			t.Fatalf("no reasoning window; texts: %v", tt.Texts())
		}
		return r.H, r.Y
	}
	think(line(1))
	tt.Frame()
	high, top := window()
	if math.Abs(float64(high-thinkH)) > 1 {
		t.Fatalf("the window is %v high, want %v", high, thinkH)
	}
	for i := 2; i <= 20; i++ {
		think(line(i))
		tt.Frame()
		if h, y := window(); h != high || y != top {
			t.Fatalf("after %d lines the window is %v high at %v, was %v high at %v", i, h, y, high, top)
		}
	}
	// The model is done thinking: the window closes over a moment, so the
	// reply does not jump up in the frame the text stops.
	text := ""
	for i := 1; i <= 20; i++ {
		text += line(i)
	}
	r.emit(s, "assistant/message", map[string]any{"turn": 1, "step": 1, "message": map[string]any{"role": "assistant", "content": []map[string]string{
		{"type": "reasoning", "text": text},
		{"type": "text", "text": "是偶发失败。"},
	}}})
	tt.Frame()
	if h, _ := window(); h <= 0 {
		t.Errorf("the window went in one frame, %v high", h)
	}
	tt.Advance(2 * time.Second)
	tt.Frame()
	if h, _ := window(); h > 0.5 {
		t.Errorf("the window is still open after the reasoning ended: %v high", h)
	}
}

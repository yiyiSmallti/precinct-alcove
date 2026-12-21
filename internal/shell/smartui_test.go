package shell

import (
	"encoding/json"
	"testing"
	"time"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestSmartUIRendersInteractiveCalculatorAndActions(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 900)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-smartui"}
	r.user(s, "帮我算一下团队聚餐 AA 费用")
	s.mu.Lock()
	s.page, v.current = pageWS+v.ws.ID, "chat-smartui"
	s.mu.Unlock()

	reply := "这里是一个可以直接调节人数的 AA 费用计算器：\n\n```smartui\n" + `{
		"title": "聚餐 AA 计算器",
		"subtitle": "拖动或点按即可实时重算",
		"state": {"total": 600, "people": 4},
		"computed": {"each": "total / people"},
		"children": [
			{"type": "metrics", "items": [
				{"label": "总金额", "expr": "total", "format": "currency:¥"},
				{"label": "人均应付", "expr": "each", "format": "currency:¥", "tone": "done"}
			]},
			{"type": "row", "children": [
				{"type": "button", "label": "改为 6 人", "style": "primary", "set": {"people": 6}},
				{"type": "button", "label": "重置默认", "reset": true}
			]}
		]
	}` + "\n```"

	r.emit(s, "assistant/message", map[string]any{
		"turn": 1, "step": 1,
		"message": map[string]any{
			"role":    "assistant",
			"content": []map[string]string{{"type": "text", "text": reply}},
		},
	})
	r.status(s, "idle")
	tt.Frame()

	if !tt.HasText("聚餐 AA 计算器") {
		t.Fatalf("smartui title not rendered; texts: %v", tt.Texts())
	}
	if !tt.HasText("¥150.00") {
		t.Fatalf("initial computed metric ¥150.00 not rendered; texts: %v", tt.Texts())
	}

	// Click local state mutation button ->人均 should update live from ¥150.00 to ¥100.00.
	clickLine(t, tt, "改为 6 人")
	tt.Frame()
	if !tt.HasText("¥100.00") {
		t.Fatalf("after clicking '改为 6 人', expected ¥100.00; texts: %v", tt.Texts())
	}

	// Toggle source view and back.
	clickLine(t, tt, "源码")
	tt.Frame()
	if !tt.HasText("界面") {
		t.Fatalf("expected toggle button to switch to '界面'; texts: %v", tt.Texts())
	}
	clickLine(t, tt, "界面")
	tt.Frame()
	if !tt.HasText("¥100.00") {
		t.Fatalf("state should survive source/ui toggle; texts: %v", tt.Texts())
	}

	// Reset button restores default ¥150.00.
	clickLine(t, tt, "重置默认")
	tt.Frame()
	if !tt.HasText("¥150.00") {
		t.Fatalf("after reset expected ¥150.00; texts: %v", tt.Texts())
	}
}

func TestSmartUIStreamingProgressiveAndPreservesState(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 900)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-stream-ui"}
	r.status(s, "running")
	r.user(s, "做个方案对比")
	s.mu.Lock()
	s.page, v.current = pageWS+v.ws.ID, "chat-stream-ui"
	s.mu.Unlock()

	emitDelta := func(text string) {
		b, _ := json.Marshal(map[string]any{
			"sessionId": "chat-stream-ui",
			"kind":      "chunk",
			"turn":      1,
			"step":      1,
			"attempt":   "a1",
			"chunk":     map[string]any{"type": "text-delta", "index": 0, "text": text},
		})
		s.OnEvent("rt1", alrt.Event{Method: "session.live", Params: b})
	}

	// Stream partial Smart UI block (no closing fence yet).
	part1 := "对比结果：\n\n```smartui\n" +
		`{"title":"方案对比","state":{"plan":"A"},"children":[{"type":"text","text":"当前选择：{{ plan }}"},{"type":"button","label":"切到方案 B","set":{"plan":"B"}}`
	emitDelta(part1)
	tt.Frame()
	tt.Advance(time.Second)

	if !tt.HasText("方案对比") || !tt.HasText("生成中") || !tt.HasText("当前选择：A") {
		t.Fatalf("expected partial smartui to render progressively while streaming; texts: %v", tt.Texts())
	}

	// User interacts while stream is still open!
	clickLine(t, tt, "切到方案 B")
	tt.Frame()
	if !tt.HasText("当前选择：B") {
		t.Fatalf("expected mid-stream interaction to update to B; texts: %v", tt.Texts())
	}

	// Stream finishes with an additional component and closing fence.
	part2 := `,{"type":"callout","title":"结论","text":"已选 {{ plan }}"}]}` + "\n```"
	emitDelta(part2)
	tt.Frame()
	tt.Advance(time.Second)

	// Local state "B" must be preserved!
	if !tt.HasText("已选 B") {
		t.Fatalf("expected local state B to be preserved after more streaming chunks; texts: %v", tt.Texts())
	}
}

func TestSmartUIChartShorthandAndInvalidFallback(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 900)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-chart"}
	r.user(s, "画个趋势图")
	s.mu.Lock()
	s.page, v.current = pageWS+v.ws.ID, "chat-chart"
	s.mu.Unlock()

	reply := "季度数据：\n\n```chart\n" +
		`{"type":"bar","title":"季度营收","unit":"万","labels":["Q1","Q2","Q3"],"series":[{"name":"收入","values":[120,185,240]}]}` +
		"\n```\n\n普通代码：\n\n```ui\nnot valid json at all\n```"

	r.emit(s, "assistant/message", map[string]any{
		"turn": 1, "step": 1,
		"message": map[string]any{
			"role":    "assistant",
			"content": []map[string]string{{"type": "text", "text": reply}},
		},
	})
	r.status(s, "idle")
	tt.Frame()

	if !tt.HasText("季度营收") {
		t.Fatalf("chart shorthand title not rendered; texts: %v", tt.Texts())
	}
	if !tt.HasText("not valid json at all") {
		t.Fatalf("invalid ui block should fall back to standard code block; texts: %v", tt.Texts())
	}
}

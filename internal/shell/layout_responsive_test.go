package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestTerminalLayoutFullscreenAndNarrowResponsive(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	tk := &taskView{
		meta: tasks.Task{
			ID:        "term-codex-1",
			Title:     "你好",
			CreatedAt: time.Now().Add(-19 * time.Hour),
			Terminal: &tasks.Terminal{
				Program:      termsess.Codex,
				Exited:       true,
				AgentSession: "sess-1",
			},
		},
		session: events.NewSession("term-codex-1"),
		term:    &termState{dir: v.ws.Dir},
	}
	tk.session.Entries = []*events.Entry{
		{Key: "u1", Kind: events.User, Text: "你好"},
		{Key: "a1", Kind: events.Assistant, Text: "你好！有什么我可以帮你处理？"},
	}
	v.tasks[tk.meta.ID] = tk
	v.current = tk.meta.ID
	s.mu.Unlock()

	// Fullscreen: overview docked on the right; composer must be centered
	// symmetrically in the body area between the sheet's left edge and the
	// overview divider (not shifted right by a dummy left spacer).
	tt.SetSize(1920, 1000)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("任务概览") {
		t.Fatalf("expected docked overview at 1920px; texts: %v", tt.Texts())
	}
	box, ok := tt.Find("消息")
	if !ok {
		t.Fatalf("missing composer at 1920px")
	}
	sheetLeft := float32(gutter + railW + gutter + sideW + gutter)
	bodyRight := float32(1920-gutter) - sidePanelW - sideEdgeW
	leftGap := box.X - sheetLeft
	rightGap := bodyRight - (box.X + box.W)
	if diff := leftGap - rightGap; diff < -4 || diff > 4 {
		t.Fatalf("fullscreen composer off-center beside overview: leftGap=%.1f rightGap=%.1f (box=%v)", leftGap, rightGap, box)
	}

	// Narrow windows: header controls must fold cleanly without overlapping
	// the status tag or clipping past the right edge of the window.
	for _, w := range []int{1120, 900, 720, 600} {
		tt.SetSize(w, 680)
		tt.Frame()
		tt.Frame()
		statusRect, ok := tt.Find("已退出")
		if !ok {
			t.Fatalf("width %d: missing status tag", w)
		}
		switchRect, ok := tt.Find("切到对话视图")
		if !ok {
			t.Fatalf("width %d: missing view switch", w)
		}
		moreRect, ok := tt.Find("更多")
		if !ok {
			t.Fatalf("width %d: missing more button", w)
		}
		if statusRect.X+statusRect.W > switchRect.X {
			t.Fatalf("width %d: header status overlaps view switch: status=%v switch=%v", w, statusRect, switchRect)
		}
		if moreRect.X+moreRect.W > float32(w) {
			t.Fatalf("width %d: header actions clipped off right edge: more=%v", w, moreRect)
		}
	}

	// At narrow width (600px), folded actions stay accessible in the 更多 menu.
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("open more menu at 600px: %v", err)
	}
	tt.Frame()
	for _, item := range []string{"消息目录", "在对话中查找", "转成任务"} {
		if !tt.HasText(item) {
			t.Fatalf("narrow more menu missing %q; texts: %v", item, tt.Texts())
		}
	}
}

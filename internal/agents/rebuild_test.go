package agents

import (
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A rebuilt session's first message carries the history; the window shows
// only the user's words, and a second rebuild does not nest the first.
func TestRebuildBrief(t *testing.T) {
	entries := []*events.Entry{
		{Kind: events.User, Text: "写一个排序函数"},
		{Kind: events.Tool, ToolName: "write", Args: `{"path":"sort.go"}`},
		{Kind: events.Assistant, Text: "写好了，在 sort.go"},
	}
	brief := RebuildBrief(entries)
	for _, want := range []string{"写一个排序函数", "sort.go", "写好了"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("brief lacks %q:\n%s", want, brief)
		}
	}
	first := WithRebuild(brief, "再加上测试")
	if !IsRebuilt(first) || StripRebuild(first) != "再加上测试" {
		t.Fatalf("first message %q", first)
	}
	if StripRebuild("普通消息") != "普通消息" || IsRebuilt("普通消息") {
		t.Fatal("a plain message changed")
	}
	// The rebuilt message is itself in the history of a later cut.
	again := RebuildBrief(append(entries, &events.Entry{Kind: events.User, Text: first}, &events.Entry{Kind: events.Assistant, Text: "测试加好了"}))
	if strings.Count(again, "写一个排序函数") != 1 || strings.Contains(again, rebuildHead) || !strings.Contains(again, "再加上测试") {
		t.Fatalf("nested history:\n%s", again)
	}
	if RebuildBrief(nil) != "" || WithRebuild("", "x") != "x" {
		t.Fatal("empty history")
	}
}

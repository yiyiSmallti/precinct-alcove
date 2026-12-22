package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

func TestPRPanelCommentsAndConflict(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-pr-review")
	s.mu.Lock()
	tk := v.tasks[v.current]
	tk.pr = prState{linkRead: true, at: time.Now(), pr: &forge.PR{Number: 19, Title: "评审修复", URL: "https://git.test/example/project/pull/19", State: "open", Draft: true, Mergeable: "conflicting", Checks: []forge.Check{{Name: "build", State: "success"}}, Comments: []forge.Comment{
		{ID: "a", Author: "Alice", Body: "请再看一遍"},
		{ID: "b", Author: "Bob", Review: "changes_requested", Path: "pkg/review.go:42", Body: "这里需要判空"},
	}}}
	s.mu.Unlock()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v (%v)", label, err, tt.Texts())
		}
		tt.Frame()
	}
	check := func() {
		t.Helper()
		for _, label := range []string{"有冲突", "评论（2）", "请再看一遍", "要求修改", "pkg/review.go:42", "这里需要判空"} {
			if !tt.HasText(label) {
				t.Errorf("missing %s: %v", label, tt.Texts())
			}
		}
	}
	click("显示任务概览")
	check()
	railOpen(t, tt, "改动")
	click("example/project #19")
	check()
	click("拉取请求的检查")
	shot(t, tt, "pr-conflict")
	if !tt.HasText("build") {
		t.Fatal("conflict hides the checks")
	}
}

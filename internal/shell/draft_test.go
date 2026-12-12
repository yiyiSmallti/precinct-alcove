package shell

// 输入框的草稿跟着它自己那份走：任务 A 里打的字不会出现在任务 B 的框里，任务列表
// 右侧预览的框一行一份，发送后框是空的。(queue-friction-fixes 1)

import (
	"testing"

	"github.com/egoist/mygo/ui"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// taskDrafts makes two tasks of a workspace and opens the page on the first.
func taskDrafts(t *testing.T, s *Shell, tt *ui.Tester) (*wsView, *taskView, *taskView) {
	t.Helper()
	v := openWorkspace(s, "rt1")
	for _, sid := range []string{"chat-a", "chat-b"} {
		r := &ev{sid: sid}
		r.user(s, "任务 "+sid)
	}
	tt.Frame()
	s.mu.Lock()
	for _, tk := range v.tasks {
		tk.meta.Runtime = alrt.KindIndex
	}
	s.openTask(v, "chat-a")
	a, b := v.tasks["chat-a"], v.tasks["chat-b"]
	s.mu.Unlock()
	tt.Frame()
	return v, a, b
}

// TestDraftStaysWithItsTask: a draft typed in one task is that task's;
// another task's box is empty, and coming back shows the words still there.
func TestDraftStaysWithItsTask(t *testing.T) {
	s, tt := newShell(t)
	v, _, b := taskDrafts(t, s, tt)
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("甲")
	tt.Frame()
	open := func(id string) {
		t.Helper()
		s.mu.Lock()
		s.openTask(v, id)
		s.mu.Unlock()
		tt.Frame()
	}
	open("chat-b")
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("乙")
	tt.Frame()
	s.mu.Lock()
	first, second := v.tasks["chat-a"].input, b.input
	s.mu.Unlock()
	if first != "甲" || second != "乙" {
		t.Fatalf("the drafts crossed: A %q, B %q, want 甲 and 乙", first, second)
	}
	open("chat-a")
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("丙")
	tt.Frame()
	s.mu.Lock()
	first = v.tasks["chat-a"].input
	s.mu.Unlock()
	if first != "甲丙" {
		t.Fatalf("A's box lost its own words: %q", first)
	}
}

// TestPreviewDraftsArePerRow: the preview's box empties when its message
// goes, and the next row's preview has no words of it.
func TestPreviewDraftsArePerRow(t *testing.T) {
	s, tt := newShell(t)
	taskDrafts(t, s, tt)
	s.mu.Lock()
	s.page = PageTasks
	s.taskSel = "t:w1/chat-a"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("补充要求或追问"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("改一下这一行")
	tt.Frame()
	s.mu.Lock()
	first := *s.previewDraft("t:w1/chat-a")
	s.mu.Unlock()
	if first != "改一下这一行" {
		t.Fatalf("the preview's words did not take: %q", first)
	}
	// The message goes: the box is empty again.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	first = *s.previewDraft("t:w1/chat-a")
	s.mu.Unlock()
	if first != "" {
		t.Fatalf("the preview's box still holds what it sent: %q", first)
	}
	// The other row's preview: nothing of the first row's words.
	s.mu.Lock()
	s.taskSel = "t:w1/chat-b"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("补充要求或追问"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("x")
	tt.Frame()
	s.mu.Lock()
	second := *s.previewDraft("t:w1/chat-b")
	s.mu.Unlock()
	if second != "x" {
		t.Fatalf("the next row's preview shows the row before it: %q", second)
	}
}

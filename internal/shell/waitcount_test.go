package shell

// 计数同源 (queue-r5-states 4)：Index 副标题、看板徽标、待处理标题、筛选
// 标签都从 waitingTotal 算；一次失败在四处都是同一个数。

import (
	"testing"
)

// TestWaitingCountsAgree: one failed run shows up as one on every surface.
func TestWaitingCountsAgree(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-fail")
	s.mu.Lock()
	v.current = ""
	tk := v.tasks["chat-fail"]
	tk.meta.Runtime = "index"
	tk.err = "模型服务现在很忙，这一轮没跑完"
	s.page = PageWaiting
	s.mu.Unlock()
	tt.Frame()

	s.mu.Lock()
	total := s.waitingTotal()
	s.mu.Unlock()
	if total != 1 {
		t.Fatalf("waitingTotal = %d, want the one failed run", total)
	}
	// Index's line says the same number as the page.
	if !tt.HasText("有 1 件事等你") {
		t.Fatalf("Index does not say 有 1 件事等你; texts: %v", tt.Texts())
	}
	// 待处理's title and its 失败 filter: the same one thing.
	if !tt.HasText("失败 1") {
		t.Fatalf("the 失败 filter does not count it; texts: %v", tt.Texts())
	}
	// The badge over 看板 is drawn from the same number (countTag skips 0).
	if got := indexState(0, total); got != "有 1 件事等你" {
		t.Fatalf("indexState = %q", got)
	}
}

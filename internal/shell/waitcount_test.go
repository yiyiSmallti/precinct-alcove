package shell

// 待处理的数量只在看板的徽标上说 (queue-r6-words 2)：Index 的副标题、
// 待处理的筛选标签都不再重复这个数，一眼只有一个数字。

import (
	"fmt"
	"testing"
)

// TestWaitingCountsAgree: one failed run counts once, on 看板's badge.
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
	// The badge over 看板 says it, and it is drawn from that one number.
	if !tt.HasText("1") {
		t.Fatalf("看板's badge does not count the failed run; texts: %v", tt.Texts())
	}
	// Index's line says that a run failed, without the number a second time.
	if !tt.HasText("出错 · 在看板里处理") {
		t.Fatalf("Index does not say 出错 · 在看板里处理; texts: %v", tt.Texts())
	}
	if got := indexState(indexReady, indexLoad{waiting: 1, wait: "等你确认", waitAway: true}); got != "等你确认 · 在看板里处理" {
		t.Fatalf("indexState = %q", got)
	}
	// The task open in front of the user is not sent to 看板; a key that is
	// no good says so, and where it is fixed.
	if got := indexState(indexReady, indexLoad{waiting: 1, wait: "等你确认"}); got != "等你确认" {
		t.Fatalf("indexState with the task open = %q", got)
	}
	key := failureOf("401 invalid api key")
	if got := indexState(indexReady, indexLoad{failed: 1, fail: &key, failAway: true}); got != "API 密钥无效 · 去设置" {
		t.Fatalf("indexState for a bad key = %q", got)
	}
	if got := indexState(indexReady, indexLoad{running: 2, failed: 1}); got != "在忙 · 2 个任务" {
		t.Fatalf("indexState at work = %q", got)
	}
	// The filters name their kinds and carry no count of their own.
	for _, label := range []string{"全部", "审批", "提问", "失败"} {
		if !tt.HasText(label) {
			t.Fatalf("the %s filter is not there; texts: %v", label, tt.Texts())
		}
		if tt.HasText(fmt.Sprintf("%s 1", label)) {
			t.Fatalf("the %s filter counts again; texts: %v", label, tt.Texts())
		}
	}
}

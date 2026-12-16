package shell

// 待处理的数量只在看板的徽标上说 (queue-r6-words 2)：Index 的副标题读同一个
// 数（waitSum）但不再重复这个数，待处理的筛选标签也不带数，一眼只有一个数字。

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
	total := s.waitingSummary("").n
	s.mu.Unlock()
	if total != 1 {
		t.Fatalf("waitingTotal = %d, want the one failed run", total)
	}
	// The badge over 看板 says it, and it is drawn from that one number.
	if !tt.HasText("1") {
		t.Fatalf("看板's badge does not count the failed run; texts: %v", tt.Texts())
	}
	// Index's line reads the same count: where the page in front shows what
	// waits (here 待处理), it says nothing more of it.
	if tt.HasText("出错 · 在看板里处理") {
		t.Fatalf("Index repeats what 待处理 shows; texts: %v", tt.Texts())
	}
	one := waitSum{n: 1, failed: true}
	if got := indexState(indexReady, indexLoad{pending: one}); got != "出错 · 在看板里处理" {
		t.Fatalf("indexState away from the board = %q", got)
	}
	if got := indexState(indexReady, indexLoad{pending: waitSum{n: 2}}); got != "等你 · 在看板里处理" {
		t.Fatalf("indexState with two waiting = %q", got)
	}
	// The page in front shows it: her line says her work instead; a key
	// that is no good says so, and where it is fixed.
	if got := indexState(indexReady, indexLoad{pending: waitSum{n: 1}, shown: true, running: 2}); got != "在忙 · 2 个任务" {
		t.Fatalf("indexState with the wait in view = %q", got)
	}
	key := failureOf("401 invalid api key")
	if got := indexState(indexReady, indexLoad{pending: one, fail: &key}); got != "API 密钥无效 · 去设置" {
		t.Fatalf("indexState for a bad key = %q", got)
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

package shell

// 待处理的数量只在看板的徽标上说 (queue-r6-words 2)，待处理的筛选标签不带数；
// Index 的副标题读她自己任务的状态（indexWork），不读待处理的数。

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
	// Index's line reads her tasks' state, not 待处理's count: a failed run
	// waits on nobody, and nothing of hers waits or runs, so it says the
	// failure in its own words.
	if !tt.HasText("出错 · 在看板里处理") {
		t.Fatalf("Index does not say her failed run; texts: %v", tt.Texts())
	}
	if got := indexState(indexReady, indexLoad{failed: 1}); got != "出错 · 在看板里处理" {
		t.Fatalf("indexState for a failed run = %q", got)
	}
	if got := indexState(indexReady, indexLoad{waiting: 2, failed: 1}); got != wordWaits+" · 2" {
		t.Fatalf("indexState with two waiting = %q", got)
	}
	// What runs comes after what waits, and before a failure: a key that
	// is no good is never her line while another task runs on it.
	key := failureOf("401 invalid api key")
	if got := indexState(indexReady, indexLoad{running: 2, failed: 1, fail: &key}); got != wordRunning+" · 2" {
		t.Fatalf("indexState with two running = %q", got)
	}
	if got := indexState(indexReady, indexLoad{failed: 1, fail: &key}); got != "API 密钥无效 · 去设置" {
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

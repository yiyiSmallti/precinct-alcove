package shell

// 待处理的数量是一个数（waitingWhere）：看板的徽标和看板的「待处理」读同一个数，
// 同一个颜色（status.go 的「待处理」）；Index 的副标题只数她自己派出或处理的
// 那部分（indexWaiting），用户自己在内置执行者上开的普通对话不算她的；待处理的筛选标签不带数。

import (
	"fmt"
	"strings"
	"testing"
)

// TestWaitingCountsAgree: one failed run counts once, on 看板's badge.
func TestWaitingCountsAgree(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	withAssistant(s)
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
	// The failed run is the user's own conversation, not Index's work: it
	// stays on 看板's badge and 待处理, but Index's line does not claim it.
	line := false
	for _, x := range tt.Texts() {
		line = line || strings.HasPrefix(x, wordPending+" · 1")
	}
	if line {
		t.Fatalf("Index claims the user's own failed task; texts: %v", tt.Texts())
	}
	if got := indexState(indexReady, waitSum{n: 1, failed: true}, indexLoad{}); got != wordPending+" · 1" {
		t.Fatalf("indexState for a failed run = %q", got)
	}
	key := failureOf("401 invalid api key")
	if got := indexState(indexReady, waitSum{n: 3}, indexLoad{running: 2, fail: &key}); got != wordPending+" · 3" {
		t.Fatalf("indexState with three pending = %q", got)
	}
	// A failure says why when it is all that waits and nothing of hers
	// runs: a key another task is running on is no longer the reason.
	if got := indexState(indexReady, waitSum{n: 1, failed: true}, indexLoad{fail: &key}); got != wordPending+" · 1 · API 密钥无效" {
		t.Fatalf("indexState for a bad key = %q", got)
	}
	if got := indexState(indexReady, waitSum{n: 1, failed: true}, indexLoad{running: 1, fail: &key}); got != wordPending+" · 1" {
		t.Fatalf("indexState for a bad key while one runs = %q", got)
	}
	if got := indexState(indexReady, waitSum{}, indexLoad{running: 2}); got != wordRunning+" · 2" {
		t.Fatalf("indexState with two running = %q", got)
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

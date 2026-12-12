package shell

// 检测执行者不再是干等 (queue-r5-states 9)：设置 › 执行者「正在检测…」带进度，
// 超时后给结果和「重新看一次」。

import (
	"testing"
	"time"
)

// TestDetectProgress: the look says how long it has been, and what a look
// that never answers leaves behind.
func TestDetectProgress(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.agents.report = nil
	s.agents.detecting = true
	s.agents.detectAt = time.Now().Add(-3 * time.Second)
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("正在看这台电脑上装了哪些执行者") {
		t.Fatalf("the look says nothing; texts: %v", tt.Texts())
	}
	if !tt.HasText("已经 3 秒") {
		t.Fatalf("the look has no progress; texts: %v", tt.Texts())
	}

	// Long past the wait: the page says so, and offers to look again.
	s.mu.Lock()
	s.agents.detectAt = time.Now().Add(-2 * detectTimeout)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("还没有回应") {
		t.Fatalf("a look that never answers says nothing; texts: %v", tt.Texts())
	}
	if !tt.HasText("重新看一次") {
		t.Fatalf("no way to look again; texts: %v", tt.Texts())
	}
}

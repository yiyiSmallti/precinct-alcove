//go:build !windows

package hostipc

// 原反例测试（CEX-HI-1）修复后转正，另有跨仓库 X-HC-6（C-X1）在 Alcove 一侧的等价测试：
// go test -run 'TestCex|TestInvProtocolMismatch' ./internal/hostipc/

import (
	"encoding/json"
	"testing"
	"time"
)

// CEX-HI-1：jsonrpc 在各自的 goroutine 里处理请求；connHandler.Request 先读 h.att
// 再进 hello。同一连接上两条不等回应就连发的 host.hello 都看到 h.att == nil，
// 两次都握手成功：第一次的 Attachment 被第二次覆盖出 h.att，但仍留在
// s.attached / s.shared 里。连接关闭时只清理 h.att（第二个），第一个永不 OnDetach，
// Attachment()/Shared() 继续返回已断开的连接。
// 不变量：每条连接至多一个 Attachment；OnAttach 与 OnDetach 成对；连接关闭后不再被返回。
// 固定调度：测试先持有 s.mu，让两条 hello 都在 hello() 里等锁（都已读过 h.att），再放开。
func TestCexConcurrentHelloLeaksAttachment(t *testing.T) {
	for _, reusable := range []bool{false, true} {
		s, h := invServer(t, reusable)
		t1 := s.Issue("a")
		t2 := t1
		if !reusable {
			t2 = s.Issue("b")
		}
		c := dial(t, s)
		s.mu.Lock()
		for i, tok := range []string{t1, t2} {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "host.hello", "params": hello("p/1", tok)})
			c.c.Write(append(b, '\n'))
		}
		time.Sleep(200 * time.Millisecond)
		s.mu.Unlock()
		c.c.SetReadDeadline(time.Now().Add(2 * time.Second))
		ok := 0
		for i := 0; i < 2; i++ {
			line, err := c.r.ReadBytes('\n')
			if err != nil {
				break
			}
			var m struct{ Error *struct{ Code int } }
			json.Unmarshal(line, &m)
			if m.Error == nil {
				ok++
			}
		}
		c.c.Close()
		time.Sleep(200 * time.Millisecond)
		h.mu.Lock()
		live, at, de := len(h.attached), h.attaches, h.detaches
		h.mu.Unlock()
		stale := s.Attachment("a") != nil || s.Attachment("b") != nil || len(s.Shared("a")) != 0
		if ok == 2 || live != 0 || stale {
			t.Errorf("reusable=%v: %d hellos accepted on one connection; after it closed: OnAttach %d, OnDetach %d, still registered: %v", reusable, ok, at, de, stale)
		}
	}
}

// X-HC-6（precinct-charter invariants/cross-repo.md，C-X1）：Charter 让 -32011 带上 data.supported，
// 客户端可以改讲列出的版本再握手；宿主一次拉起只发一个一次性令牌，所以版本不符不消耗令牌。
// 版本不符时也不放过错令牌（仍是 -32012）；成功握手之后令牌照旧作废。
func TestInvProtocolMismatchKeepsToken(t *testing.T) {
	s, _ := invServer(t, false)
	tok := s.Issue("rt")
	c := dial(t, s)
	code, data := c.call(1, "host.hello", hello("p/3", tok))
	if code != CodeProtocolMismatch {
		t.Fatalf("p/3: code %d, want %d", code, CodeProtocolMismatch)
	}
	var d struct{ Supported []string }
	json.Unmarshal(data, &d)
	if len(d.Supported) == 0 {
		t.Fatalf("no data.supported: %s", data)
	}
	if code, _ := c.call(2, "host.hello", hello(d.Supported[0], tok)); code != 0 {
		t.Fatalf("hello again in %s (from data.supported) with the same token: code %d", d.Supported[0], code)
	}
	if code, _ := dial(t, s).call(1, "host.hello", hello("p/1", tok)); code != CodeUnauthorized {
		t.Fatalf("token reused after a successful hello: code %d", code)
	}
	if code, _ := dial(t, s).call(1, "host.hello", hello("p/3", "wrong")); code != CodeUnauthorized {
		t.Fatalf("wrong token, wrong protocol: code %d, want %d", code, CodeUnauthorized)
	}
}

//go:build invariants_cex

package jsonrpc

// 反例测试：go test -tags invariants_cex -run TestCex ./internal/jsonrpc/

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// CEX-JR-1：Call 在登记 pending 之后才编码 params；编码失败直接 return，
// 没有删掉 pending[id]。每次失败泄漏一个条目（只有连接关闭才回收）。
// 不变量：Call 返回后 pending 中不再有它的 id。
func TestCexCallLeaksPendingOnMarshalError(t *testing.T) {
	c := New(strings.NewReader(""), io.Discard, nil)
	for i := 0; i < 3; i++ {
		if err := c.Call(context.Background(), "m", make(chan int), nil); err == nil {
			t.Fatal("expected a marshal error")
		}
	}
	c.mu.Lock()
	left := len(c.pending)
	c.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d pending entries left after 3 calls that already returned", left)
	}
}

// CEX-JR-2：包注释说 "Malformed lines are ignored"，但一行超过 64 MiB
// 时 bufio.Scanner 返回 ErrTooLong，Serve 结束并关闭整个连接：同一连接上
// 之后到达的合法响应被丢弃，挂起的 Call 得到 ErrClosed。
// 不变量：单条坏行不影响其后的合法帧。
func TestCexOversizeLineKillsConnection(t *testing.T) {
	c, p := newPair(nil)
	go c.Serve(context.Background())
	go func() {
		for p.fromConn.Scan() {
		}
	}()
	res := make(chan error, 1)
	go func() {
		var out int
		res <- c.Call(context.Background(), "m", nil, &out)
	}()
	time.Sleep(50 * time.Millisecond)
	go func() {
		p.toConn.Write([]byte(strings.Repeat("x", 64<<20+1) + "\n")) // 一条（超大的）坏行
		p.toConn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":42}` + "\n"))
	}()
	select {
	case err := <-res:
		if errors.Is(err, ErrClosed) {
			t.Fatalf("one oversize line closed the connection; the valid response after it was lost: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("call never returned")
	}
}

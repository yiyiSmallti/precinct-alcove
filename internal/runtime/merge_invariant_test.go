//go:build !windows

package runtime

// 合并 main（RouteGeneration、PromptWith/prompting）与 fix-A（inflight/idleGen、
// alive/reuse）之后的交叉语义：go test -race -run 'TestInvMerge' ./internal/runtime/

import (
	"context"
	"strings"
	"testing"
	"time"
)

// PromptWith 也是 Alcove 在等的请求：应答慢于空闲期时，进程不会在应答前空闲退出。
func TestInvMergePromptWithOutlastsIdleTimeout(t *testing.T) {
	spec, _ := invFake(t, "INV_PROMPT_DELAY_MS=500")
	spec.IdleTimeout = 150 * time.Millisecond
	m := invManager()
	defer m.StopAll()
	p, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.PromptWith(context.Background(), "s1", []any{map[string]string{"type": "text", "text": "hi"}}, PromptOptions{MessageID: "m1"})
	if err != nil {
		t.Fatalf("prompt slower than the idle timeout failed: %v (stopping=%v)", err, p.Stopping())
	}
	if res.MessageID != "m1" {
		t.Fatalf("messageId = %q", res.MessageID)
	}
	if p.Stopping() {
		t.Fatal("runtime began stopping while a prompt was awaiting its answer")
	}
	if p.IdleExit().IsZero() {
		t.Fatal("idle timer not restarted after the prompt was answered")
	}
}

// 路由代次变了：有 prompt 在途时拒绝重启；应答之后重启成新进程。
func TestInvMergeRouteChangeWaitsForPrompt(t *testing.T) {
	spec, _ := invFake(t, "INV_PROMPT_DELAY_MS=400")
	spec.RouteGeneration = "g1"
	m := invManager()
	defer m.StopAll()
	p1, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := p1.PromptText(context.Background(), "s1", "hi"); done <- err }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		p1.mu.Lock()
		n := p1.prompting
		p1.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("prompt never started")
		}
		time.Sleep(time.Millisecond)
	}
	next := spec
	next.RouteGeneration = "g2"
	if _, err := m.Ensure(context.Background(), next); err == nil || !strings.Contains(err.Error(), "模型路由已变更") {
		t.Fatalf("Ensure with a new route while a prompt is in flight: err = %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("in-flight prompt failed: %v", err)
	}
	p2, err := m.Ensure(context.Background(), next)
	if err != nil {
		t.Fatal(err)
	}
	if p2 == p1 {
		t.Fatal("route change reused the old runtime")
	}
	select {
	case <-p1.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("old runtime still running after the route change")
	}
	if p2.Spec.RouteGeneration != "g2" {
		t.Fatalf("new runtime route generation = %q", p2.Spec.RouteGeneration)
	}
}

// 正在停止的进程不接新 prompt（main 的 ErrRestarted），也不被 Ensure 复用。
func TestInvMergeStoppingRefusesPromptAndReuse(t *testing.T) {
	spec, _ := invFake(t)
	m := invManager()
	defer m.StopAll()
	p1, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if !p1.markStopping() {
		t.Fatal("already stopping")
	}
	if _, err := p1.PromptText(context.Background(), "s1", "hi"); err != ErrRestarted {
		t.Fatalf("prompt on a stopping runtime: err = %v, want ErrRestarted", err)
	}
	go func() { _ = p1.shutdown(0) }()
	p2, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if p2 == p1 {
		t.Fatal("Ensure reused a stopping runtime")
	}
}

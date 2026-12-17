package app

import (
	"testing"
	"time"
)

type blockedChatRuntime chan struct{}

func (b blockedChatRuntime) Exited() <-chan struct{}  { return b }
func (b blockedChatRuntime) Running() []string        { return []string{"other"} }
func (b blockedChatRuntime) Stop(time.Duration) error { close(b); return nil }

func TestRuntimeWaitShutdownRetainsUnsubmitted(t *testing.T) {
	a := new(App)
	busy := make(blockedChatRuntime)
	result := make(chan error, 1)
	wait := func() bool {
		return a.WaitForRuntimeWithResult("ws", "chat", "draft", "index", 0, busy, func(err error) { result <- err })
	}
	if !wait() {
		t.Fatal("not admitted")
	}
	a.FinishRuntimeWaits()
	if wait() {
		t.Fatal("admission after shutdown")
	}
	close(busy)
	for deadline := time.Now().Add(5 * time.Second); len(a.RuntimeWaits()) > 0; {
		if time.Now().After(deadline) {
			t.Fatal("wait did not drain")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-result:
		t.Fatalf("unsubmitted wait acknowledged: %v", err)
	default:
	}
}

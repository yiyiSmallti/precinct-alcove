package runtime

import (
	"context"
	"testing"
	"time"
)

// A new limit applies to a runtime that is already idle, both ways.
func TestSetIdleTimeoutAppliesToRunning(t *testing.T) {
	spec, _ := invFake(t)
	m := invManager()
	defer m.StopAll()
	p, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	p.SetIdleTimeout(0)
	if left := time.Until(p.IdleExit()); left < DefaultIdleTimeout-time.Minute {
		t.Fatalf("default leaves %v", left)
	}
	p.SetIdleTimeout(-1)
	if !p.IdleExit().IsZero() {
		t.Fatal("never still has an end")
	}
	p.SetIdleTimeout(100 * time.Millisecond)
	select {
	case <-p.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("did not stop")
	}
}

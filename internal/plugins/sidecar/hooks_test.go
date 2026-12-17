//go:build !windows

package sidecar

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestHookDecision(t *testing.T) {
	ctx := context.Background()
	for mode, check := range map[string]func(HookDecision, error) bool{
		"rewrite": func(d HookDecision, err error) bool { return err == nil && string(d.Payload["text"]) == `"改过"` },
		"deny": func(d HookDecision, err error) bool {
			return err == nil && d.Decision == "deny" && d.Reason == "不行"
		},
		"bad":   func(_ HookDecision, err error) bool { return err != nil },
		"slow":  func(_ HookDecision, err error) bool { return errors.Is(err, context.DeadlineExceeded) },
		"empty": func(d HookDecision, err error) bool { return err == nil && d.Decision == "" && d.Payload == nil },
	} {
		m := fakeManager("guard", "INV_SC_HOOK="+mode, "INV_SC_HELLO_DELAY_MS=100")
		started := make(chan error, 1)
		go func() { started <- m.Start(ctx, fakeSpec("guard")) }()
		for deadline := time.Now().Add(2 * time.Second); m.get("guard") == nil && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		// Asked while it still starts: the guard is waited for.
		wait := 5 * time.Second
		if mode == "slow" {
			wait = 100 * time.Millisecond
		}
		d, err := m.Hook(ctx, "guard", "editor.save.before", map[string]string{"text": "原文"}, 5*time.Second, wait)
		if !check(d, err) {
			t.Errorf("%s: %+v %v", mode, d, err)
		}
		if err := <-started; err != nil {
			t.Error(err)
		}
		m.StopAll(ctx)
	}
	if _, err := new(Manager).Hook(ctx, "gone", "editor.save.before", nil, time.Second, time.Second); !errors.Is(err, ErrNotRunning) {
		t.Error("a plugin not running answered:", err)
	}
}

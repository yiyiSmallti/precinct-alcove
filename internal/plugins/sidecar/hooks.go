package sidecar

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// HookDecision is what a plugin's onHook answers: go on, with Payload's
// fields when it changed some, or refuse with a reason.
type HookDecision struct {
	Decision string                     `json:"decision"` // continue (or empty) or deny
	Payload  map[string]json.RawMessage `json:"payload"`
	Reason   string                     `json:"reason"`
}

// Hook asks plugin's sidecar about event and waits for its answer, at most
// wait. One still starting is given startWait first, so that a guard also
// covers what happens just after Alcove opened.
func (m *Manager) Hook(ctx context.Context, plugin, event string, payload any, startWait, wait time.Duration) (HookDecision, error) {
	var out HookDecision
	p := m.get(plugin)
	if p == nil {
		return out, ErrNotRunning
	}
	for deadline := time.Now().Add(startWait); ; time.Sleep(20 * time.Millisecond) {
		p.mu.Lock()
		state := p.state
		p.mu.Unlock()
		if state == Running {
			break
		}
		if state != Starting && state != Backoff || time.Now().After(deadline) || ctx.Err() != nil {
			return out, ErrNotRunning
		}
	}
	c := p.conn()
	if c == nil {
		return out, ErrNotRunning
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if err := c.Call(ctx, "onHook", map[string]any{"event": event, "payload": payload}, &out); err != nil {
		return out, err
	}
	if out.Decision != "" && out.Decision != "continue" && out.Decision != "deny" {
		return out, fmt.Errorf("%s answered %s with %q", plugin, event, out.Decision)
	}
	return out, nil
}

package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

func TestLongTurnQuietIsNotIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Process{Spec: LaunchSpec{IdleTimeout: DefaultIdleTimeout}, events: make(chan Event, 4), busy: map[string]bool{}}
		p.touch()
		p.Notify("session.status", json.RawMessage(`{"sessionId":"s","status":"running"}`))
		p.Notify("session.status", json.RawMessage(`{"sessionId":"other","status":"idle"}`))
		time.Sleep(time.Hour)
		if !p.Busy() || p.Stopping() || !p.IdleExit().IsZero() {
			t.Fatal("quiet running session treated as idle")
		}
		p.Notify("session.status", json.RawMessage(`{"sessionId":"s","status":"idle"}`))
		if p.Busy() || time.Until(p.IdleExit()) != DefaultIdleTimeout {
			t.Fatal("last session did not restart idle timer")
		}
		p.Pin(true) // no real process to shut down
	})
}

// A slow consumer must not lose the final answer, error or idle signal
// behind previews. The reader should still be able to read the RPC reply.
func TestLongTurnBurst(t *testing.T) {
	p := &Process{Spec: LaunchSpec{IdleTimeout: -1}, events: make(chan Event, 32), busy: map[string]bool{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Notify("session.status", json.RawMessage(`{"sessionId":"s","status":"running"}`))
		for range 5000 {
			p.Notify("session.event", json.RawMessage(`{"sessionId":"s","event":{"type":"assistant/live-chunk","seq":1.5}}`))
		}
		for _, typ := range []string{"tool/result", "assistant/message", "turn/end"} {
			p.Notify("session.event", json.RawMessage(fmt.Sprintf(`{"sessionId":"s","event":{"type":%q}}`, typ)))
		}
		p.Notify("session.status", json.RawMessage(`{"sessionId":"s","status":"idle"}`))
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("previews blocked RPC reader")
	}
	close(p.events)
	var got []string
	for e := range p.Events() {
		var v struct {
			Status string
			Event  struct{ Type string }
		}
		if err := json.Unmarshal(e.Params, &v); err != nil {
			t.Fatal(err)
		}
		if v.Event.Type != "assistant/live-chunk" {
			got = append(got, v.Status+v.Event.Type)
		}
		p.markDelivered()
	}
	if fmt.Sprint(got) != "[running tool/result assistant/message turn/end idle]" {
		t.Fatalf("received %v", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	p.CatchUp(ctx)
	if ctx.Err() != nil {
		t.Fatal("dropped previews counted by CatchUp")
	}
}

func TestLongTurnDurableBacklog(t *testing.T) {
	p := &Process{Spec: LaunchSpec{IdleTimeout: -1}, events: make(chan Event, 8)}
	go func() {
		defer close(p.events)
		for i := range 2048 {
			p.Notify("session.event", json.RawMessage(fmt.Sprintf(`{"event":{"type":"tool/result","seq":%d}}`, i)))
		}
	}()
	n := 0
	for e := range p.Events() {
		var v struct{ Event struct{ Seq int } }
		if err := json.Unmarshal(e.Params, &v); err != nil || v.Event.Seq != n {
			t.Fatalf("event %d: %s", n, e.Params)
		}
		n++
	}
	if n != 2048 {
		t.Fatalf("delivered only %d results", n)
	}
}

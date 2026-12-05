package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
)

// TestProp_CancelReachesRequestInAnyOrder: requests are served on their own
// goroutines and request.cancel notifications in order, so a cancel may
// reach the bridge before, during or after its request is tracked. Whatever
// the order or schedule, every request whose cancel was sent ends cancelled,
// and no other request is. Covers ebb5306 (a cancel that overtook its
// request was dropped and the card stayed open).
func TestProp_CancelReachesRequestInAnyOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		b := newTestBridge(nil, "")
		att := &hostipc.Attachment{Target: "rt"}
		n := rapid.IntRange(1, 6).Draw(t, "requests")
		type step struct {
			cancel bool
			id     string
		}
		var steps []step
		cancelled := map[string]bool{}
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("r%d", i)
			steps = append(steps, step{false, id})
			if rapid.Bool().Draw(t, "cancelled") {
				cancelled[id] = true
				steps = append(steps, step{true, id})
			}
		}
		// Random order, then run either in that order or all at once.
		for i := len(steps) - 1; i > 0; i-- {
			j := rapid.IntRange(0, i).Draw(t, "swap")
			steps[i], steps[j] = steps[j], steps[i]
		}
		concurrent := rapid.Bool().Draw(t, "concurrent")
		var mu sync.Mutex
		ctxs := map[string]context.Context{}
		var dones []func()
		run := func(s step) {
			if s.cancel {
				b.Notify(att, "request.cancel", json.RawMessage(fmt.Sprintf(`{"requestId":%q}`, s.id)))
				return
			}
			ctx, done := b.track(context.Background(), att.Target, s.id)
			mu.Lock()
			ctxs[s.id], dones = ctx, append(dones, done)
			mu.Unlock()
		}
		if concurrent {
			var wg sync.WaitGroup
			start := make(chan struct{})
			for _, s := range steps {
				wg.Add(1)
				go func(s step) { defer wg.Done(); <-start; run(s) }(s)
			}
			close(start)
			wg.Wait()
		} else {
			for _, s := range steps {
				run(s)
			}
		}
		for id, ctx := range ctxs {
			if got := ctx.Err() != nil; got != cancelled[id] {
				t.Fatalf("request %s: cancelled %v, want %v (order %+v)", id, got, cancelled[id], steps)
			}
		}
		for _, d := range dones {
			d()
		}
	})
}

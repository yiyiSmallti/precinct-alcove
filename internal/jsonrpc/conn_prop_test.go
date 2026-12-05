package jsonrpc

import (
	"context"
	"errors"
	"io"
	"runtime"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// TestProp_WritesHonourContextAndWriterExits: over a transport whose peer
// may stop reading, any mix of concurrent calls and notifications, each with
// its own deadline, returns by that deadline (with the context's error when
// the write is stuck); and once the peer has gone and the transport is
// closed, the connection leaves no goroutine behind. Covers ebb5306 (a write
// to a peer that stopped reading blocked Call and shutdown past their
// context) and 2a6e686 (the writer goroutine outlived the connection).
func TestProp_WritesHonourContextAndWriterExits(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		stuck := rapid.Bool().Draw(t, "stuck")
		type op struct {
			notify bool
			d      time.Duration
		}
		ops := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) op {
			return op{rapid.Bool().Draw(t, "notify"), time.Duration(rapid.IntRange(5, 40).Draw(t, "ms")) * time.Millisecond}
		}), 1, 6).Draw(t, "ops")

		before := runtime.NumGoroutine()
		inR, inW := io.Pipe()   // what the peer sends us
		outR, outW := io.Pipe() // what we send the peer
		if !stuck {
			go io.Copy(io.Discard, outR)
		}
		c := New(inR, outW, nil)
		served := make(chan struct{})
		go func() { c.Serve(context.Background()); close(served) }()

		var wg sync.WaitGroup
		errs := make([]error, len(ops))
		late := make([]time.Duration, len(ops))
		for i, o := range ops {
			wg.Add(1)
			go func(i int, o op) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), o.d)
				defer cancel()
				start := time.Now()
				if o.notify {
					errs[i] = c.Notify(ctx, "n", map[string]int{"i": i})
				} else {
					errs[i] = c.Call(ctx, "m", map[string]int{"i": i}, nil)
				}
				late[i] = time.Since(start) - o.d
			}(i, o)
		}
		allDone := make(chan struct{})
		go func() { wg.Wait(); close(allDone) }()
		select {
		case <-allDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("ops %+v (stuck transport %v) still blocked 2s later", ops, stuck)
		}
		for i, o := range ops {
			if late[i] > 500*time.Millisecond {
				t.Fatalf("op %d (notify %v, deadline %v) returned %v late: %v", i, o.notify, o.d, late[i], errs[i])
			}
			if stuck && !errors.Is(errs[i], context.DeadlineExceeded) {
				t.Fatalf("op %d on a stuck transport: %v", i, errs[i])
			}
			if !stuck && !o.notify && !errors.Is(errs[i], context.DeadlineExceeded) {
				t.Fatalf("call %d never answered: %v", i, errs[i]) // nobody answers
			}
		}
		// The peer goes away: its end of both pipes closes.
		inW.Close()
		outR.Close()
		<-served
		deadline := time.Now().Add(time.Second)
		for runtime.NumGoroutine() > before {
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<16)
				t.Fatalf("goroutines: %d before, %d after the connection closed\n%s", before, runtime.NumGoroutine(), buf[:runtime.Stack(buf, true)])
			}
			time.Sleep(time.Millisecond)
		}
	})
}

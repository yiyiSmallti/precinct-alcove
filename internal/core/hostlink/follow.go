package hostlink

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"
)

var delays = []time.Duration{1, 2, 5, 5, 10, 10, 10, 30, 30}

// UntilWake is the wait Follow reports once its attempts are spent: the next
// one comes when the network returns or the computer wakes.
const UntilWake time.Duration = -1

// staleDial is how old an attempt must be for a wake to replace it: a younger
// one already uses the new network.
var staleDial = 5 * time.Second

var errWoken = errors.New("网络已恢复，正在重新连接")

// Follow keeps an established connection alive. Failed authentication is
// terminal. A short-lived success resets the failure count but not the delay.
// When the attempts are spent it waits for Wake, which also cuts a wait short
// and starts the count over; without a Wake it gives up.
func (l Link) Follow(ctx context.Context, serve func(io.ReadWriteCloser, string) error, retry func(error, time.Duration)) error {
	var identity string
	failures, step := 0, 0
	for {
		conn, id, err := l.dialAwake(ctx)
		if err == nil {
			if identity != "" && identity != id {
				conn.Close()
				return errors.New("宿主身份已变化，已停止自动连接")
			}
			identity = id
			l.Update = false // one update, not one per reconnect
			start := time.Now()
			err = serve(conn, id)
			conn.Close()
			if err == nil {
				failures = 0
				if time.Since(start) >= time.Minute {
					step = 0
				}
				err = errors.New("与宿主的连接已断开")
			} else {
				failures++
			}
		} else {
			failures++
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errWoken) {
			failures, step = 0, 0
			l.progress("正在重新连接…")
			continue
		}
		var stop permanent
		spent := failures > len(delays)
		if errors.As(err, &stop) || spent && l.Wake == nil {
			return err
		}
		// A wake from before this failure says nothing about what comes next.
		select {
		case <-l.Wake:
		default:
		}
		wait := delays[min(step, len(delays)-1)] * time.Second
		var due <-chan time.Time
		if spent {
			wait = UntilWake
		} else {
			due = time.After(wait)
		}
		step++
		retry(err, wait)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-due:
		case <-l.Wake:
			failures, step = 0, 0
			l.progress("正在重新连接…")
		}
	}
}

// dialAwake is Dial, given up with errWoken when a wake finds it stuck on the
// network from before. One that waits for the user's answer or deploys a
// package may be healthy and is costly to repeat: it goes on, its own limits
// end it if it is stuck, and only then does the wake replace it.
func (l Link) dialAwake(ctx context.Context) (io.ReadWriteCloser, string, error) {
	if l.Wake == nil {
		return l.Dial(ctx)
	}
	var asking atomic.Int32
	if ask := l.Ask; ask != nil {
		l.Ask = func(ctx context.Context, p Prompt) (string, bool) {
			asking.Add(1)
			defer asking.Add(-1)
			return ask(ctx, p)
		}
	}
	var deploying atomic.Bool
	l.deploying = &deploying
	// The connection outlives this call: its context ends with ctx, or here
	// when the attempt is replaced.
	life, cancel := context.WithCancel(ctx)
	type result struct {
		conn io.ReadWriteCloser
		id   string
		err  error
	}
	done := make(chan result, 1)
	start := time.Now()
	// A wake that came while it asked or deployed.
	woken, cut := false, false
	go func() {
		conn, id, err := l.Dial(life)
		done <- result{conn, id, err}
	}()
	for {
		select {
		case r := <-done:
			if r.err != nil {
				cancel()
				// A refusal stays one. But a download the old network cut
				// short looks like one too.
				var stop permanent
				if cut || woken && !errors.As(r.err, &stop) {
					return nil, "", errWoken
				}
				return nil, "", r.err
			}
			s := r.conn.(*stream)
			end := s.cancel
			s.cancel = func() { end(); cancel() }
			return s, r.id, nil
		case <-l.Wake:
			if deploying.Load() {
				woken, cut = true, true
				continue
			}
			if time.Since(start) < staleDial {
				continue
			}
			if asking.Load() > 0 {
				woken = true
				continue
			}
			cancel()
			if r := <-done; r.err == nil {
				r.conn.Close()
			}
			return nil, "", errWoken
		}
	}
}

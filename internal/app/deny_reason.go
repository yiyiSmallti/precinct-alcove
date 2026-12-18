package app

import (
	"context"
	"time"
)

// A refusal in 待处理 can carry the user's reason. The agent is told it as
// the user's next message, once the step it asked for has been refused and
// the agent rests: typed in while it still asks, it would answer the ask.

const (
	denySettles = time.Second // the refusal lands before the agent is looked at
	denyLooks   = 500 * time.Millisecond
	denyWaits   = 10 * time.Minute // an agent that never rests is not told
)

// TellAfterRefusal sends text to the session once it rests.
func (a *App) TellAfterRefusal(ws, sid, text string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), denyWaits)
		defer cancel()
		wait := denySettles
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = denyLooks
			a.queues.mu.Lock()
			closed := a.queues.closed
			a.queues.mu.Unlock()
			if closed {
				return
			}
			switch live := a.sessionState(a.terminalInfos(), ws, sid); {
			case live.State == "exited":
				return
			case live.Ready:
				if err := a.tellSession(ctx, ws, sid, text); err != nil {
					a.pluginLog("host", "warn", "拒绝的理由没有发出："+err.Error())
				}
				return
			}
		}
	}()
}

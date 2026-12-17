package shell

import (
	"sync"
	"testing"
)

// An ACP session has no terminal hooks: a request only this computer can
// answer, and the end of a turn, still reach the desktop.
func TestACPNotifications(t *testing.T) {
	s, tt, v, tk, _ := openFakeACP(t, "", "问长期")
	var mu sync.Mutex
	var bodies []string
	s.mu.Lock()
	s.Active = func() bool { return false }
	s.DesktopNotify = func(req DesktopNotification) error {
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, req.Body)
		return nil
	}
	s.mu.Unlock()
	told := func(body string) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, b := range bodies {
				if b == body {
					return true
				}
			}
			return false
		}
	}
	until(t, tt, s, func() bool { return tk.term.acp != nil && len(tk.term.acp.asks) == 1 })
	until(t, tt, s, told("终端里的任务等你处理"))
	s.mu.Lock()
	a := tk.term.acp
	s.withLocalState(func() { s.acpAnswer(v, tk, a, a.asks[0], "ever") })
	s.mu.Unlock()
	until(t, tt, s, told("本轮处理已结束"))
}

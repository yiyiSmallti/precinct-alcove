package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/activity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// A terminal agent's turn that ends puts a line on 新完成 as any task's does,
// and is news in the sidebar when it ended out of sight. Waiting on the user
// is not an ended turn.
func TestActivityFeedTakesTerminalTurns(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	tk := liveTerminal(t, s, v, "term-codex", tasks.Terminal{Program: termsess.Codex})
	away := liveTerminal(t, s, v, "term-away", tasks.Terminal{Program: termsess.Codex})
	for _, x := range []*taskView{tk, away} {
		if err := s.App.Tasks.Put(v.ws.ID, x.meta); err != nil {
			s.mu.Unlock()
			t.Fatal(err)
		}
	}
	v.current = tk.meta.ID
	gen := tk.term.gen
	s.terminalStatus(v, tk, gen, progstatus.Report{State: progstatus.Working})
	s.terminalStatus(v, tk, gen, progstatus.Report{State: progstatus.Blocked, Kind: "question"})
	waiting := len(s.doneFeed.list)
	s.terminalStatus(v, tk, gen, progstatus.Report{State: progstatus.Idle})
	s.terminalStatus(v, away, away.term.gen, progstatus.Report{State: progstatus.Working})
	s.terminalStatus(v, away, away.term.gen, progstatus.Report{State: progstatus.Idle})
	list := append([]activity.Entry(nil), s.doneFeed.list...)
	seen, news := tk.meta.Unread, away.meta.Unread
	s.mu.Unlock()
	if waiting != 0 {
		t.Fatal("waiting on the user put a line on 新完成")
	}
	if len(list) != 2 || list[0].Task != "term-away" || list[1].Task != "term-codex" {
		t.Fatalf("lines %+v", list)
	}
	if e := list[1]; e.Workspace != v.ws.ID || e.Title != "term-codex" || e.Outcome != activity.Done || e.Who == "" {
		t.Fatalf("%+v", e)
	}
	if seen || !news {
		t.Fatalf("unread: open task %v, other task %v", seen, news)
	}
	until(t, tt, s, func() bool {
		got, _ := s.App.Activity().List()
		return len(got) == 2
	})
	until(t, tt, s, func() bool {
		got, _ := s.App.Tasks.Get(v.ws.ID, "term-away")
		return got.Unread
	})
}

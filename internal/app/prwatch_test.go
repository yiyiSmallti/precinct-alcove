package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

// A watched request changes while no window shows its session: the change is
// recorded at the turn last seen, once, and reading stops with the merge.
func TestPRWatchInBackground(t *testing.T) {
	old := LookupPR
	t.Cleanup(func() { LookupPR = old })
	const link = "https://github.com/team/app/pull/8"
	now := forge.PR{URL: link, Number: 8, State: "open", Mergeable: "mergeable"}
	var failing error
	reads := 0
	dir := t.TempDir()
	LookupPR = func(_ context.Context, in, known string, _ forge.Options) (*forge.PR, error) {
		reads++
		if in != dir || known != link {
			t.Errorf("read %q in %q", known, in)
		}
		p := now
		return &p, failing
	}
	a := &App{cfg: Config{DataDir: t.TempDir()}}
	start := now
	if _, err := a.WatchPR("ws", "task", dir, &start, 3, true); err != nil {
		t.Fatal(err)
	}
	poll := func() PRWatch {
		t.Helper()
		a.pollPRWatches(t.Context())
		w, err := a.UpdatePRWatch("ws", "task", nil, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	if w := poll(); len(w.Notices) != 0 {
		t.Fatal("a notice without a change", w.Notices)
	}
	now.Mergeable = "conflicting"
	failing = errors.New("offline")
	if w := poll(); len(w.Notices) != 0 {
		t.Fatal("a failed read was taken for a change", w.Notices)
	}
	failing = nil
	poll()
	if w := poll(); len(w.Notices) != 1 || w.Notices[0].Turn != 3 || !strings.Contains(w.Notices[0].Text, "有合并冲突") {
		t.Fatal(w.Notices)
	}
	now.State = "merged"
	poll()
	before := reads
	if w := poll(); reads != before || len(w.Notices) != 2 {
		t.Fatal("still reading a merged request", reads-before, w.Notices)
	}

	// Turned off, it is not read at all.
	now.State = "open"
	if _, err := a.WatchPR("ws", "other", dir, &now, 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.WatchPR("ws", "other", dir, &now, 0, false); err != nil {
		t.Fatal(err)
	}
	if a.pollPRWatches(t.Context()); reads != before {
		t.Fatal("read a watch that is off")
	}
}

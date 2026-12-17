package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func limitEnd(e *ev, s *Shell, message string) {
	e.emit(s, "turn/end", map[string]any{"reason": map[string]any{"kind": "error", "message": message}})
	e.status(s, "idle")
}

func startedTurn(s *Shell, v *wsView, tk *taskView) *ev {
	s.StartRecovery()
	s.byRuntime["rt1"] = v.ws.ID
	e := &ev{sid: tk.meta.ID}
	e.status(s, "running")
	e.user(s, "test")
	return e
}

// interrupted starts s with tk's turn cut off by the last exit.
func interrupted(t *testing.T, s *Shell, v *wsView, tk *taskView) {
	t.Helper()
	store, err := s.App.LoadRecovery()
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Record(turnRecord(v, tk), true); err != nil {
		t.Fatal(err)
	}
	s.StartRecovery()
}

// A finished step is in the session, whatever it did: the limit's turn goes
// on by itself. Only a step with no result yet is asked about.
func TestRecoveryLimitAfterTools(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		done, asks bool
	}{
		{"read", `{"path":"a.go"}`, true, false},
		{"bash", `{"command":"make deploy"}`, true, false},
		{"bash", `{"command":"make deploy"}`, false, true},
		{"grep", `{"pattern":"x"}`, false, false},
	} {
		s, v, tk := supervisedShell(t, "hang")
		e := startedTurn(s, v, tk)
		e.tool(s, "1", tc.name, tc.args, "ok", tc.done)
		limitEnd(e, s, "usage limit, try again in 2 hours")
		s.mu.Lock()
		w := s.recovery.turns[tk]
		if w == nil || (w.phase == awaitingConsent) != tc.asks || w.record.Confirm != tc.asks || w.timer == nil {
			t.Errorf("%+v: %+v", tc, w)
		}
		s.mu.Unlock()
	}
}

// Continuing a limited turn before its time would only run into the limit:
// the user's word is kept until then, across a restart too.
func TestRecoveryConfirmedLimitWaits(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	e := startedTurn(s, v, tk)
	e.tool(s, "1", "bash", `{"command":"make deploy"}`, "", false)
	limitEnd(e, s, "usage limit, try again in 2 hours")
	s.mu.Lock()
	w := s.recovery.turns[tk]
	s.confirmResume(v, tk, w)
	if w.phase != pendingResume || !w.record.Approved || len(s.App.Runtimes.List()) != 0 {
		t.Errorf("sent before the reset: %+v", w)
	}
	stored, err := s.App.LoadRecovery()
	if err != nil || len(stored.Turns) != 1 {
		t.Errorf("stored %+v %v", stored, err)
	} else {
		for _, r := range stored.Turns {
			if !s.autoAllowed(&turnWatch{record: r}) {
				t.Errorf("consent lost: %+v", r)
			}
		}
	}
	w.due = time.Now().Add(-time.Second)
	s.resumeDue(v, tk, w)
	s.mu.Unlock()
	awaitWatch(t, s, tk, func(n *turnWatch) bool { return n != w && n.phase == observing && !n.record.Approved })
}

// Without a word from the user the reset is announced, once.
func TestRecoveryUnconfirmedLimitAnnounced(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	e := startedTurn(s, v, tk)
	e.tool(s, "1", "bash", `{"command":"make deploy"}`, "", false)
	limitEnd(e, s, "usage limit, try again in 2 hours")
	s.mu.Lock()
	tk.meta.Unread = false
	w := s.recovery.turns[tk]
	w.due = time.Now().Add(-time.Second)
	s.watchTurns(time.Now(), true, nil)
	s.watchTurns(time.Now(), true, nil)
	if !tk.meta.Unread || w.phase != awaitingConsent || len(s.App.Runtimes.List()) != 0 {
		t.Errorf("%+v", w)
	}
	s.mu.Unlock()
	announced := func() (n int) {
		for _, a := range s.App.RecentAlerts() {
			if strings.Contains(a.Message, "用量已重置") {
				n++
			}
		}
		return n
	}
	for until := time.Now().Add(5 * time.Second); announced() == 0 && time.Now().Before(until); {
		time.Sleep(10 * time.Millisecond)
	}
	if n := announced(); n != 1 {
		t.Errorf("announced %d times", n)
	}
}

// A limit that answers "retry after 1 s" for ever is asked less and less
// often, then not at all.
func TestRecoveryLimitRepeatsBounded(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	e := startedTurn(s, v, tk)
	last := time.Duration(0)
	for i := 1; i <= maxLimitRepeats+1; i++ {
		limitEnd(e, s, "429 Retry-After: 1")
		s.mu.Lock()
		w := s.recovery.turns[tk]
		wait, phase, note := time.Until(w.due), w.phase, w.note
		// As submitResume leaves it, with the turn then starting.
		w.detach()
		w.phase = submittingResume
		s.mu.Unlock()
		if i > maxLimitRepeats {
			if phase != awaitingConsent || !strings.Contains(note, "已暂停") {
				t.Fatalf("still continues after %d: %q", i, note)
			}
			return
		}
		if phase != pendingResume || i > 1 && (wait < 50*time.Second || wait < last) {
			t.Fatalf("attempt %d: phase %d after %v", i, phase, wait)
		}
		last = wait
		e.status(s, "running")
		s.mu.Lock()
		n := s.recovery.turns[tk].record.LimitFailures
		s.mu.Unlock()
		if n != i {
			t.Fatalf("count %d after %d", n, i)
		}
	}
}

func TestRecoveryCountStartsOverAfterWork(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	e := startedTurn(s, v, tk)
	s.mu.Lock()
	w := s.recovery.turns[tk]
	w.record.LimitFailures = maxLimitRepeats
	w.began = time.Now().Add(-workedLongEnough)
	s.mu.Unlock()
	limitEnd(e, s, "usage limit, try again in 2 hours")
	s.mu.Lock()
	defer s.mu.Unlock()
	if w.phase != pendingResume || w.record.LimitFailures != 1 {
		t.Fatalf("%+v", w)
	}
}

// What is saved for a restart follows the step at work.
func TestRecoveryRecordFollowsSteps(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	e := startedTurn(s, v, tk)
	saved := func() (confirm bool) {
		t.Helper()
		st, err := s.App.LoadRecovery()
		if err != nil || len(st.Turns) != 1 {
			t.Fatal(st, err)
		}
		for _, r := range st.Turns {
			confirm = r.Confirm
		}
		return confirm
	}
	e.tool(s, "1", "read", `{"path":"a"}`, "", false)
	if saved() {
		t.Error("reading asks")
	}
	e.tool(s, "2", "write", `{"path":"a"}`, "", false)
	if !saved() {
		t.Error("a write under way does not ask")
	}
	e.emit(s, "tool/result", map[string]any{"message": map[string]any{"toolCallId": "2", "content": []map[string]string{{"type": "text", "text": "ok"}}}})
	s.mu.Lock()
	s.watchTurns(time.Now(), true, nil)
	s.mu.Unlock()
	if saved() {
		t.Error("a finished write still asks")
	}
}

// A turn still running when Alcove quits may start a write before the
// runtime is closed: the next start must ask first.
func TestRecoveryQuitDuringTurnNeedsConfirm(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	startedTurn(s, v, tk)
	s.mu.Lock()
	w := s.recovery.turns[tk]
	if w == nil || w.record.Confirm {
		s.mu.Unlock()
		t.Fatalf("test setup: watch=%+v", w)
	}
	s.quitting.Store(true)
	s.mu.Unlock()
	s.StopRecovery()
	stored, err := s.App.LoadRecovery()
	if err != nil {
		t.Fatal(err)
	}
	r, ok := stored.Turns[v.ws.ID+"\x00"+tk.meta.ID]
	if !ok || !r.Confirm {
		t.Fatalf("quit left the running turn unconfirmed: %+v", stored.Turns)
	}
}

// The executor's plugin registers after the window is up.
func TestRecoveryLateProvider(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	spec, _ := s.App.Runtimes.Provider("recovery-fake")
	if err := s.App.Runtimes.UnregisterProvider(spec.Plugin, spec.Kind); err != nil {
		t.Fatal(err)
	}
	interrupted(t, s, v, tk)
	s.mu.Lock()
	s.watchTurns(time.Now(), true, nil)
	w := s.recovery.turns[tk]
	kept := w != nil && w.phase == pendingResume && len(s.recovery.store.Turns) == 1 && s.resumeBlocked(v, tk) != ""
	s.mu.Unlock()
	if !kept {
		t.Fatalf("record dropped: %+v", w)
	}
	if err := s.App.Runtimes.RegisterProvider(spec); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.watchTurns(time.Now(), true, nil)
	s.mu.Unlock()
	awaitWatch(t, s, tk, func(n *turnWatch) bool { return n != w && n.phase == observing && !tk.starting })
}

func TestRecoveryDamagedStoreStillSupervises(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	dir := s.App.Layout.HostState()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "interrupted-turns.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	startedTurn(s, v, tk)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recovery.turns[tk] == nil || !strings.Contains(s.notice, "已损坏") {
		t.Fatalf("recovery off: %q", s.notice)
	}
}

// A tier changed while the turn waits: it goes on under the new one, after
// the user has said so.
func TestRecoveryPermissionChanged(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	e := startedTurn(s, v, tk)
	limitEnd(e, s, "usage limit, try again in 2 hours")
	s.mu.Lock()
	w := s.recovery.turns[tk]
	s.applyPermission(v, tk, "read-only")
	s.watchTurns(time.Now(), true, nil)
	if w.phase != awaitingConsent || w.record.Permission != "read-only" || !strings.Contains(w.note, "权限") || !s.canResume(v, tk, w) {
		t.Errorf("stuck: %+v", w)
	}
	// Changed again, and confirmed before anything noticed.
	s.applyPermission(v, tk, "workspace")
	w.record.Reset = time.Time{}
	s.confirmResume(v, tk, w)
	s.mu.Unlock()
	awaitWatch(t, s, tk, func(n *turnWatch) bool {
		return n != w && n.phase == observing && n.record.Permission == "" && !tk.starting
	})
}

// Stop while the continuation is on its way: the turn is cancelled once the
// runtime has taken it.
func TestRecoveryStopWhileSubmitting(t *testing.T) {
	s, v, tk := supervisedShell(t, "slowack")
	interrupted(t, s, v, tk)
	wait := func(name string) {
		t.Helper()
		for until := time.Now().Add(12 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(v.ws.Dir, name)); err == nil {
				return
			}
			if time.Now().After(until) {
				t.Fatalf("no %s", name)
			}
		}
	}
	wait("got-prompt")
	s.mu.Lock()
	s.stop(v, tk)
	stopping := tk.stopping
	s.mu.Unlock()
	if !stopping {
		t.Error("stop not shown")
	}
	if err := os.WriteFile(filepath.Join(v.ws.Dir, "ack"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The fake runtime has no bridge to take a cancel: that one was sent
	// shows as the failure to.
	awaited := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return strings.Contains(tk.err, "停不下来")
	}
	for until := time.Now().Add(12 * time.Second); !awaited(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the stop was dropped")
		}
	}
}

// An executor that fails to start is tried again, a bounded number of times.
func TestRecoveryReopenRetries(t *testing.T) {
	s, v, tk := supervisedShell(t, "nostart")
	interrupted(t, s, v, tk)
	for i := 1; i <= maxOpens; i++ {
		awaitWatch(t, s, tk, func(w *turnWatch) bool { return w.phase == pendingResume && w.opens == i })
		s.mu.Lock()
		w := s.recovery.turns[tk]
		if !w.due.After(time.Now()) || !strings.Contains(w.note, "稍后重试") {
			t.Errorf("no backoff: %+v", w)
		}
		w.due = time.Now().Add(-time.Second)
		s.resumeDue(v, tk, w)
		s.mu.Unlock()
	}
	awaitWatch(t, s, tk, func(w *turnWatch) bool { return w.phase == awaitingConsent })
	b, _ := os.ReadFile(filepath.Join(v.ws.Dir, "starts"))
	if n := strings.Count(string(b), "x"); n != maxOpens+1 {
		t.Errorf("started %d times", n)
	}
}

func TestReadOnlyCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"cat a.go":                          true,
		"cd src && rg -n 'a|b' . | head -5": true,
		"sed -n '1,$p' a.go":                true,
		"git status; git diff --stat":       true,
		`find . -name "*.go"`:               true,
		"":                                  false,
		"make":                              false,
		"cat a > b":                         false,
		"cat $(make x)":                     false,
		"cat `make x`":                      false,
		"ls & make x":                       false,
		"ls\nmake x":                        false,
		`echo "$(make x)"`:                  false,
		"find . -exec make {} +":            false,
		"sed -n '1w x' a":                   false,
		"sed -n 1p -i a":                    false,
		"git push":                          false,
		"git diff --output=x":               false,
		"rg --pre ./x y":                    false,
		"X=1 cat a":                         false,
		"cat 'a":                            false,
	} {
		if got := readOnlyCommand(cmd); got != want {
			t.Errorf("%q: %t", cmd, got)
		}
	}
}

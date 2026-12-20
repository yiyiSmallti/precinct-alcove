package shell

import (
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Every condition alone keeps a task awake; with none it may sleep.
func TestHibernateHold(t *testing.T) {
	idle := hibernateFacts{terminal: true, alive: true, resumable: true}
	if got := idle.hold(); got != "" {
		t.Fatalf("idle terminal held: %q", got)
	}
	if got := (hibernateFacts{}).hold(); got != "" {
		t.Fatalf("idle conversation held: %q", got)
	}
	for want, change := range map[string]func(*hibernateFacts){
		"hibernated":    func(f *hibernateFacts) { f.hibernated = true },
		"keep-awake":    func(f *hibernateFacts) { f.keepAwake = true },
		"managed":       func(f *hibernateFacts) { f.managed = true },
		"busy":          func(f *hibernateFacts) { f.busy = true },
		"waiting":       func(f *hibernateFacts) { f.waiting = true },
		"shown":         func(f *hibernateFacts) { f.shown = true },
		"orchestrated":  func(f *hibernateFacts) { f.orchestrated = true },
		"queued":        func(f *hibernateFacts) { f.queued = true },
		"not-running":   func(f *hibernateFacts) { f.alive = false },
		"not-resumable": func(f *hibernateFacts) { f.resumable = false },
	} {
		f := idle
		change(&f)
		if got := f.hold(); got != want {
			t.Errorf("%s: hold %q", want, got)
		}
	}
}

func TestHibernateTiming(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		from  time.Time
		after time.Duration
		due   bool
	}{
		{now.Add(-30 * time.Minute), 30 * time.Minute, true},
		{now.Add(-29 * time.Minute), 30 * time.Minute, false},
		{now.Add(-5 * time.Hour), 0, false}, // off
		{time.Time{}, time.Minute, false},   // never seen idle
	} {
		if got := hibernateDue(c.from, now, c.after); got != c.due {
			t.Errorf("%v after %v: due %v", now.Sub(c.from), c.after, got)
		}
	}
	for m, want := range map[int]time.Duration{0: 30 * time.Minute, 15: 15 * time.Minute, 240: 4 * time.Hour, app.IdleNever: 0} {
		if got := hibernateMinutes(m); got != want {
			t.Errorf("%d minutes: %v", m, got)
		}
	}
}

func TestTermResumable(t *testing.T) {
	for _, c := range []struct {
		m   *tasks.Terminal
		acp bool
		ok  bool
	}{
		{&tasks.Terminal{Program: termsess.Claude, AgentSession: "5f0c3d"}, false, true},
		{&tasks.Terminal{Program: termsess.Codex, AgentSession: "5f0c3d"}, false, true},
		{&tasks.Terminal{Program: termsess.Claude}, false, false},
		{&tasks.Terminal{Program: termsess.Shell, AgentSession: "5f0c3d"}, false, false},
		{&tasks.Terminal{Program: "aider", AgentSession: "5f0c3d"}, false, false},
		{&tasks.Terminal{Program: "aider", AgentSession: "5f0c3d"}, true, true},
		{nil, false, false},
	} {
		if got := termResumable(c.m, c.acp); got != c.ok {
			t.Errorf("%+v acp %v: %v", c.m, c.acp, got)
		}
	}
}

// hibernateHooks records what hibernation does to terminal agents.
type hibernateHooks struct {
	hung    []string
	resumed []string // the first message of each
}

func useHibernateHooks(t *testing.T) *hibernateHooks {
	h := &hibernateHooks{}
	hibernateHangUp = func(_ *Shell, _ *wsView, tk *taskView) {
		h.hung = append(h.hung, tk.meta.ID)
		tk.term.term.Close()
		tk.term.term = nil
		tk.meta.Terminal.Exited = true
	}
	hibernateResume = func(_ *Shell, _ *wsView, tk *taskView, first string) {
		h.resumed = append(h.resumed, first)
		tk.term.launching = true
	}
	t.Cleanup(func() { hibernateHangUp, hibernateResume = nil, nil })
	return h
}

// liveTerminal adds a terminal agent whose program runs. Called under s.mu.
func liveTerminal(t *testing.T, s *Shell, v *wsView, id string, m tasks.Terminal) *taskView {
	t.Helper()
	term, err := vterm.New(vterm.Options{Conn: &replay{data: []byte("hi"), done: make(chan struct{})}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	tk := s.addTask(v, tasks.Task{ID: id, Title: id, Runtime: tasks.RuntimeTerminal, Terminal: &m})
	tk.term = &termState{term: term, exited: term.Done, marks: &termmarks.Book{}, rec: &termsess.Records{Dir: t.TempDir()}, conv: termsess.NewConversation(m.Program)}
	return tk
}

// An idle terminal agent sleeps once the minutes set have passed, says 已休眠
// with when on hover, and resumes its session with the message sent to it.
func TestHibernateTerminalAgent(t *testing.T) {
	s, _ := newShell(t)
	h := useHibernateHooks(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	tk := liveTerminal(t, s, v, "term-idle", tasks.Terminal{Program: termsess.Claude, AgentSession: "5f0c3d"})
	v.current = ""
	s.mu.Unlock()
	s.saves.pending.Wait()

	now := time.Now().Add(time.Minute)
	s.mu.Lock()
	s.hibernateSweep(now, nil, true)
	if len(h.hung) != 0 || tk.idleFrom != now {
		s.mu.Unlock()
		t.Fatalf("slept at once: %v, idle from %v", h.hung, tk.idleFrom)
	}
	s.hibernateSweep(now.Add(29*time.Minute), nil, true)
	if len(h.hung) != 0 {
		s.mu.Unlock()
		t.Fatal("slept before 30 minutes")
	}
	at := now.Add(30 * time.Minute)
	s.hibernateSweep(at, nil, true)
	if len(h.hung) != 1 || !tk.meta.Placement.Hibernated.Equal(at) {
		s.mu.Unlock()
		t.Fatalf("not asleep: %v %v", h.hung, tk.meta.Placement)
	}
	if m, word := s.termStatus(v, tk); m != markRest || word != wordHibernated {
		t.Errorf("status %v %q", m, word)
	}
	if tip := stateTip(tk, "x"); tip == "x" {
		t.Error("no hover note")
	}
	// Asleep, it is not hung up again.
	s.hibernateSweep(at.Add(time.Hour), nil, true)
	if len(h.hung) != 1 {
		t.Errorf("hung up twice: %v", h.hung)
	}
	// A message wakes it: the program resumes and takes it.
	s.terminalSend(v, tk, "接着做")
	if len(h.resumed) != 1 || h.resumed[0] != "接着做" || !tk.meta.Placement.Hibernated.IsZero() {
		t.Errorf("not resumed with the message: %v %v", h.resumed, tk.meta.Placement)
	}
	s.mu.Unlock()
	s.saves.pending.Wait()
	if m, _ := s.App.Tasks.Get("w1", "term-idle"); !m.Placement.Hibernated.IsZero() {
		t.Errorf("stored asleep: %+v", m.Placement)
	}
}

// Opening a sleeping task resumes it; one awake is left alone.
func TestHibernateWakeOnOpen(t *testing.T) {
	s, tt := newShell(t)
	h := useHibernateHooks(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	tk := liveTerminal(t, s, v, "term-open", tasks.Terminal{Program: termsess.Claude, AgentSession: "5f0c3d"})
	v.current = ""
	s.mu.Unlock()
	s.saves.pending.Wait()
	s.mu.Lock()
	s.hibernateSweep(time.Now().Add(time.Minute), nil, true)
	s.hibernateSweep(time.Now().Add(time.Hour), nil, true)
	if len(h.hung) != 1 {
		s.mu.Unlock()
		t.Fatalf("not asleep: %v", h.hung)
	}
	s.mu.Unlock()
	s.saves.pending.Wait()
	s.mu.Lock()
	s.openTask(v, "term-open")
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	if len(h.resumed) != 1 || h.resumed[0] != "" || !tk.meta.Placement.Hibernated.IsZero() {
		s.mu.Unlock()
		t.Fatalf("opening did not resume: %v %+v", h.resumed, tk.meta.Placement)
	}
	s.mu.Unlock()
	// Once its program runs again, nothing more is resumed.
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(h.resumed) != 1 {
		t.Fatalf("resumed again: %v", h.resumed)
	}
}

// What keeps a terminal agent awake, each on its own.
func TestHibernateSkips(t *testing.T) {
	s, _ := newShell(t)
	h := useHibernateHooks(t)
	v := taskPage(t, s, t.TempDir())
	claude := tasks.Terminal{Program: termsess.Claude, AgentSession: "5f0c3d"}
	s.mu.Lock()
	defer s.mu.Unlock()
	cases := map[string]func(tk *taskView) (held map[string]bool, known bool){
		"shell": nil, // no session to resume
		"no-session": func(tk *taskView) (map[string]bool, bool) {
			tk.meta.Terminal.AgentSession = ""
			return nil, true
		},
		"worker": func(tk *taskView) (map[string]bool, bool) {
			return map[string]bool{tk.meta.ID: true}, true
		},
		"unknown-orchestration": func(*taskView) (map[string]bool, bool) { return nil, false },
		"keep-awake": func(tk *taskView) (map[string]bool, bool) {
			tk.meta.Placement.KeepAwake = true
			return nil, true
		},
		"running": func(tk *taskView) (map[string]bool, bool) {
			tk.session.Status = "running"
			return nil, true
		},
		"asks-in-terminal": func(tk *taskView) (map[string]bool, bool) {
			tk.term.needsTerminal = true
			return nil, true
		},
		"plugin": func(tk *taskView) (map[string]bool, bool) {
			tk.meta.Source = "@precinct/daily"
			return nil, true
		},
	}
	for id, set := range cases {
		m := claude
		if id == "shell" {
			m = tasks.Terminal{Program: termsess.Shell}
		}
		tk := liveTerminal(t, s, v, id, m)
		var held map[string]bool
		known := true
		if set != nil {
			held, known = set(tk)
		}
		now := time.Now().Add(time.Minute)
		for _, at := range []time.Time{now, now.Add(time.Hour), now.Add(48 * time.Hour)} {
			// Only this task varies: the others are already decided.
			for _, other := range v.tasks {
				if other != tk {
					other.meta.Placement.KeepAwake = true
				}
			}
			s.hibernateSweep(at, held, known)
		}
		if len(h.hung) != 0 {
			t.Fatalf("%s slept: %v", id, h.hung)
		}
	}
	// Shown on the screen.
	tk := liveTerminal(t, s, v, "shown", claude)
	for _, other := range v.tasks {
		other.meta.Placement.KeepAwake = other != tk
	}
	s.page, v.current = pageWS+v.ws.ID, "shown"
	s.hibernateSweep(time.Now().Add(time.Minute), nil, true)
	s.hibernateSweep(time.Now().Add(time.Hour), nil, true)
	if len(h.hung) != 0 {
		t.Fatalf("shown task slept: %v", h.hung)
	}
	// Off in the settings.
	v.current = ""
	s.settings.Chat.HibernateMinutes = app.IdleNever
	s.hibernateSweep(time.Now().Add(2*time.Hour), nil, true)
	if len(h.hung) != 0 {
		t.Fatalf("slept with hibernation off: %v", h.hung)
	}
	s.settings.Chat.HibernateMinutes = 0
	s.hibernateSweep(time.Now().Add(3*time.Hour), nil, true)
	if len(h.hung) != 1 {
		t.Fatalf("idle task did not sleep: %v", h.hung)
	}
}

// A conversation sleeps only by its own runtime: with none up, it stays as
// it is. Marked asleep, it says 已休眠, and a message wakes it.
func TestHibernateConversation(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: "chat-idle", Title: "整理记录"})
	v.current = ""
	refs := s.hibernateSweep(time.Now().Add(time.Minute), nil, true)
	refs = append(refs, s.hibernateSweep(time.Now().Add(time.Hour), nil, true)...)
	if len(refs) != 1 || refs[0].ID != "chat-idle" {
		s.mu.Unlock()
		t.Fatalf("due conversations: %v", refs)
	}
	tk.queued = append(tk.queued, queuedMsg{})
	if refs := s.hibernateSweep(time.Now().Add(2*time.Hour), nil, true); len(refs) != 0 {
		t.Errorf("queued conversation due: %v", refs)
	}
	tk.queued = nil
	s.mu.Unlock()
	s.saves.pending.Wait()

	// No runtime of its own up: nothing to stop, nothing marked.
	s.hibernateChat(tasks.Ref{Workspace: "w1", ID: "chat-idle"}, time.Now(), nil, true)
	s.mu.Lock()
	if !tk.meta.Placement.Hibernated.IsZero() {
		t.Errorf("marked asleep without a runtime: %+v", tk.meta.Placement)
	}
	at := time.Now()
	s.setHibernated(v, tk, at)
	tk.session.Entries = nil
	if st, ok := s.statusOf(v, tk); !ok || st.word != wordHibernated {
		t.Errorf("status %+v", st)
	}
	if s.wakeTask(v, tk, "继续") {
		t.Error("a conversation took the message itself")
	}
	if !tk.meta.Placement.Hibernated.IsZero() {
		t.Error("still asleep")
	}
	s.mu.Unlock()
}

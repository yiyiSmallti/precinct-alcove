package shell

// Terminal sessions in the session ledger (Charter ADR 0013 §9, S5): in an
// organization workspace whose owner exports sessions, a terminal session's
// conversation goes to the record of its repository sessionId, the one a
// task it is turned into (or opened from) shares, so the repository sees
// one conversation with one gap-free seq.
//
// Ways this can go wrong, and what guards against each:
//   - a resumed agent session's transcript replays turns the ledger
//     already has (the task's, this session's earlier runs): entries up to
//     the transcript's size at launch are taken as exported (ledgerFrom);
//   - a turn is exported half done, then revised line by line: entries go
//     between turns, the finished prefix only, the rest once the program
//     ended;
//   - an approval answered in the terminal is uploaded as unknown, then
//     contradicted: it is written once its outcome is known (termDecide);
//   - ledger events land out of order (an approval before the entries it
//     followed, the end before the last entries): every write goes through
//     one queue, in the order the window made them;
//   - a plain shell or an unreadable transcript uploads its scrollback:
//     neither has entries; only the manifest and the folder's diff at the
//     end go up.

import (
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// ledgerQueue runs writes one at a time, in the order they were queued,
// off the UI thread.
type ledgerQueue struct {
	mu   sync.Mutex
	q    []func()
	busy bool
}

// ledgerWrite queues a session-ledger write of a terminal session, counted
// in the saves HangUpTerminals waits for before Alcove quits.
func (s *Shell) ledgerWrite(write func()) {
	s.saves.pending.Add(1)
	l := &s.ledger
	l.mu.Lock()
	l.q = append(l.q, write)
	if l.busy {
		l.mu.Unlock()
		return
	}
	l.busy = true
	l.mu.Unlock()
	go func() {
		for {
			l.mu.Lock()
			if len(l.q) == 0 {
				l.busy = false
				l.mu.Unlock()
				return
			}
			next := l.q[0]
			l.q = l.q[1:]
			l.mu.Unlock()
			next()
			s.saves.pending.Done()
		}
	}()
}

// exportsTerminal reports whether tk's workspace may export at all; the
// App checks the owner's capability with each write.
func (s *Shell) exportsTerminal(v *wsView, tk *taskView) bool {
	return s.App != nil && tk.term != nil && v.ws.OwnerName() != workspace.Personal
}

// ledgerMeta is what the ledger records of a terminal session.
func (s *Shell) ledgerMeta(v *wsView, tk *taskView) sessexport.Meta {
	t := tk.meta.Terminal
	m := sessexport.Meta{SessionID: t.RepoSession, Runtime: t.Program, Title: tk.meta.Title, Kind: "terminal", AgentSession: t.AgentSession}
	if t.Program == termsess.Shell {
		m.Kind = "shell"
	}
	if wt := tk.meta.Worktree; wt != nil {
		m.Worktree, m.Branch, m.Base = wt.Name, wt.Branch, wt.Base
	}
	return m
}

// exportTerminalStart makes or takes over the session's record as its
// program starts.
func (s *Shell) exportTerminalStart(v *wsView, tk *taskView) {
	if !s.exportsTerminal(v, tk) {
		return
	}
	ws, task, m := v.ws.ID, tk.meta.ID, s.ledgerMeta(v, tk)
	s.ledgerWrite(func() { s.App.ExportTerminalStart(ws, task, m) })
}

// exportTerminal hands the ledger the conversation's entries that are this
// session's own (from ledgerFrom): between turns, the finished ones; once
// the program ended, all.
func (s *Shell) exportTerminal(v *wsView, tk *taskView) {
	ts := tk.term
	if !s.exportsTerminal(v, tk) {
		return
	}
	live := ts.term != nil
	if tk.meta.Terminal.Program == termsess.Shell {
		// No conversation: a command it ran ended (its end writes the
		// last status itself).
		if live && !tk.session.Running() {
			ws, task := v.ws.ID, tk.meta.ID
			s.ledgerWrite(func() { s.App.ExportTerminalStatus(ws, task, sessexport.StatusIdle) })
		}
		return
	}
	if !ts.ledgerReady {
		return
	}
	if live && tk.session.Running() {
		return // at the turn's end
	}
	from := min(ts.ledgerFrom, len(ts.conv.Entries))
	var entries []events.Entry
	for _, e := range ts.conv.Entries[from:] {
		if live && (e.Streaming || e.Kind == events.Tool && !e.Done) {
			break // keep indexes stable: only the finished prefix
		}
		c := *e
		c.AgentEntries, c.AgentSeq = nil, 0 // the export ledger contains the summary only
		c.Key, c.Streaming = "", false
		entries = append(entries, c)
	}
	ws, task, m := v.ws.ID, tk.meta.ID, s.ledgerMeta(v, tk)
	if len(entries) == 0 {
		// A turn that added nothing still ended.
		s.ledgerWrite(func() { s.App.ExportTerminalStatus(ws, task, sessexport.StatusIdle) })
		return
	}
	s.ledgerWrite(func() { s.App.ExportTerminalEntries(ws, task, from, entries, m, sessexport.StatusIdle) })
}

// exportTerminalRunning records that a turn of the session started.
func (s *Shell) exportTerminalRunning(v *wsView, tk *taskView) {
	if !s.exportsTerminal(v, tk) || tk.term.term == nil {
		return
	}
	ws, task := v.ws.ID, tk.meta.ID
	s.ledgerWrite(func() { s.App.ExportTerminalStatus(ws, task, sessexport.StatusRunning) })
}

// termDecide records a permission decision in the session's
// decisions.jsonl and, in an organization workspace, as an approval event
// of its ledger. One answered in the terminal comes here only once the
// transcript told its outcome (resolvePending), or as unknown when the
// program ended before it did: the event is written once, with the
// outcome it ends up with, not as unknown and then revised. The outcome
// follows within the same turn, so waiting costs the owner nothing, while
// an approval line that was never true would stay in the repository.
func (s *Shell) termDecide(v *wsView, tk *taskView, d termsess.Decision) {
	if d.Time.IsZero() {
		d.Time = time.Now().UTC()
	}
	rec := tk.term.rec
	if !s.exportsTerminal(v, tk) {
		s.termWrite(func() { rec.Decide(d) })
		return
	}
	ws, task, m, reason := v.ws.ID, tk.meta.ID, s.ledgerMeta(v, tk), permissionReason(d.Tool, d.Input)
	if d.SessionID != "" {
		m.SessionID = d.SessionID // the run that asked
	}
	s.ledgerWrite(func() {
		rec.Decide(d)
		s.App.ExportTerminalDecision(ws, task, d, reason, m)
	})
}

// exportTerminalEnd closes this run of the session in the ledger, once its
// program ended and its transcript was read to the end: the last entries;
// for a plain shell or an unreadable transcript, the diff of its folder;
// and, unless a task goes on with the conversation (转成任务, or the task it
// was opened from), its end.
func (s *Shell) exportTerminalEnd(v *wsView, tk *taskView) {
	ts := tk.term
	if !s.exportsTerminal(v, tk) || ts.term != nil || ts.run > 0 && ts.endQueued == ts.run {
		return // a new run started meanwhile, or this one's end is queued
	}
	ts.endQueued = ts.run
	s.exportTerminal(v, tk)
	t := tk.meta.Terminal
	// A shell, or an agent whose transcript gave nothing this session's own
	// (not found, unreadable): the folder's diff since the program started.
	// (Until it was read past what an earlier run left, its entries would
	// be copies: none either.)
	none := !ts.ledgerReady || ts.ledgerFrom >= len(ts.conv.Entries)
	diff := t.Program == termsess.Shell || ts.unreadable != "" || none
	end := s.linkedTask(v, tk) == nil
	status := sessexport.EndStatus(t.Program == termsess.Shell || ts.byAlcove, t.ExitCode)
	ws, task, dir, wt, base, m := v.ws.ID, tk.meta.ID, ts.dir, tk.meta.Worktree, ts.base, s.ledgerMeta(v, tk)
	s.ledgerWrite(func() { s.App.ExportTerminalEnd(ws, task, dir, wt, base, diff, end, status, m) })
}

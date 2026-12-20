package app

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// liveTasks folds the runtimes' events into the conversations of the tasks
// that ran since Alcove started, so that a device that connects (or
// connects again) and the web client see a turn still going on: the saved
// transcript is written when the turn ends. It numbers the events, by which
// a controller joins a conversation it read with the events pushed to it.
//
// The window saves the transcripts of its tasks. Without one (alcove
// --host) nothing else does, so they are saved here.
type liveTasks struct {
	n     atomic.Uint64 // the last event numbered
	mu    sync.Mutex    // taken before a liveTask's
	tasks map[[2]string]*liveTask
}

type liveTask struct {
	mu      sync.Mutex
	ws, id  string
	session *events.Session
	runtime string
	kind    string    // the runtime's
	last    uint64    // the number of the last event folded
	at      time.Time // when it came
	dropped bool
}

// maxIdleLive bounds the conversations kept once their turn ended; the
// saved transcript has those let go.
const maxIdleLive = 32

// fileTimeStep is how far a file's time may lag the clock: Linux stamps files
// with the last timer tick, so one written after an event can look older.
const fileTimeStep = 20 * time.Millisecond

func liveSession(id string) bool {
	return strings.HasPrefix(id, "chat-") || strings.HasPrefix(id, "task-") || strings.HasPrefix(id, "main-")
}

func (t *liveTask) busy() bool { return t.session.Running() || t.session.AgentsRunning() > 0 }

// savedSince is the saved transcript when it was written after the last
// event folded and has all of them. The window marks some messages and puts
// a terminal's turns in as it saves; what it saved is then the better one.
func (t *liveTask) savedSince(a *App) (events.Snapshot, bool) {
	var snap events.Snapshot
	at, err := a.Tasks.TranscriptTime(t.ws, t.id)
	if err != nil || t.at.Sub(at) > fileTimeStep {
		return snap, false
	}
	if err := a.Tasks.LoadTranscript(t.ws, t.id, &snap); err != nil {
		return snap, false
	}
	have := t.session.Snapshot()
	if snap.SeqSource != have.SeqSource {
		return snap, at.After(t.at)
	}
	return snap, snap.Seq >= have.Seq
}

func (t *liveTask) save(a *App) {
	if a.OnEvent != nil || t.dropped {
		return // the window saves it
	}
	if _, ok := a.Tasks.Get(t.ws, t.id); ok {
		_ = a.Tasks.SaveTranscript(t.ws, t.id, t.session.Snapshot())
	}
}

// fold takes one event of a runtime in and returns its number.
func (l *liveTasks) fold(a *App, ws, runtimeID string, e alrt.Event) uint64 {
	if ws == "" {
		return l.n.Add(1)
	}
	sid := events.SessionOf(e.Params)
	if !liveSession(sid) {
		// A subagent's: the task that started it takes it.
		for _, t := range l.of(ws) {
			t.mu.Lock()
			if !t.dropped && t.session.Apply(e.Method, e.Params) {
				t.last, t.at = l.n.Add(1), time.Now()
				n := t.last
				if e.Method == "subagent.finished" {
					t.save(a)
				}
				t.mu.Unlock()
				return n
			}
			t.mu.Unlock()
		}
		return l.n.Add(1)
	}
	t := l.task(a, ws, sid)
	defer t.mu.Unlock()
	if !t.busy() && t.last != 0 {
		if snap, ok := t.savedSince(a); ok {
			t.session.Restore(snap)
		}
	}
	// Tool output comes on a connection of its own: what is late from a
	// retired process must not move the conversation back to it.
	if e.Method == "session.live" && t.runtime != "" && t.runtime != runtimeID {
		return l.n.Add(1)
	}
	if t.runtime != runtimeID {
		t.runtime, t.kind = runtimeID, a.liveKind(ws, sid, runtimeID)
	}
	switch t.kind {
	case "codex", "codex-native", "claude-code", "claude-code-native", "pi":
		// They number their events anew in each process.
		t.session.BindProcess(runtimeID)
	}
	t.session.CodexStepOffset = t.kind == "codex" || t.kind == "codex-native"
	was := t.session.Running()
	applied := t.session.Apply(e.Method, e.Params)
	t.last, t.at = l.n.Add(1), time.Now()
	// At the end of the turn, and for what comes after it (a title).
	if applied && !t.session.Running() && (was || e.Method == "session.event") {
		t.save(a)
	}
	return t.last
}

// exited settles the conversations whose runtime is gone, as the window
// does, and returns the number of that.
func (l *liveTasks) exited(a *App, runtimeID, why string) uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	var held []*liveTask
	for _, t := range l.tasks {
		t.mu.Lock()
		if t.runtime != runtimeID {
			t.mu.Unlock()
			continue
		}
		held = append(held, t)
	}
	n := l.n.Add(1)
	for _, t := range held {
		changed := t.session.Exited()
		if t.session.Running() {
			t.session.Interrupt(why)
			changed = true
		}
		t.last = n
		if changed {
			t.at = time.Now()
			t.save(a)
		}
		t.mu.Unlock()
	}
	return n
}

// of lists the tasks of a workspace.
func (l *liveTasks) of(ws string) []*liveTask {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []*liveTask
	for _, t := range l.tasks {
		if t.ws == ws {
			out = append(out, t)
		}
	}
	return out
}

// task is the conversation of a task, locked, read back when it was saved.
func (l *liveTasks) task(a *App, ws, id string) *liveTask {
	key := [2]string{ws, id}
	l.mu.Lock()
	if t := l.tasks[key]; t != nil {
		t.mu.Lock()
		l.mu.Unlock()
		return t
	}
	l.trim(a)
	if l.tasks == nil {
		l.tasks = map[[2]string]*liveTask{}
	}
	t := &liveTask{ws: ws, id: id, session: events.NewSession(id)}
	t.mu.Lock()
	l.tasks[key] = t
	l.mu.Unlock()
	var snap events.Snapshot
	if a.Tasks.LoadTranscript(ws, id, &snap) == nil {
		t.session.Restore(snap)
	}
	return t
}

// trim lets go of the conversation longest without an event when there are
// many, if its turn ended and it is saved. The caller holds l.mu.
func (l *liveTasks) trim(a *App) {
	if len(l.tasks) < maxIdleLive {
		return
	}
	type idle struct {
		key [2]string
		t   *liveTask
		at  time.Time
	}
	var list []idle
	for key, t := range l.tasks {
		if t.mu.TryLock() {
			if !t.busy() {
				list = append(list, idle{key, t, t.at})
			}
			t.mu.Unlock()
		}
	}
	slices.SortFunc(list, func(x, y idle) int { return x.at.Compare(y.at) })
	for _, i := range list {
		i.t.mu.Lock()
		_, saved := i.t.savedSince(a)
		saved = saved && !i.t.busy()
		i.t.dropped = saved
		i.t.mu.Unlock()
		if saved {
			delete(l.tasks, i.key)
			if len(l.tasks) < maxIdleLive {
				return
			}
		}
	}
}

// drop forgets a removed task, or with id "" a removed workspace's.
func (l *liveTasks) drop(ws, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, t := range l.tasks {
		if key[0] == ws && (id == "" || key[1] == id) {
			t.mu.Lock()
			t.dropped = true
			t.mu.Unlock()
			delete(l.tasks, key)
		}
	}
}

// liveKind is the kind of runtime a task's events come from.
func (a *App) liveKind(ws, id, runtimeID string) string {
	if saved, ok := a.Tasks.Get(ws, id); ok {
		return saved.RuntimeKind()
	}
	if p := a.Runtimes.ByID(runtimeID); p != nil {
		return alrt.NormalizeKind(p.Spec.Kind)
	}
	return ""
}

// liveTranscript is a task's conversation as it is now, and the number of
// the last event in it.
func (a *App) liveTranscript(ws, id string) mesh.TranscriptResponse {
	l := &a.live
	l.mu.Lock()
	t := l.tasks[[2]string{ws, id}]
	if t == nil {
		// None of its events was folded up to here; a later one is numbered
		// higher.
		out := mesh.TranscriptResponse{Through: l.n.Load(), Status: "idle"}
		l.mu.Unlock()
		if a.taskRunning(id) {
			out.Status = "running"
		}
		out.Found = a.Tasks.LoadTranscript(ws, id, &out.Snapshot) == nil
		return out
	}
	t.mu.Lock()
	l.mu.Unlock()
	defer t.mu.Unlock()
	out := mesh.TranscriptResponse{Through: t.last, RuntimeID: t.runtime, Status: "idle", Found: true}
	if t.session.Running() {
		out.Status = "running"
	}
	if !t.busy() {
		if snap, ok := t.savedSince(a); ok {
			out.Snapshot = snap
			return out
		}
	}
	out.Snapshot = t.session.LiveSnapshot()
	return out
}

// taskRunning reports whether a runtime has a turn of the task in progress.
func (a *App) taskRunning(id string) bool {
	return slices.ContainsFunc(a.RunningRuntimes(), func(p alrt.Info) bool { return slices.Contains(p.Running, id) })
}

// runningTasks tells which tasks have a turn in progress, as of now.
func (a *App) runningTasks() func(ws, id string) bool {
	busy := map[string]bool{}
	for _, p := range a.RunningRuntimes() {
		for _, id := range p.Running {
			busy[id] = true
		}
	}
	return func(ws, id string) bool {
		l := &a.live
		l.mu.Lock()
		t := l.tasks[[2]string{ws, id}]
		l.mu.Unlock()
		if t == nil {
			return busy[id]
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.session.Running()
	}
}

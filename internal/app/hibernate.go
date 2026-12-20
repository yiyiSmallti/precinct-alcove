package app

import (
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// Automatic hibernation (the shell's hibernate.go) puts idle tasks to sleep.
// What it asks of the app is whether orchestration still counts on a
// session, and whether a conversation has a runtime of its own to stop.

// OrchestratedSessions are the sessions orchestration still counts on: the
// worker of a dispatch not yet settled, the one that dispatched it, and
// the coordinator of a run with work left. A session handed to another
// device is one too. ok is false when that cannot be read: nothing may
// then be taken for idle.
func (a *App) OrchestratedSessions() (held map[string]bool, ok bool) {
	held = map[string]bool{}
	a.dispatch.mu.Lock()
	for sid := range a.dispatch.out {
		held[sid] = true
	}
	a.dispatch.mu.Unlock()
	v, err := a.orchestrated()
	if err != nil {
		return held, false
	}
	session := func(address string) {
		if sid, found := strings.CutPrefix(address, "session:"); found && sid != "" {
			held[sid] = true
		}
		if !strings.HasPrefix(address, "dispatch:") {
			return
		}
		if d, found := v.dispatch(address); found && d.Job.Session != "" {
			held[d.Job.Session] = true
		}
	}
	for _, d := range v.dispatches {
		if !d.active() {
			continue
		}
		if d.Job.Session != "" {
			held[d.Job.Session] = true
		}
		session(d.Job.By)
	}
	for _, r := range v.runs {
		if r.t.State != sched.Queued {
			continue
		}
		lead := v.leader[r.ID]
		if lead == "" {
			continue
		}
		for _, s := range v.tasks {
			if s.Run != r.ID {
				continue
			}
			if st := v.status(s); st != statusCompleted && st != statusCancelled {
				session(lead)
				break
			}
		}
	}
	return held, true
}

// TaskRuntimeIdle reports whether a conversation has a runtime of its own
// (its worktree's or its layer's) that is up and idle: one that SleepTask
// would stop. Shared runtimes are never the task's to stop.
func (a *App) TaskRuntimeIdle(ref tasks.Ref) bool {
	w, err := a.Workspaces.Find(ref.Workspace)
	if err != nil {
		return false
	}
	t, ok := a.Tasks.Get(w.ID, ref.ID)
	if !ok || t.Source != "" || t.IsTerminal() {
		return false
	}
	name := layerPrefix + t.ID
	if t.Worktree != nil {
		name = t.Worktree.Name
	}
	found := false
	for _, k := range a.Runtimes.Keys() {
		if k.Cwd != w.Dir || k.Worktree != name {
			continue
		}
		p := a.Runtimes.Get(k)
		if p == nil || p.Busy() || p.Pinned() {
			return false
		}
		found = true
	}
	return found
}

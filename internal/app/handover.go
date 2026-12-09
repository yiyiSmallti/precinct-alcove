package app

import (
	"errors"
	"sync"
)

// Handing a task over to the terminal (Charter ADR 0011「在终端里接手」,
// ADR 0014 决定 6): the user resumes a task's agent session in a terminal
// session of their own. Meanwhile the agent session is the terminal's: a
// plugin's input to the task (the coding bot's engine) is refused, not
// queued, and the plugin that started the task hears that it was taken
// over and, later, given back (onTaskHandover), so it can ask the user
// how to go on.

// ErrHeld is why a prompt to a task held by a terminal session is refused.
var ErrHeld = errors.New("这个任务正在终端里人工接手，接手期间不接收输入")

type holds struct {
	mu sync.Mutex
	by map[string]string // workspace + "\x00" + session → terminal session
}

// HeldBy is the terminal session that holds a task's agent session, or "":
// as the shell set it, else as the task record says.
func (a *App) HeldBy(wsID, sessionID string) string {
	a.held.mu.Lock()
	term, ok := a.held.by[wsID+"\x00"+sessionID]
	a.held.mu.Unlock()
	if ok {
		return term
	}
	if t, ok := a.Tasks.Get(wsID, sessionID); ok {
		return t.HeldBy
	}
	return ""
}

// SetHeld records that terminal session term holds the task's agent
// session ("" gives it back) and tells the plugin that started the task.
func (a *App) SetHeld(wsID, sessionID, term string) {
	a.held.mu.Lock()
	if a.held.by == nil {
		a.held.by = map[string]string{}
	}
	was := a.held.by[wsID+"\x00"+sessionID]
	a.held.by[wsID+"\x00"+sessionID] = term
	a.held.mu.Unlock()
	if was == term || (was != "" && term != "") {
		// Held already (the terminal taking over from "-", the hold while
		// the runtime lets go): the plugin knows.
		return
	}
	t, ok := a.Tasks.Get(wsID, sessionID)
	if !ok || t.Source == "" || a.Sidecars == nil {
		return
	}
	state := "terminal"
	if term == "" {
		state = "returned"
	}
	if term == "-" {
		term = ""
	}
	a.Sidecars.NotifyGranted(t.Source, "workspace_task", "onTaskHandover", map[string]any{
		"workspaceId": wsID, "sessionId": sessionID, "state": state, "terminal": term,
	})
}

// ErrHanded is why a prompt to a task handed over to another agent (切换
// Agent 继续) is refused: the new agent works in its folder now.
var ErrHanded = errors.New("这个任务已经切换给别的 Agent 接着做，不再接收输入")

// handedError refuses a prompt to a task that was handed over.
func (a *App) handedError(wsID, sessionID string) error {
	if t, ok := a.Tasks.Get(wsID, sessionID); ok && t.HandedTo != "" {
		return ErrHanded
	}
	return nil
}

// heldError refuses a plugin's prompt to a held task.
func (a *App) heldError(wsID, sessionID string) error {
	if a.HeldBy(wsID, sessionID) == "" {
		return nil
	}
	return ErrHeld
}

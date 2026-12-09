package app

import (
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Terminal sessions (ADR 0014) in the session ledger (Charter ADR 0013 §9,
// S5). The window follows a terminal session's transcript, not a runtime,
// so it hands the ledger what it has: the conversation's entries at each
// turn end, each permission decision once its outcome is known, and at the
// end the diff of the folder of a session whose conversation the ledger
// cannot have (a plain shell, an unreadable transcript). The record is the
// one of Terminal.RepoSession, so a conversation that went terminal ↔ task
// stays one repository session. Personal workspaces export nothing.

// ExportsSessions reports whether the conversations of workspace wsID go
// to the ledger: its owner is an organization plugin that declared
// session_export.
func (a *App) ExportsSessions(wsID string) bool {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return false
	}
	owner := w.OwnerName()
	return owner != workspace.Personal && a.pluginHas(owner, sessionExportCap)
}

// terminalExport runs write, given the owner, when wsID exports, under the
// same guard as the tasks' writes (exportWrite).
func (a *App) terminalExport(wsID string, write func(owner string)) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return
	}
	owner := w.OwnerName()
	if owner == workspace.Personal || !a.pluginHas(owner, sessionExportCap) {
		return
	}
	a.exportWrite(wsID, owner, func() { write(owner) })
}

// ExportTerminalStart makes (or takes over) the record of a terminal
// session as its program starts, so the owner lists it before its first
// turn ends: a plain shell has nothing else until it ends.
func (a *App) ExportTerminalStart(wsID, task string, m sessexport.Meta) {
	a.terminalExport(wsID, func(string) {
		if _, err := a.Export.Ensure(wsID, task, m); err != nil {
			a.pluginLog("host", "warn", "session export: "+err.Error())
		}
	})
}

// ExportTerminalEntries exports a terminal session's finished entries from
// entry index base, as exportFlush does for a task, and tells the owner.
func (a *App) ExportTerminalEntries(wsID, task string, base int, entries []events.Entry, m sessexport.Meta, status string) {
	a.terminalExport(wsID, func(owner string) {
		rec, n, err := a.Export.AppendEntries(wsID, task, base, entries, m, status)
		if err != nil {
			a.pluginLog("host", "warn", "session export: "+err.Error())
			return
		}
		if n > 0 {
			a.notifySession(owner, rec, "turn")
		}
	})
}

// ExportTerminalDecision puts one line of a terminal session's
// decisions.jsonl into its ledger as an approval event (ADR 0013 §3).
func (a *App) ExportTerminalDecision(wsID, task string, d termsess.Decision, reason string, m sessexport.Meta) {
	if d.Time.IsZero() {
		d.Time = time.Now().UTC()
	}
	ev := map[string]any{"type": "approval", "tool": d.Tool, "requestId": d.RequestID, "reason": reason, "outcome": d.Outcome,
		"answeredIn": d.AnsweredIn, "at": d.Time.Format(time.RFC3339Nano)}
	if len(d.Input) > 0 {
		ev["args"] = string(d.Input)
	}
	if d.Device != "" {
		ev["device"] = d.Device
	}
	a.terminalExport(wsID, func(owner string) {
		rec, err := a.Export.AppendEvent(wsID, task, ev, m)
		if err != nil {
			a.pluginLog("host", "warn", "session export: "+err.Error())
			return
		}
		a.notifySession(owner, rec, "approval")
	})
}

// ExportTerminalEnd closes a terminal session's part of the conversation:
// with diff, the folder's changes as an artifact first (wt's base, or the
// folder against HEAD); with end, the conversation is over (no task goes
// on with it) and the owner hears end.
func (a *App) ExportTerminalEnd(wsID, task, dir string, wt *worktree.Info, diff, end bool, m sessexport.Meta) {
	a.terminalExport(wsID, func(owner string) {
		if diff {
			info := wt
			if info == nil {
				info = &worktree.Info{Path: dir, Base: "HEAD"}
			}
			if d, err := worktree.DiffWorktree(info); err != nil {
				a.pluginLog("host", "warn", "session export diff: "+err.Error())
			} else if rec, err := a.Export.AppendEvent(wsID, task, diffEvent(d, info, "end"), m); err != nil {
				a.pluginLog("host", "warn", "session export: "+err.Error())
			} else if !end {
				a.notifySession(owner, rec, "turn")
			}
		}
		if !end {
			return
		}
		rec, ok, err := a.Export.End(wsID, task, sessexport.StatusDone)
		if err != nil || !ok {
			return
		}
		a.notifySession(owner, rec, "end")
	})
}

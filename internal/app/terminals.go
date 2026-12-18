package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termimage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// TerminalHost bridges live terminal sessions (owned by the UI shell) with
// App's remote-control RPCs and snapshots (ADR 0014 phase 3).
type TerminalHost interface {
	RemoteTerminalInfos() []mesh.TerminalSessionInfo
	RemoteTerminalSnapshot(wsID, sessionID string) (events.Snapshot, bool)
	RemoteTerminalSend(ctx context.Context, wsID, sessionID, text string) error
	RemoteTerminalStop(ctx context.Context, wsID, sessionID string) (bool, error)
	RemoteTerminalWatch(ctx context.Context, peerID, wsID, sessionID string, watch bool) (mesh.TerminalWatchResponse, error)
}

// maxTerminalInput bounds one remote.terminal.input: keys and short pastes,
// not files.
const maxTerminalInput = 64 << 10

// TerminalController is a TerminalHost whose sessions another device (a
// window of the resident host, a phone) may type into and open again once
// their program ended, as the window that shows them can.
type TerminalController interface {
	// RemoteTerminalInput writes data, the bytes keys send, to the
	// session's program as typed into its terminal.
	RemoteTerminalInput(wsID, sessionID string, data []byte) error
	// RemoteTerminalResume opens again a session whose program ended, as
	// its 继续 button does.
	RemoteTerminalResume(ctx context.Context, wsID, sessionID string) error
}

// TerminalDir is a terminal session's directory (termsess.Records).
func (a *App) TerminalDir(id string) string {
	return filepath.Join(a.Layout.Root, "terminals", id)
}

// TerminalHook writes the hook script terminal sessions run and returns
// the Node that runs it and its path. Every session runs the same file,
// so that the agent sees the same hook command each time (codex asks the
// user to trust a hook once, by its command). "" when Alcove has no Node:
// the session then runs without hooks.
func (a *App) TerminalHook() (node, file string, err error) {
	node = a.cfg.Node
	if node == "" {
		return "", "", nil
	}
	if _, err := os.Stat(node); err != nil {
		return "", "", nil
	}
	file = filepath.Join(a.Layout.Root, "terminal", "hook.cjs")
	if b, err := os.ReadFile(file); err == nil && bytes.Equal(b, []byte(termsess.HookScript)) {
		return node, file, nil
	}
	if err := fsutil.WriteFile(file, []byte(termsess.HookScript), 0o600); err != nil {
		return "", "", err
	}
	return node, file, nil
}

// TerminalCheck applies the organization's rules to opening a terminal
// session running program in workspace wsID (ADR 0014 决定 7): "" when it
// may open, else why not. A personal workspace may always. The rules and
// their words are orgStartCheck's, with executors.local.enabled ahead of
// them as Manager.Ensure has it.
//
// The session layer of ADR 0015 is not there yet, so while an
// organization's file workspace is read-only no terminal session opens,
// as ADR 0014 first had it; ADR 0015 lifts this for claude and codex once
// sessions get their layer.
func (a *App) TerminalCheck(ctx context.Context, wsID, program string) string {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return err.Error()
	}
	if w.OwnerName() == workspace.Personal {
		return ""
	}
	if !a.localEnabled() {
		return "组织策略关闭了本机执行（executors.local.enabled=false），组织工作区里不能开终端会话"
	}
	owner := w.OwnerName()
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir})
	if err := hooks.Failed[owner]; err != nil {
		a.pluginLog("host", "warn", fmt.Sprintf("workspace %s: %s launch hook failed: %v", w.ID, owner, err))
		return msgOrgHookFailed
	}
	if !hooks.Answered[owner] {
		return msgOrgHookSilent
	}
	env := hooks.EnvBy[owner]
	if why := envValue(env, "PRECINCT_ORG_BLOCKED"); why != "" {
		return orgBlockedWhy(why)
	}
	if envValue(env, "PRECINCT_READ_ONLY") == "1" {
		if !termsess.Rich(program) {
			return readOnlyRefusal(termsess.Title(program))
		}
		return "工作区只读期间暂时不能开终端会话（会话层上线后可以）"
	}
	return ""
}

// TerminalWorkspace is the workspace record of id, for the window's
// terminal sessions.
func (a *App) TerminalWorkspace(id string) (*workspace.Workspace, error) {
	return a.Workspaces.Find(id)
}

// LoadTerminalConversation reads a terminal session's saved conversation.json.
func (a *App) LoadTerminalConversation(id string) (events.Snapshot, bool) {
	var snap events.Snapshot
	b, err := os.ReadFile(filepath.Join(a.TerminalDir(id), termsess.ConversationName))
	if err != nil || json.Unmarshal(b, &snap) != nil {
		return events.Snapshot{}, false
	}
	return snap, true
}

// LoadTerminalHistory reads a terminal session's saved history.vt scrollback.
func (a *App) LoadTerminalHistory(id string) ([]byte, bool) {
	b, err := os.ReadFile(filepath.Join(a.TerminalDir(id), termsess.HistoryName))
	if err != nil || len(b) == 0 {
		return nil, false
	}
	return b, true
}

// BroadcastTerminalUpdate pushes a terminal session's live state (and optional
// updated conversation snapshot) to connected remote controllers.
func (a *App) BroadcastTerminalUpdate(wsID, sessionID string, info mesh.TerminalSessionInfo, snap *events.Snapshot) {
	if a.Mesh == nil {
		return
	}
	a.Mesh.BroadcastNotification(mesh.NotifyTerminalUpdate, mesh.TerminalUpdatePush{
		WorkspaceID: wsID,
		SessionID:   sessionID,
		Info:        info,
		Snapshot:    snap,
	})
}

// BroadcastTerminalStateChanged notifies remote controllers that the terminal
// session list or metadata changed (e.g. created, renamed, exited).
func (a *App) BroadcastTerminalStateChanged(reason string) {
	a.broadcastStateChanged(reason)
}

// NotifyTerminalFrame pushes one Mirror VT frame to a watching remote peer,
// returning false if the peer has no active inbound connection. Images
// stay here: a peer's frames carry the cells only (termimage.StripKitty).
func (a *App) NotifyTerminalFrame(peerID string, frame mesh.TerminalFramePush) bool {
	if a.Mesh == nil {
		return false
	}
	frame.Data = termimage.StripKitty(frame.Data)
	return a.Mesh.NotifyPeer(peerID, mesh.NotifyTerminalFrame, frame)
}

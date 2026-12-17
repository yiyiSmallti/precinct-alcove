package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// What another device may do with panel tasks, diffs and their comments
// (ADR 0019 第 1 期), as the window does: a panel task's buttons go to its
// plugin, a task's diff is read as the diff viewer reads it, comments on it
// are kept and sent as the viewer does (ADR 0018 决定 4), and a task's tier
// is set as its chip sets it.

// Reviews is where the comments on tasks' diffs are kept.
func (a *App) Reviews() review.Store {
	return review.Store{Dir: filepath.Join(a.Layout.Root, "reviews")}
}

// ReviewKey names a task for its comments: a workspace task, or a plugin's
// panel task. The window uses the same names.
func ReviewKey(wsID, taskID, plugin, panelID string) string {
	if plugin != "" {
		return "panel:" + plugin + ":" + panelID
	}
	return "task:" + wsID + ":" + taskID
}

// panelTask is the plugin's pushed task id, if it is on the panel.
func (a *App) panelTask(plugin, id string) (PanelTask, bool) {
	a.panel.mu.Lock()
	defer a.panel.mu.Unlock()
	if t := a.panel.byPlug[plugin][id]; t != nil {
		return *t, true
	}
	return PanelTask{}, false
}

// remotePanelTasks are the plugins' panel rows for a snapshot.
func (a *App) remotePanelTasks() []mesh.PanelTask {
	var out []mesh.PanelTask
	for _, t := range a.PanelTasks() {
		if t.Plugin == BoardPlugin {
			continue // cards travel as Snapshot.Cards
		}
		out = append(out, mesh.PanelTask{PanelTask: t.PanelTask, Plugin: t.Plugin, Offline: t.Offline})
	}
	return out
}

// TaskDiff is a task's changes, as the diff viewer shows them.
func (a *App) TaskDiff(ctx context.Context, req mesh.DiffRequest) (*worktree.Diff, error) {
	if req.Plugin != "" {
		t, ok := a.panelTask(req.Plugin, req.PanelID)
		if !ok {
			return nil, errors.New("任务不在面板上")
		}
		wt := a.PanelTaskWorktree(req.Plugin, t.WorkspaceID, t.Worktree)
		if wt == nil {
			return nil, errors.New("这个任务没在独立副本里跑，没有改动可以对比")
		}
		return a.WorkspaceDiff(t.WorkspaceID, wt)
	}
	meta, ok := a.Tasks.Get(req.WorkspaceID, req.TaskID)
	if !ok {
		return nil, errors.New("任务记录不存在")
	}
	if meta.Worktree != nil {
		return a.WorkspaceDiff(req.WorkspaceID, meta.Worktree)
	}
	if a.LayerStatus(req.WorkspaceID, req.TaskID).Layer != nil {
		return a.LayerDiff(ctx, req.WorkspaceID, req.TaskID)
	}
	return nil, errors.New("这个任务没在独立副本里跑，没有改动可以对比")
}

// reviewList is a task's comments, the sent ones marked when their lines
// changed since.
func (a *App) reviewList(ctx context.Context, req mesh.DiffRequest) ([]review.Comment, error) {
	cs, err := a.Reviews().List(ReviewKey(req.WorkspaceID, req.TaskID, req.Plugin, req.PanelID))
	if err != nil {
		return nil, err
	}
	if d, err := a.TaskDiff(ctx, req); err == nil {
		files := map[string]string{}
		for _, f := range d.Files {
			files[f.Path] = f.Text
		}
		review.Mark(cs, files)
	}
	return cs, nil
}

// reviewSend adds a device's new comments and sends every unsent one as
// one message: to the task's conversation, or to the panel task's plugin.
func (a *App) reviewSend(ctx context.Context, peer mesh.TrustedPeer, req mesh.ReviewSendRequest) ([]review.Comment, error) {
	key := ReviewKey(req.WorkspaceID, req.TaskID, req.Plugin, req.PanelID)
	cs, err := a.Reviews().List(key)
	if err != nil {
		return nil, err
	}
	for _, c := range req.Add {
		if c.ID == "" {
			c.ID = shortRandHex(6)
		}
		c.SentAt, c.At = time.Time{}, time.Now().UTC()
		cs = append(cs, c)
	}
	msg := review.Message(cs)
	if msg == "" {
		return cs, a.Reviews().Save(key, cs)
	}
	if req.Plugin != "" {
		err = a.EditPanelTask(ctx, req.Plugin, req.PanelID, map[string]any{"review": msg})
	} else {
		params, _ := json.Marshal(mesh.TaskSendRequest{WorkspaceID: req.WorkspaceID, SessionID: req.TaskID, Text: msg})
		_, err = a.HandleRemoteRequest(ctx, peer, mesh.MethodTaskSend, params)
	}
	if err != nil {
		a.Reviews().Save(key, cs) // the new comments stay, unsent
		return nil, err
	}
	now := time.Now().UTC()
	for i := range cs {
		if !cs[i].Sent() {
			cs[i].SentAt = now
		}
	}
	return cs, a.Reviews().Save(key, cs)
}

// SetTaskPermission sets a task's tier (ADR 0018); it applies from its
// next turn.
func (a *App) SetTaskPermission(wsID, taskID, tier string) error {
	if tier != "" && tier != permission.Norm(tier) {
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "permission 只能是 " + strings.Join(permission.Tiers, "、") + " 之一"}
	}
	// Saved and sent under the task's lock: two quick changes reach the
	// session in the order they were saved, the last one last.
	mu := a.taskModeLock(wsID, taskID)
	mu.Lock()
	defer mu.Unlock()
	t, ok := a.Tasks.Get(wsID, taskID)
	if !ok {
		return errors.New("任务记录不存在")
	}
	if t.Terminal != nil {
		return errors.New("终端会话不套权限档位")
	}
	t.Permission = permission.Norm(tier)
	if t.Permission == permission.Workspace {
		t.Permission = ""
	}
	t.UpdatedAt = time.Now().UTC()
	if err := a.Tasks.Put(wsID, t); err != nil {
		return err
	}
	if a.cfg.TaskChanged != nil {
		a.cfg.TaskChanged(wsID, taskID)
	}
	// An Index task's session takes the mode at once, mid-turn included,
	// on whichever of the workspace's Index runtimes holds it: one that has
	// not loaded the session ignores it, and one that fails to take it gets
	// the mode with the task's next prompt.
	if alrt.NormalizeKind(t.RuntimeKind()) == alrt.KindIndex {
		if w, err := a.Workspaces.Find(wsID); err == nil {
			for _, info := range a.Runtimes.List() {
				if info.Kind == alrt.KindIndex && info.Cwd == w.Dir {
					if p := a.Runtimes.Get(info.Key); p != nil {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						p.SetPermissionMode(ctx, taskID, permission.Norm(t.Permission))
						cancel()
					}
				}
			}
		}
	}
	return nil
}

// handleADERequest serves the ADR 0019 methods; ok is false for others.
func (a *App) handleADERequest(ctx context.Context, peer mesh.TrustedPeer, method string, params json.RawMessage) (any, bool, error) {
	bad := func(err error) (any, bool, error) {
		return nil, true, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
	}
	switch method {
	case mesh.MethodTaskAction:
		var req mesh.TaskActionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		change := req.Change
		if req.Action != "" {
			// A gate's answer names who gave it (ADR 0016).
			change = map[string]any{"action": req.Action, "by": peer.DeviceName}
		}
		if len(change) == 0 {
			return bad(errors.New("task.action needs action or change"))
		}
		if err := a.EditPanelTask(ctx, req.Plugin, req.ID, change); err != nil {
			return nil, true, err
		}
		return map[string]bool{"ok": true}, true, nil
	case mesh.MethodDiffGet:
		var req mesh.DiffRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		d, err := a.TaskDiff(ctx, req)
		return d, true, err
	case mesh.MethodReviewList:
		var req mesh.DiffRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		cs, err := a.reviewList(ctx, req)
		return map[string]any{"comments": cs}, true, err
	case mesh.MethodReviewSend:
		var req mesh.ReviewSendRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		cs, err := a.reviewSend(ctx, peer, req)
		return map[string]any{"comments": cs}, true, err
	case mesh.MethodTerminalResume:
		var req mesh.TerminalInputRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		tc, ok := a.Terminals.(TerminalController)
		if !ok {
			return nil, true, errors.New("这台设备不能从别的设备打开终端会话")
		}
		if err := tc.RemoteTerminalResume(ctx, req.WorkspaceID, req.SessionID); err != nil {
			return nil, true, err
		}
		return map[string]bool{"ok": true}, true, nil
	case mesh.MethodTerminalInput:
		var req mesh.TerminalInputRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		if req.Clear {
			tc, ok := a.Terminals.(interface {
				RemoteTerminalClear(wsID, sessionID string) error
			})
			if !ok {
				return nil, true, errors.New("这台设备不能从别的设备清空终端")
			}
			return map[string]bool{"ok": true}, true, tc.RemoteTerminalClear(req.WorkspaceID, req.SessionID)
		}
		if len(req.Data) == 0 {
			return map[string]bool{"ok": true}, true, nil
		}
		if len(req.Data) > maxTerminalInput {
			return bad(fmt.Errorf("一次输入不能超过 %d KB", maxTerminalInput>>10))
		}
		tc, ok := a.Terminals.(TerminalController)
		if !ok {
			return nil, true, errors.New("这台设备不能从别的设备输入终端")
		}
		return map[string]bool{"ok": true}, true, tc.RemoteTerminalInput(req.WorkspaceID, req.SessionID, req.Data)
	case mesh.MethodTerminalPorts:
		ht, ok := a.Terminals.(*HostTerminals)
		if !ok {
			return nil, true, errors.New("这台设备的终端会话由窗口开")
		}
		return ht.TerminalPorts(), true, nil
	case mesh.MethodTerminalStart:
		var req mesh.TerminalStartRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		if starter, ok := a.Terminals.(interface {
			RemoteTerminalStart(context.Context, mesh.TerminalStartRequest) (string, error)
		}); ok {
			id, err := starter.RemoteTerminalStart(ctx, req)
			return map[string]string{"sessionId": id}, true, err
		}
		if window, ok := a.Terminals.(interface{ RemoteStartShell(string) (string, error) }); ok && req.Program == "shell" {
			id, err := window.RemoteStartShell(req.WorkspaceID)
			return map[string]string{"sessionId": id}, true, err
		}
		ht, ok := a.Terminals.(*HostTerminals)
		if !ok {
			return nil, true, errors.New("这台设备的终端会话由窗口开")
		}
		id, err := ht.launch(ctx, req.WorkspaceID, req.Program, nil, req.Options, req.WorktreeTaskID)
		if err != nil {
			return nil, true, err
		}
		if req.First != "" {
			w, ferr := a.Workspaces.Find(req.WorkspaceID)
			if ferr != nil {
				return nil, true, ferr
			}
			t, ok := a.Tasks.Get(w.ID, id)
			if !ok {
				return nil, true, errors.New("找不到刚打开的终端会话")
			}
			err = a.sendTerminal(ctx, w, t, mesh.TaskSendRequest{WorkspaceID: w.ID, SessionID: id, Text: req.First, InputKind: "launch"})
		}
		return map[string]string{"sessionId": id}, true, err
	case mesh.MethodPluginSecretSet:
		var req mesh.PluginSecretRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		ref, err := a.SetPluginSecret(req.Plugin, req.Name, req.Value)
		return map[string]string{"ref": ref}, true, err
	case mesh.MethodPluginPrepareFile:
		var req mesh.PluginPrepareRequest
		if err := json.Unmarshal(params, &req); err != nil || req.Path == "" {
			return bad(errors.New("remote.plugin.prepareFile needs path"))
		}
		plan, err := a.PreparePluginSource(ctx, req)
		if err != nil {
			return nil, true, err
		}
		// Checked here, against what this host has installed; installFile
		// installs this very snapshot, by its digest.
		// One kept snapshot per device, named by a token of its own: a new
		// check lets the last one go.
		token := shortRandHex(12)
		a.remotePlans.Lock()
		if a.remotePlans.m == nil {
			a.remotePlans.m, a.remotePlans.by = map[string]*host.Plan{}, map[string]string{}
		}
		if last := a.remotePlans.by[peer.DeviceID]; last != "" {
			if old := a.remotePlans.m[last]; old != nil {
				a.DiscardPlugin(old)
			}
			delete(a.remotePlans.m, last)
		}
		a.remotePlans.m[token], a.remotePlans.by[peer.DeviceID] = plan, token
		a.remotePlans.Unlock()
		return mesh.PluginPrepared{Plan: *plan, Token: token}, true, nil
	case mesh.MethodPluginDiscard:
		var req struct {
			Token string `json:"token"`
		}
		json.Unmarshal(params, &req)
		a.remotePlans.Lock()
		if plan := a.remotePlans.m[req.Token]; plan != nil {
			a.DiscardPlugin(plan)
			delete(a.remotePlans.m, req.Token)
		}
		a.remotePlans.Unlock()
		return map[string]bool{"ok": true}, true, nil
	case mesh.MethodPluginInstallFile:
		var req struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(params, &req); err != nil || req.Token == "" {
			return bad(errors.New("remote.plugin.installFile needs token"))
		}
		a.remotePlans.Lock()
		plan := a.remotePlans.m[req.Token]
		delete(a.remotePlans.m, req.Token)
		a.remotePlans.Unlock()
		if plan == nil {
			return nil, true, errors.New("这个插件包没在宿主上检查过，或已装过")
		}
		if !plan.OK() {
			a.DiscardPlugin(plan)
			return nil, true, fmt.Errorf("插件包检查没通过：%v", plan.Problems)
		}
		rec, err := a.InstallPlugin(ctx, plan)
		if err != nil {
			return nil, true, err
		}
		a.broadcastStateChanged("plugin.installed")
		return map[string]string{"name": rec.Name}, true, nil
	case mesh.MethodUIList:
		r, _ := a.cfg.SidecarUI.(*UIRelay)
		if r == nil {
			return mesh.UIList{Items: []mesh.UIPush{}}, true, nil
		}
		return r.list(), true, nil
	case mesh.MethodPluginUIAction:
		var req mesh.PluginUIActionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		return map[string]bool{"ok": true}, true, a.Sidecars.UIAction(ctx, req.Plugin, req.Contribution, req.Action, req.Payload)
	case mesh.MethodPluginSaveHook:
		var req mesh.PluginSaveHookRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		res, err := a.PluginEditorSave(ctx, req)
		return res, true, err
	case mesh.MethodPluginInbox:
		var req mesh.PluginInboxRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		return map[string]bool{"ok": true}, true, a.Sidecars.InboxInputFiles(ctx, req.Plugin, req.ID, req.Text, req.At, req.Files)
	case mesh.MethodDeepLink:
		var req struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		return map[string]bool{"ok": true}, true, a.Sidecars.DeepLink(ctx, req.URL)
	case mesh.MethodTaskPermissionSet:
		var req mesh.TaskPermissionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return bad(err)
		}
		if err := a.SetTaskPermission(req.WorkspaceID, req.TaskID, req.Permission); err != nil {
			return nil, true, err
		}
		a.broadcastStateChanged("task.permission")
		return map[string]bool{"ok": true}, true, nil
	}
	return nil, false, nil
}

// remotePlanState is the packages windows had the host check, kept on App.
type remotePlanState struct {
	// remotePlans are packages a window had the host check, by digest.
	remotePlans struct {
		sync.Mutex
		m  map[string]*host.Plan
		by map[string]string // device → the token of what it last had checked
	}
}

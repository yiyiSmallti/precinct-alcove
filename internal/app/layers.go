package app

// Session layers (Charter ADR 0015, phase 1): in a workspace folder that is
// not a git repository, each session (a task, a plugin's session) works in
// its own LayerFS branch mounted at its own folder, and what it wrote is
// merged back into the folder at the end of each turn. Write permission of
// an org file workspace only gates that merge back. git repositories keep
// their worktrees; the 最近会话 folder keeps running as it did.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/layers"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// layerPrefix marks a runtime key's worktree name as a session layer.
const layerPrefix = "layer-"

func isLayer(wt *worktree.Info) bool {
	return wt != nil && wt.Branch == "" && strings.HasPrefix(wt.Name, layerPrefix)
}

func (a *App) newLayers() *layers.Manager {
	bin, daemon := a.cfg.LayerFS, ""
	if bin != "" {
		if _, err := os.Stat(bin); err != nil {
			bin = ""
		} else if d := filepath.Join(filepath.Dir(bin), "layerfs-daemon"); fileExists(d) {
			daemon = d
		}
	}
	return &layers.Manager{
		DataDir: a.Layout.Root, Bin: bin, Daemon: daemon, Limits: a.cfg.LayerLimits,
		Gate: a.layerGate,
		Log:  func(level, msg string) { a.pluginLog("layers", level, msg) },
		OnChange: func(wsID, sid string) {
			if a.OnLayers != nil {
				a.OnLayers(wsID, sid)
			}
		},
	}
}

// withoutEnv drops the named variables from a KEY=value list.
func withoutEnv(env []string, names ...string) []string {
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, n := range names {
			if k == n {
				drop = true
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func layerWorkspace(w *workspace.Workspace) layers.Workspace {
	return layers.Workspace{ID: w.ID, Dir: w.Dir, Org: w.OwnerName() != workspace.Personal}
}

// layerPlan says whether sessions of w get layers. use false with a reason
// is a fallback the user is told about (Windows, no LayerFS, too big);
// with none, layers do not apply (a git repository, 最近会话).
func (a *App) layerPlan(w *workspace.Workspace) (use bool, why string) {
	if w.Isolation != nil {
		return false, ""
	}
	if w.Missing() {
		return false, ""
	}
	if d := a.ScratchDir(); d != "" && filepath.Clean(d) == filepath.Clean(w.Dir) {
		return false, ""
	}
	if _, err := worktree.Available(w.Dir); err == nil {
		return false, "" // a git repository: worktrees, as before
	}
	goos := a.Layers.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if a.Layers.Bin == "" && goos != "windows" {
		// No LayerFS shipped with this Alcove (until LayerFS 2.0.0): the
		// feature is off, nothing to tell the user. A shipped one that
		// fails says why.
		return false, ""
	}
	if why := a.Layers.Unavailable(layerWorkspace(w)); why != "" {
		return false, why
	}
	return true, ""
}

// layerEligible is "" when sessions of w run in layers.
func (a *App) layerEligible(w *workspace.Workspace) string {
	use, why := a.layerPlan(w)
	if use {
		return ""
	}
	if why == "" {
		why = "not applicable"
	}
	return why
}

// layerNotes are why a session runs without a layer although its folder
// would have one (the top bar says so).
type layerNotes struct {
	mu sync.Mutex
	m  map[string]string
	// ending marks sessions whose turn-end merge is running; again, that
	// another turn ended meanwhile.
	ending map[string]bool
	again  map[string]bool
	// undoing marks sessions whose 撤销这一轮 runs: no turn starts then.
	undoing map[string]bool
}

// ErrUndoing refuses a prompt while the session's last turn is being undone.
var ErrUndoing = errors.New("正在撤销这个任务的上一轮，撤销完再发")

var notes layerNotes

func (a *App) setLayerNote(wsID, sid, why string) {
	notes.mu.Lock()
	if notes.m == nil {
		notes.m = map[string]string{}
	}
	if why == "" {
		delete(notes.m, wsID+"\x00"+sid)
	} else {
		notes.m[wsID+"\x00"+sid] = why
	}
	notes.mu.Unlock()
	if a.OnLayers != nil {
		a.OnLayers(wsID, sid)
	}
}

// LayerState is what the top bar, the task list and the conflict card show
// of a session's layer.
type LayerState struct {
	// Layer is set when the session runs in a session layer.
	Layer *layers.Session
	// Fallback says why it runs without one although its folder would
	// have one ("" when it does, or layers do not apply).
	Fallback string
}

// LayerStatus is the layer state of a session.
func (a *App) LayerStatus(wsID, sid string) LayerState {
	var st LayerState
	if s, ok := a.Layers.Get(wsID, sid); ok {
		st.Layer = &s
	}
	notes.mu.Lock()
	st.Fallback = notes.m[wsID+"\x00"+sid]
	notes.mu.Unlock()
	return st
}

// OpenSessionRuntime opens the runtime a session runs on: its git
// worktree's when it has one; in a folder that gets session layers, its
// own layer's (opened, and what changed in the folder brought in, first);
// else the workspace's shared runtime. A layer that cannot be opened falls
// back to the shared runtime, read-only in an org workspace without write
// permission, as before layers; LayerStatus says why.
// UsesLayers reports whether a task of the workspace without a worktree
// runs in a session layer of its own (ADR 0015).
func (a *App) UsesLayers(wsID string) bool {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return false
	}
	use, _ := a.layerPlan(w)
	return use
}

func (a *App) OpenSessionRuntime(ctx context.Context, wsID, sid, kind string) (*alrt.Process, error) {
	if task, ok := a.Tasks.Get(wsID, sid); ok {
		if task.PendingWorktree != nil {
			return nil, errPendingCopy
		}
		if task.Worktree != nil {
			return a.OpenTaskRuntime(ctx, wsID, &task)
		}
		kind = task.RuntimeKind()
		ctx = withTask(ctx, &task)
	}
	if p := a.autoProcess(sid); p != nil {
		return p, nil
	}
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil, err
	}
	if err := a.checkBotWorkspace(ctx, w.Dir); err != nil {
		return nil, err
	}
	if w.Isolation != nil {
		ctx = context.WithValue(ctx, isolatedSessionKey{}, sid)
		ctx = context.WithValue(ctx, botExecutorKey{}, true)
		return a.openRuntime(ctx, wsID, kind, nil)
	}
	use, why := a.layerPlan(w)
	notes.mu.Lock()
	undoing := notes.undoing[wsID+"\x00"+sid]
	notes.mu.Unlock()
	if use && undoing {
		return nil, ErrUndoing
	}
	if use {
		release, err := a.spaceUse.acquire(layerUseKey(wsID, sid), false)
		if err != nil {
			return nil, err
		}
		defer release()
		var p *alrt.Process
		if p, err = a.openLayerRuntime(ctx, w, sid, kind); err == nil {
			a.setLayerNote(wsID, sid, "")
			return p, nil
		}
		why = "会话层开不了：" + err.Error()
		a.pluginLog("layers", "warn", fmt.Sprintf("workspace %s session %s: %v", wsID, sid, err))
	}
	if why != "" {
		a.setLayerNote(wsID, sid, why)
	}
	return a.openRuntime(ctx, wsID, kind, nil)
}

func (a *App) openLayerRuntime(ctx context.Context, w *workspace.Workspace, sid, kind string) (*alrt.Process, error) {
	lw := layerWorkspace(w)
	if w.OwnerName() != workspace.Personal {
		// An org layer is mounted only once the owner's launch hook lets
		// the workspace run at all (a key past not_after keeps it off).
		env, why := a.orgHook(ctx, w)
		if why != "" {
			return nil, errors.New(why)
		}
		// The owner delivers the sessions itself (a file Issue's copy of
		// a project workspace): never merged back into the folder.
		lw.Deliver = envValue(env, "PRECINCT_LAYER_DELIVER") == "1"
	}
	s, carrying, err := a.Layers.Open(ctx, lw, sid)
	if err != nil {
		return nil, err
	}
	if carrying != nil {
		ev := map[string]any{"kind": "carry", "from": carrying.From, "result": "carried"}
		if !carrying.Carried {
			ev["result"], ev["message"] = "fresh", carrying.Why
			if len(carrying.Conflicts) > 0 {
				ev["conflicts"] = carrying.Conflicts
			}
			a.pluginLog("layers", "info", fmt.Sprintf("session %s starts from the folder, not %s: %s", sid, carrying.From, carrying.Why))
		}
		a.exportLayer(w.ID, sid, ev)
		if a.OnLayerEvent != nil {
			a.OnLayerEvent(w.ID, sid, ev)
		}
	}
	wt := &worktree.Info{Name: layerPrefix + sid, Path: s.Mount}
	// Whatever tier the runtime was launched at: Index runs every mode on
	// one process, and another executor's key has the tier it could keep to.
	if !a.layerBusy(w, sid) {
		// A new turn: bring in what changed in the folder (带入). A
		// prompt queued on a running turn does not start one.
		if err := a.Layers.TurnStart(ctx, lw, sid); err != nil {
			a.pluginLog("layers", "warn", fmt.Sprintf("bringing %s into session %s: %v", w.Dir, sid, err))
		}
	}
	return a.openRuntime(ctx, w.ID, kind, wt)
}

// orgBlocked asks the owner's launch hook whether an org workspace may run
// at all; "" when it may.
func (a *App) orgBlocked(ctx context.Context, w *workspace.Workspace) string {
	_, why := a.orgHook(ctx, w)
	return why
}

// orgHook is the owner's launch hook answer for an org workspace, and why
// the workspace may not run ("" when it may).
func (a *App) orgHook(ctx context.Context, w *workspace.Workspace) ([]string, string) {
	owner := w.OwnerName()
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir})
	if err := hooks.Failed[owner]; err != nil {
		a.pluginLog("host", "warn", fmt.Sprintf("workspace %s: %s launch hook failed: %v", w.ID, owner, err))
		return nil, msgOrgHookFailed
	}
	if !hooks.Answered[owner] {
		return nil, msgOrgHookSilent
	}
	env := hooks.EnvBy[owner]
	if why := envValue(env, "PRECINCT_ORG_BLOCKED"); why != "" {
		return env, orgBlockedWhy(why)
	}
	return env, ""
}

// layerGate is the merge back's write permission: an org workspace's owner
// hook says read-only while another device or a cloud task holds the
// lease (PRECINCT_LEASE_HOLDER names it when the plugin knows).
func (a *App) layerGate(ctx context.Context, lw layers.Workspace) (bool, string) {
	w, err := a.Workspaces.Find(lw.ID)
	if err != nil {
		return false, ""
	}
	owner := w.OwnerName()
	if owner == workspace.Personal {
		return true, ""
	}
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir})
	if hooks.Failed[owner] != nil || !hooks.Answered[owner] {
		return false, "组织插件"
	}
	env := hooks.EnvBy[owner]
	if envValue(env, "PRECINCT_ORG_BLOCKED") != "" {
		return false, "组织"
	}
	if envValue(env, "PRECINCT_READ_ONLY") == "1" {
		holder := envValue(env, "PRECINCT_LEASE_HOLDER")
		if holder == "" {
			holder = "另一台设备或云端任务"
		}
		return false, holder
	}
	return true, ""
}

// layerEvent ends a layered session's turn when its runtime says the
// session went idle.
func (a *App) layerEvent(runtimeID string, e alrt.Event) {
	if e.Method != "session.status" {
		return
	}
	var st struct {
		SessionID string `json:"sessionId"`
		Status    string `json:"status"`
	}
	if json.Unmarshal(e.Params, &st) != nil || st.Status != "idle" || st.SessionID == "" {
		return
	}
	wsID := a.RuntimeWorkspace(runtimeID)
	if wsID == "" {
		return
	}
	if _, ok := a.Layers.Get(wsID, st.SessionID); ok {
		go a.LayerTurnEnded(wsID, st.SessionID)
	} else if a.Workspaces != nil && a.Sidecars != nil {
		go func() {
			if w, err := a.Workspaces.Find(wsID); err == nil {
				a.notifyWorkspaceIdle(w)
			}
		}()
	}
}

// Notify only the owner, without sending session text or identifiers.
// Layered sessions must finish merging before the owner scans the folder.
func (a *App) notifyWorkspaceIdle(w *workspace.Workspace) {
	if owner := w.OwnerName(); owner != workspace.Personal && a.Sidecars != nil {
		a.Sidecars.NotifyGranted(owner, "workspace_hook", "onWorkspaceEvent", map[string]any{"kind": "idle", "workspace": sidecarView(w)})
	}
}

// LayerTurnEnded merges a layered session's turn back into its folder: a
// task's runtime going idle, or a terminal session's Stop hook (ADR 0014).
// A turn that ends while the previous one's merge runs is merged after it.
func (a *App) LayerTurnEnded(wsID, sid string) {
	k := wsID + "\x00" + sid
	notes.mu.Lock()
	if notes.ending == nil {
		notes.ending, notes.again = map[string]bool{}, map[string]bool{}
	}
	if notes.ending[k] {
		notes.again[k] = true
		notes.mu.Unlock()
		return
	}
	notes.ending[k] = true
	notes.mu.Unlock()
	for {
		a.layerTurnEnd(wsID, sid)
		notes.mu.Lock()
		if !notes.again[k] {
			delete(notes.ending, k)
			notes.mu.Unlock()
			return
		}
		delete(notes.again, k)
		notes.mu.Unlock()
	}
}

func (a *App) layerTurnEnd(wsID, sid string) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	s, err := a.Layers.TurnEnd(ctx, layerWorkspace(w), sid)
	a.layerEventOut(wsID, sid, s, err)
	if err == nil {
		a.notifyWorkspaceIdle(w)
	}
}

// layerEventOut records each merge outcome of a layered session (wsID, the
// task id) as a `layer` event of ADR 0013's session record (exportLayer
// sets type and seq) and tells OnLayerEvent, when set. The fields:
//
//	kind      "merge"
//	result    merged | waiting | conflict | resolved | error | committed | undone
//	files     the paths written into the folder (merged); the paths the
//	          undone turn had changed (undone)
//	merged    whether the undone turn had been merged back (undone)
//	commit    the turn's commit of a delivered session (committed)
//	holder    who holds write permission (waiting)
//	conflicts [{path, kind}] (conflict)
//	path, choice  the settled path and workspace | session | both (resolved)
//	message   why it failed (error)
//
// A layer opened to go on from another session's (task.start layerFrom)
// records {kind: "carry", from, result: carried | fresh}; fresh adds message
// and, when they conflicted, conflicts.
func (a *App) layerEventOut(wsID, sid string, s layers.Session, err error) {
	ev := map[string]any{"kind": "merge"}
	switch {
	case err != nil:
		ev["result"], ev["message"] = "error", err.Error()
	case s.Deliver:
		// Delivered by its owner plugin: the turn only became a commit.
		commit := ""
		if n := len(s.Turns); n > 0 {
			commit = s.Turns[n-1].End
		}
		ev["result"], ev["commit"] = "committed", commit
	case s.State == layers.StateMerged:
		files := s.Files
		if files == nil {
			files = []string{}
		}
		ev["result"], ev["files"] = "merged", files
	case s.State == layers.StateWaiting:
		ev["result"], ev["holder"] = "waiting", s.Holder
	case s.State == layers.StateConflict:
		ev["result"], ev["conflicts"] = "conflict", s.Conflicts
	default:
		return
	}
	// The org workspace's session record (ADR 0013) keeps it.
	a.exportLayer(wsID, sid, ev)
	if a.OnLayerEvent != nil {
		a.OnLayerEvent(wsID, sid, ev)
	}
}

// ResolveLayerConflict settles one conflicting path of a session's layer
// with the user's choice (layers.KeepWorkspace, UseSession, KeepBoth).
func (a *App) ResolveLayerConflict(ctx context.Context, wsID, sid, path, choice string) error {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return err
	}
	s, err := a.Layers.Resolve(ctx, layerWorkspace(w), sid, path, choice)
	if err == nil {
		ev := map[string]any{"kind": "merge", "result": "resolved", "path": path, "choice": choice}
		a.exportLayer(wsID, sid, ev)
		if a.OnLayerEvent != nil {
			a.OnLayerEvent(wsID, sid, ev)
		}
		a.layerEventOut(wsID, sid, s, nil)
	}
	return err
}

// resumeLayers reconciles, after a start, what a crash of LayerFS's daemon
// or of Alcove left (dead mounts, mount holders), then finishes the merges
// a quit or crash left: personal layers merge now, org ones when their
// owner's hook allows. It then keeps checkpointing running turns.
func (a *App) resumeLayers(ctx context.Context) {
	seen := map[string]bool{}
	for _, s := range a.Layers.List("") {
		if seen[s.Workspace] {
			continue
		}
		seen[s.Workspace] = true
		if w, err := a.Workspaces.Find(s.Workspace); err == nil {
			a.Layers.Recover(ctx, layerWorkspace(w))
		}
	}
	go a.checkpointLayers(ctx)
	for _, s := range a.Layers.List("") {
		if s.State != layers.StateWaiting && s.State != layers.StateError {
			continue
		}
		w, err := a.Workspaces.Find(s.Workspace)
		if err != nil {
			continue
		}
		if s.Org && a.orgBlocked(ctx, w) != "" {
			continue
		}
		out, err := a.Layers.MergeBack(ctx, layerWorkspace(w), s.ID)
		a.layerEventOut(s.Workspace, s.ID, out, err)
	}
}

// DefaultLayerCheckpoint is how often a running turn's layer is committed
// (ADR 0015 决定 4: a daemon crash loses what was not committed).
const DefaultLayerCheckpoint = 3 * time.Minute

func (a *App) layerCheckpointInterval() time.Duration {
	if a.cfg.LayerCheckpoint > 0 {
		return a.cfg.LayerCheckpoint
	}
	if s := strings.TrimSpace(os.Getenv("ALCOVE_LAYER_CHECKPOINT")); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			return d
		}
	}
	return DefaultLayerCheckpoint
}

func (a *App) checkpointLayers(ctx context.Context) {
	t := time.NewTicker(a.layerCheckpointInterval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done(): // Close cancels Start's context
			return
		case <-t.C:
		}
		for _, k := range a.Runtimes.Keys() {
			sid, ok := strings.CutPrefix(k.Worktree, layerPrefix)
			p := a.Runtimes.Get(k)
			if !ok || p == nil || !p.Busy() {
				continue
			}
			wsID := a.RuntimeWorkspace(p.ID)
			w, err := a.Workspaces.Find(wsID)
			if err != nil {
				continue
			}
			if err := a.Layers.Checkpoint(ctx, layerWorkspace(w), sid); err != nil {
				a.pluginLog("layers", "warn", fmt.Sprintf("checkpoint of session %s: %v", sid, err))
			}
		}
	}
}

// removeTaskLayer ends a deleted task's layer: refused while it holds
// changes not merged back, unless discard.
func (a *App) removeTaskLayer(w *workspace.Workspace, sid string, discard bool) error {
	if _, ok := a.Layers.Get(w.ID, sid); !ok {
		return nil
	}
	ctx := context.Background()
	lw := layerWorkspace(w)
	if !discard {
		un, err := a.Layers.Unmerged(ctx, lw, sid)
		if err != nil {
			return err
		}
		if un {
			return layers.ErrUnmerged
		}
	}
	if err := a.stopWorktreeRuntimes(w, layerPrefix+sid); err != nil {
		return err
	}
	return a.Layers.Remove(ctx, lw, sid, true)
}

// OnPurgeSessions, when set, hangs up a workspace's sessions the runtime
// manager does not hold (ADR 0014 terminal sessions) before an org purge.

// purgeLayers is layers.purge (ADR 0015 决定 8): every session of the org
// workspace stopped, its mounts forced off, its LayerFS root and mount
// folder deleted.
func (a *App) purgeLayers(ctx context.Context, w *workspace.Workspace) error {
	for _, s := range a.Layers.List(w.ID) {
		a.queueCancelTask(w.ID, s.ID)
	}
	if a.OnPurgeSessions != nil {
		a.OnPurgeSessions(w.ID)
	}
	var errs []error
	for _, key := range a.Runtimes.Keys() {
		if key.Cwd == w.Dir && strings.HasPrefix(key.Worktree, layerPrefix) {
			errs = append(errs, a.Runtimes.Stop(key))
		}
	}
	errs = append(errs, a.Layers.Purge(ctx, w.ID))
	if a.OnLayers != nil {
		a.OnLayers(w.ID, "")
	}
	return errors.Join(errs...)
}

// layersCall serves the owner plugin's layers.* host calls.
func (a *App) layersCall(ctx context.Context, plugin, method string, raw json.RawMessage) (any, error) {
	var q struct {
		WorkspaceID string `json:"workspaceId"`
	}
	if err := json.Unmarshal(raw, &q); err != nil || q.WorkspaceID == "" {
		return nil, badParams(fmt.Errorf("%s needs workspaceId", method))
	}
	w, err := a.Workspaces.Find(q.WorkspaceID)
	if errors.Is(err, workspace.ErrNotFound) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if w.OwnerName() != plugin {
		return nil, fmt.Errorf("%w: workspace %s does not belong to %s", sidecar.ErrNotPermitted, w.ID, plugin)
	}
	switch method {
	case "layers.purge":
		if err := a.purgeLayers(ctx, w); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "layers.flush":
		n, err := a.Layers.Flush(ctx, layerWorkspace(w))
		for _, s := range a.Layers.List(w.ID) {
			a.layerEventOut(w.ID, s.ID, s, nil)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"merged": n}, nil
	case "layers.snapshot":
		var q struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(raw, &q); q.SessionID == "" {
			return nil, badParams(fmt.Errorf("%s needs sessionId", method))
		}
		if _, ok := a.Layers.Get(w.ID, q.SessionID); !ok {
			return nil, fmt.Errorf("session %s of workspace %s has no session layer", q.SessionID, w.ID)
		}
		return a.Layers.Snapshot(ctx, layerWorkspace(w), q.SessionID)
	case "layers.state":
		use, why := a.layerPlan(w)
		return map[string]any{"layers": use, "reason": why, "waiting": len(a.Layers.Waiting(w.ID))}, nil
	}
	return nil, badParams(fmt.Errorf("unknown method %s", method))
}

// LayerInfo summarizes a workspace's session-layer status for the UI.
type LayerInfo struct {
	Eligible    bool // sessions in this workspace use session layers
	Initialized bool // the folder was already imported at least once
	Shared      bool // personal folders share one LayerFS store root
}

// LayerWorkspaceInfo reports whether session layers apply to wsID and
// whether its folder has already been imported.
func (a *App) LayerWorkspaceInfo(wsID string) LayerInfo {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return LayerInfo{}
	}
	use, _ := a.layerPlan(w)
	if !use {
		return LayerInfo{}
	}
	lw := layerWorkspace(w)
	return LayerInfo{
		Eligible:    true,
		Initialized: a.Layers.Initialized(lw),
		Shared:      !lw.Org,
	}
}

// LayerSpace is the disk a workspace's session layers take (personal
// folders share one store).
func (a *App) LayerSpace(wsID string) (int64, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return 0, err
	}
	return a.Layers.Size(layerWorkspace(w)), nil
}

// CompactLayers reclaims the space of removed session layers (清理). The
// Store must have no mount, so the workspace's idle layered sessions stop
// (their layers are mounted again when they next run); a running one
// refuses.
func (a *App) CompactLayers(ctx context.Context, wsID string) error {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return err
	}
	var stop []alrt.Key
	for _, k := range a.Runtimes.Keys() {
		if k.Cwd != w.Dir || !strings.HasPrefix(k.Worktree, layerPrefix) {
			continue
		}
		if p := a.Runtimes.Get(k); p != nil && p.Busy() {
			return errors.New("这个工作区有任务正在跑，等它这一轮结束再清理")
		}
		stop = append(stop, k)
	}
	for _, k := range stop {
		if err := a.Runtimes.Stop(k); err != nil {
			return err
		}
	}
	err = a.Layers.Compact(ctx, layerWorkspace(w))
	if err == nil && a.OnLayers != nil {
		a.OnLayers(w.ID, "")
	}
	return err
}

// LayerDiff is a layered session's changes since its last merge back, as
// the diff view shows a worktree's: each file of the layer against the
// folder's, with conflicting files first.
func (a *App) LayerDiff(ctx context.Context, wsID, sid string) (*worktree.Diff, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil, err
	}
	paths, err := a.Layers.Changed(ctx, layerWorkspace(w), sid)
	if err != nil {
		return nil, err
	}
	s, _ := a.Layers.Get(wsID, sid)
	out := &worktree.Diff{BaseShort: "工作区"}
	total := 0
	for _, rel := range paths {
		f := fileDiff(filepath.Join(w.Dir, filepath.FromSlash(rel)), filepath.Join(s.Mount, filepath.FromSlash(rel)), rel)
		total += len(f.Text)
		if total > worktree.MaxTotalBytes {
			f.Text, f.TooBig = "", true
		}
		out.Files = append(out.Files, f)
	}
	return out, nil
}

// fileDiff compares the folder's file with the layer's one with git's
// no-index diff.
func fileDiff(old, cur, rel string) worktree.FileDiff {
	f := worktree.FileDiff{Path: rel, Status: "modified"}
	_, oerr := os.Stat(old)
	_, cerr := os.Stat(cur)
	switch {
	case oerr != nil && cerr == nil:
		f.Status, old = "added", os.DevNull
	case oerr == nil && cerr != nil:
		f.Status, cur = "deleted", os.DevNull
	case oerr != nil && cerr != nil:
		return f
	}
	raw, _ := exec.Command("git", "diff", "--no-index", "--no-color", "--", old, cur).Output()
	text := string(raw)
	if strings.Contains(text, "Binary files") {
		f.Binary = true
		return f
	}
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+"):
			f.Added++
		case strings.HasPrefix(line, "-"):
			f.Removed++
		}
	}
	if strings.Count(text, "\n") > worktree.MaxFileLines {
		f.TooBig = true
		return f
	}
	f.Text = text
	return f
}

// UndoLayerTurn takes a layered session's last turn back (撤销这一轮, ADR
// 0015 决定 6): the layer goes back to where the turn started; a turn
// already merged back has its reverse merged into the folder, and a file
// the folder changed since shows on the conflict card. Refused while the
// turn runs or its merge back is under way.
func (a *App) UndoLayerTurn(ctx context.Context, wsID, sid string) error {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return err
	}
	// Reserved from here through the merge back that follows: a prompt
	// that comes meanwhile is refused (ErrUndoing), so no turn starts on
	// the layer while it changes branch.
	k := wsID + "\x00" + sid
	notes.mu.Lock()
	if notes.ending[k] || notes.undoing[k] {
		notes.mu.Unlock()
		return layers.ErrTurnRunning
	}
	if notes.undoing == nil {
		notes.undoing = map[string]bool{}
	}
	notes.undoing[k] = true
	notes.mu.Unlock()
	defer func() {
		notes.mu.Lock()
		delete(notes.undoing, k)
		notes.mu.Unlock()
	}()
	if a.layerBusy(w, sid) {
		return layers.ErrTurnRunning
	}
	lw := layerWorkspace(w)
	u, err := a.Layers.Undo(ctx, lw, sid)
	if err != nil {
		return err
	}
	paths := u.Paths
	if paths == nil {
		paths = []string{}
	}
	ev := map[string]any{"kind": "merge", "result": "undone", "files": paths, "merged": u.Merged}
	a.exportLayer(wsID, sid, ev)
	if a.OnLayerEvent != nil {
		a.OnLayerEvent(wsID, sid, ev)
	}
	if u.Session.Deliver {
		return nil
	}
	if len(u.Contested) > 0 {
		// Files 用会话的 wrote that the folder changed since: the conflict
		// card settles them, then the merge back runs (Resolve).
		a.layerEventOut(wsID, sid, u.Session, nil)
		return nil
	}
	switch u.Session.State {
	case layers.StateActive:
		if !u.Merged {
			return nil
		}
	case layers.StateWaiting, layers.StateConflict, layers.StateError:
	default:
		return nil
	}
	s, err := a.Layers.MergeBack(ctx, lw, sid)
	a.layerEventOut(wsID, sid, s, err)
	return err
}

// layerBusy reports whether a turn of the layered session runs now.
func (a *App) layerBusy(w *workspace.Workspace, sid string) bool {
	for _, k := range a.Runtimes.Keys() {
		if k.Cwd != w.Dir || k.Worktree != layerPrefix+sid {
			continue
		}
		if p := a.Runtimes.Get(k); p != nil && p.Busy() {
			return true
		}
	}
	return false
}

// layerHooks are the UI's hooks for session layers, kept on App.
type layerHooks struct {
	// OnLayers is called after a session layer's state changed (the UI's
	// redraw hook); set it before Start.
	OnLayers func(wsID, sessionID string)
	// OnLayerEvent is told each merge back's outcome (layerEventOut).
	OnLayerEvent func(wsID, sessionID string, ev map[string]any)
	// OnPurgeSessions hangs up an org workspace's sessions the runtime
	// manager does not hold (terminal sessions) before its layers go.
	OnPurgeSessions func(wsID string)
}

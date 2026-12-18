package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// backgroundTasks is the state of taking back the tasks that went on
// without a window.
type backgroundTasks struct {
	wake     chan struct{} // a plugin registered a runtime: try again now
	attempts atomic.Int32
	restored atomic.Bool
}

// backgroundQuiet is how many attempts pass before the user is told that a
// task waits: plugins register their runtimes a moment after they started.
const backgroundQuiet = 2

func (a *App) wakeBackgroundTasks() {
	select {
	case a.background.wake <- struct{}{}:
	default:
	}
}

// backgroundUnknown reports whether background processes may be running
// that Runtimes does not list, or not with the paths they use.
func (a *App) backgroundUnknown() bool {
	if a.Runtimes.Background == nil {
		return false
	}
	if !a.background.restored.Load() {
		return true
	}
	for _, k := range a.Runtimes.Keys() {
		if p := a.Runtimes.Get(k); p != nil && p.Background() && p.Spec.Command == "" {
			return true
		}
	}
	return false
}

// PendingBackgroundTasks counts tasks in the background owner that this
// window has not taken back yet.
func (a *App) PendingBackgroundTasks() int {
	if a.Runtimes == nil || a.Runtimes.Background == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	n, err := a.Runtimes.PendingBackgroundTasks(ctx)
	if err != nil {
		return 0
	}
	return n
}

// StopBackgroundTasks ends the tasks in the background owner that this
// window has not taken back.
func (a *App) StopBackgroundTasks(ctx context.Context) error {
	if a.Runtimes == nil {
		return nil
	}
	return a.Runtimes.StopPendingBackgroundTasks(ctx)
}

// RestoreBackgroundTasks runs at desktop startup, until every task was
// taken back or found obsolete. The preceding window may still be
// disconnecting when an update relaunches the desktop, plugins register
// their runtimes after they started, and an organization's hook may need a
// network that is not there yet (it answers PRECINCT_ORG_BLOCKED then).
func (a *App) RestoreBackgroundTasks(ctx context.Context) {
	for delay := time.Second; ctx.Err() == nil; delay = min(30*time.Second, 2*delay) {
		a.background.attempts.Add(1)
		err := a.Runtimes.RestoreTasks(ctx)
		if err == nil {
			a.background.restored.Store(true)
			a.prunePluginVersions()
			return
		}
		if ctx.Err() == nil {
			log.Printf("接回后台任务失败，%v 后重试：%v", delay, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.background.wake:
		case <-time.After(delay):
		}
	}
}

// adoptTask is Runtimes.Adopt: it restores the workspace identity before
// the buffered notifications are delivered. Only what is certain ends the
// process (ErrTaskObsolete); any other error leaves it running and is tried
// again.
func (a *App) adoptTask(ctx context.Context, p *alrt.Process) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	w, err := a.backgroundWorkspace(ctx, p.Spec)
	note := ""
	switch {
	case errors.Is(err, alrt.ErrTaskObsolete):
		note = err.Error()
	case err != nil && a.background.attempts.Load() <= backgroundQuiet:
		return err
	case err != nil:
		note = "任务仍在后台运行，正在重新连接：" + err.Error()
	}
	if a.OnBackgroundNote != nil {
		a.OnBackgroundNote(p.Spec.Workspace, p.Undelivered(), note)
	}
	if err != nil {
		return err
	}
	ws := sidecarView(w)
	if p.Spec.Worktree != "" {
		ws.Worktree = p.Spec.Dir
	}
	a.opened(p, p.Spec.Key(), ws)
	return nil
}

// backgroundWorkspace is the workspace a background process still belongs
// to. Its errors are shown to the user.
func (a *App) backgroundWorkspace(ctx context.Context, spec alrt.LaunchSpec) (*workspace.Workspace, error) {
	obsolete := func(why string) error { return fmt.Errorf("%w：%s", alrt.ErrTaskObsolete, why) }
	switch enabled, err := a.localPolicy(); {
	case err != nil:
		return nil, fmt.Errorf("读取本机执行策略失败：%w", err)
	case !enabled:
		return nil, obsolete("策略已停用本机执行")
	}
	w, err := a.Workspaces.Find(spec.Workspace)
	switch {
	case errors.Is(err, workspace.ErrNotFound):
		return nil, obsolete("工作区已删除")
	case err != nil:
		return nil, fmt.Errorf("读取工作区失败：%w", err)
	case w.Dir != spec.Cwd || w.Profile != spec.Profile || ownerKey(w) != spec.Owner:
		return nil, obsolete("工作区归属或文件夹已变更")
	}
	if spec.Owner != "" {
		owner := w.OwnerName()
		hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir})
		if err := hooks.Failed[owner]; err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("workspace %s: %s launch hook failed: %v", w.ID, owner, err))
			return nil, orgRefusal(msgOrgHookFailed)
		}
		if !hooks.Answered[owner] {
			return nil, orgRefusal(msgOrgHookSilent)
		}
		if why := envValue(hooks.EnvBy[owner], "PRECINCT_ORG_BLOCKED"); why != "" {
			// Not a verdict: plugins also say this when they could not
			// reach their server in time, which after a relaunch without
			// a network is always. Without the hook's route nothing new
			// starts here; what runs already keeps only the credentials it
			// was given, and those are the organization's to revoke.
			return nil, orgRefusal(orgBlockedWhy(why))
		}
	}
	if kind := alrt.NormalizeKind(spec.Kind); kind != alrt.KindIndex {
		if _, ok := a.Runtimes.Provider(kind); !ok {
			recs, err := a.Plugins.List()
			if err != nil {
				return nil, fmt.Errorf("读取插件列表失败：%w", err)
			}
			for _, r := range recs {
				if r.Name == spec.Plugin {
					return nil, fmt.Errorf("运行时 %q 尚未就绪", kind)
				}
			}
			return nil, obsolete("运行时的插件已卸载")
		}
	}
	return w, nil
}

// localPolicy reads policy executors.local.enabled; absent means enabled.
func (a *App) localPolicy() (bool, error) {
	raw, err := a.Sidecars.Settings.Read(sidecar.PolicyNS)
	if err != nil {
		return false, err
	}
	var pol struct {
		Executors struct {
			Local struct {
				Enabled *bool `json:"enabled"`
			} `json:"local"`
		} `json:"executors"`
	}
	if string(raw) != "null" && len(raw) > 0 {
		if err := json.Unmarshal(raw, &pol); err != nil {
			return false, err
		}
	}
	return pol.Executors.Local.Enabled == nil || *pol.Executors.Local.Enabled, nil
}

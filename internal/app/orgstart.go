package app

import (
	"context"
	"fmt"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// orgStartCheck evaluates the org rules of an owner task.start into its
// attached workspace, at start time (SPEC 3.4): the same gate the launch
// applies, ahead of the first prompt. "" means clear.
func (a *App) orgStartCheck(ctx context.Context, w *workspace.Workspace, rtKind string) string {
	owner := w.OwnerName()
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir})
	if err := hooks.Failed[owner]; err != nil {
		a.pluginLog("host", "warn", fmt.Sprintf("workspace %s: %s launch hook failed: %v", w.ID, owner, err))
		return msgOrgHookFailed
	}
	if !hooks.Answered[owner] {
		return msgOrgHookSilent
	}
	ownerEnv := hooks.EnvBy[owner]
	if why := envValue(ownerEnv, "PRECINCT_ORG_BLOCKED"); why != "" {
		return orgBlockedWhy(why)
	}
	// The launch refuses a native executor in the organization's own
	// workspaces (its calls skip the gateway): say so at start, so the
	// caller picks another rather than finding out at the first prompt.
	if owner == CloisterOwner {
		if prov, ok := a.Runtimes.Provider(alrt.NormalizeKind(rtKind)); ok && prov.Mode == "native" {
			return a.orgNativeRefusal()
		}
	}
	if envValue(ownerEnv, "PRECINCT_READ_ONLY") != "1" {
		return ""
	}
	if a.layerEligible(w) == "" {
		// Its sessions write their own layers: write permission only
		// gates the merge back (ADR 0015 决定 5).
		return ""
	}
	// Read-only period: the executor must enforce read-only.
	switch alrt.NormalizeKind(rtKind) {
	case alrt.KindIndex:
		return ""
	}
	prov, ok := a.Runtimes.Provider(rtKind)
	if !ok {
		return "" // unregistered is refused elsewhere
	}
	if !prov.ReadOnly {
		return readOnlyRefusal(executorTitle(prov.Kind, prov.Title, prov.Mode))
	}
	return ""
}

// OrgReadOnlyPeriod reports whether executors started in org workspace id
// now must keep to read-only: another place holds its write permission
// and its sessions do not write layers of their own. The runtime picker
// greys out the executors that cannot, ahead of the launch refusing them.
func (a *App) OrgReadOnlyPeriod(ctx context.Context, id string) bool {
	w, err := a.Workspaces.Find(id)
	if err != nil || w.OwnerName() == workspace.Personal {
		return false
	}
	env, why := a.orgHook(ctx, w)
	return why == "" && envValue(env, "PRECINCT_READ_ONLY") == "1" && a.layerEligible(w) != ""
}

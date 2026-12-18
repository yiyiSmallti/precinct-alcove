package app

import (
	"context"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// OrgWriteState is what the conversation of an org workspace tells about
// writing to it on this computer.
type OrgWriteState struct {
	// ReadOnly: another place (a cloud task, another device) holds the
	// write permission, so this computer only reads the folder.
	ReadOnly bool
	// Holder names who holds it, "" when the owner plugin does not say.
	Holder string
	// Blocked says why the organization does not let the workspace run
	// on this computer at all, "" when it may.
	Blocked string
}

// OrgWriteStatus asks the owner's launch hook, as a lookup and not a
// launch, whether this computer may write the org workspace wsID now. ok
// is false for a personal workspace or one this computer does not have.
// The answer is the one a launch would get: the launch hook's
// PRECINCT_READ_ONLY, PRECINCT_LEASE_HOLDER and PRECINCT_ORG_BLOCKED.
func (a *App) OrgWriteStatus(ctx context.Context, wsID string) (st OrgWriteState, ok bool) {
	if a == nil || a.Workspaces == nil || a.Sidecars == nil {
		return st, false
	}
	w, err := a.Workspaces.Find(wsID)
	if err != nil || w == nil || w.Missing() {
		return st, false
	}
	owner := w.OwnerName()
	if owner == workspace.Personal {
		return st, false
	}
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir, ModelLookup: true})
	if hooks.Failed[owner] != nil || !hooks.Answered[owner] {
		st.Blocked = "组织插件没有应答，请在插件设置里检查它是否在运行"
		return st, true
	}
	env := hooks.EnvBy[owner]
	st.Blocked = envValue(env, "PRECINCT_ORG_BLOCKED")
	if envValue(env, "PRECINCT_READ_ONLY") == "1" {
		st.ReadOnly = true
		st.Holder = envValue(env, "PRECINCT_LEASE_HOLDER")
	}
	return st, true
}

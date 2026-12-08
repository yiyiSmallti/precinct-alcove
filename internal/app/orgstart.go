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
		return fmt.Sprintf("启动钩子失败：%v", err)
	}
	if !hooks.Answered[owner] {
		return "组织插件的启动钩子未应答"
	}
	ownerEnv := hooks.EnvBy[owner]
	if why := envValue(ownerEnv, "PRECINCT_ORG_BLOCKED"); why != "" {
		return why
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
		return fmt.Sprintf("执行者 %s 做不到只读，工作区只读期间不在组织工作区里拉起", prov.Title)
	}
	return ""
}

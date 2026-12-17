package app

import (
	"context"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

// A bundled update used to be unattended. Reuse the same snapshot and
// consent dialog as market updates. A headless host keeps the old version.
func (a *App) approveBundledUpdate(ctx context.Context, plan *host.Plan) bool {
	plan.Source = host.BundledSource
	if !plan.NeedsReview() {
		return true
	}
	return a.cfg.ConfirmInstall != nil && a.cfg.ConfirmInstall(ctx, "", plan)
}

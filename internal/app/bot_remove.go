package app

import "github.com/yiyiSmallti/precinct-alcove/internal/core/bots"

// CanRemoveBot limits contact deletion to the owner's bots on this device.
// RemoveBot rechecks the stored definition, even if a window has stale data.
func (a *App) CanRemoveBot(home, source string) bool {
	return a != nil && home != "" && home == a.Identity.ID && (source == bots.SourceSelf || source == bots.SourceImported)
}

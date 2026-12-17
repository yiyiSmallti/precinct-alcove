package main

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// connectNotices gives the app the window's system notifications.
func connectNotices(cfg *app.Config, s *shell.Shell) {
	cfg.Notify, cfg.CanNotify = s.NotifyDevice, s.CanNotifyDevice
}

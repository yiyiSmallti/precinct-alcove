package main

import (
	"runtime"
	"sync/atomic"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// The native backend handles authorization and click routing on macOS,
// and tray notifications (including silent ones) on Windows.
func installNotifications(s *shell.Shell, win *mygo.Window, bg *background) {
	if mygo.NotificationsSupported() {
		s.SetNotify(func(req shell.DesktopNotification) error {
			n := mygo.NewNotification(mygo.NotificationOptions{
				ID: req.ID, Title: req.Title, Subtitle: req.Subtitle,
				Body: req.Body, Silent: req.Silent, Group: req.Group,
			})
			n.OnClick(func() {
				bg.show()
				if req.OnClick != nil {
					req.OnClick()
				}
			})
			return n.Show()
		})
	}
	s.PickAudio = func() (string, error) {
		files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "选择提示音文件",
			Filters: []mygo.FileFilter{{Name: "音频文件", Extensions: []string{"wav", "mp3", "m4a", "aiff", "aif", "aac", "ogg", "flac"}}}})
		if err != nil || len(files) == 0 {
			return "", err
		}
		return files[0], nil
	}

	if runtime.GOOS == "darwin" {
		s.SetBadge = mygo.App.Dock.SetBadge
	}
	// The gates ask whether the app is in front with s.mu held, some from a
	// goroutine. mygo.App.IsActive waits for the main thread, which may be
	// waiting for s.mu: Alcove hung for good (2026-12-18, notePanelTasks
	// against a post). The answer is kept here instead, set on the main
	// thread as the app comes to the front or leaves it.
	var active atomic.Bool
	active.Store(mygo.App.IsActive()) // WhenReady runs on the main thread
	mygo.App.OnDidBecomeActive(func() { active.Store(true) })
	mygo.App.OnDidResignActive(func() { active.Store(false) })
	s.Active = active.Load
}

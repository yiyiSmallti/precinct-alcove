package main

import (
	"runtime"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// The native backend handles authorization and click routing on macOS,
// and tray notifications (including silent ones) on Windows.
func installNotifications(s *shell.Shell, win *mygo.Window, bg *background) {
	if mygo.NotificationsSupported() {
		s.DesktopNotify = func(req shell.DesktopNotification) error {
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
		}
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
	s.Active = mygo.App.IsActive
}

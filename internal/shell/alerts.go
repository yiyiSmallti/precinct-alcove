package shell

import (
	"context"
	"os/exec"
	"runtime"
	"time"

	"github.com/egoist/mygo/ui"
)

func (s *Shell) showTaskAlert(message string) {
	if message == "" {
		return
	}
	s.taskAlert = clipRunes(message, 100)
	s.alertVersion++
	version := s.alertVersion
	time.AfterFunc(7*time.Second, func() {
		s.post(func() {
			if s.alertVersion == version {
				s.taskAlert = ""
			}
		})
	})
	if s.Post != nil {
		go desktopAlert(s.taskAlert)
	}
}

func (s *Shell) taskAlertBar(c *ui.Context) {
	if s.taskAlert == "" {
		return
	}
	accent := c.Theme().Accent
	ui.Row(c).Padding(8, 12, 8, 16).Gap(8).AlignItems(ui.Center).Background(accent.Alpha(0.08)).Children(func() {
		ui.Text(c, s.taskAlert).FontSize(13).TextColor(accent).Grow(1)
		if smallButton(c, btnSecondary, "知道了").Clicked() {
			s.taskAlert = ""
		}
	})
}

func desktopAlert(message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-e", `on run argv
 display notification (item 1 of argv) with title "Alcove"
end run`, "--", message).Run()
	case "linux":
		_ = exec.CommandContext(ctx, "notify-send", "--", "Alcove", message).Run()
	}
}

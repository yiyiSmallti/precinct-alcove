package main

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// The app is configured before the window is there, and its notifications
// reach the system once it is.
func TestConnectNotices(t *testing.T) {
	var cfg app.Config
	s := shell.New(nil)
	connectNotices(&cfg, s)
	if cfg.Notify == nil || cfg.CanNotify == nil || cfg.CanNotify() {
		t.Fatal("not connected, or promises a notification before the window is up")
	}
	cfg.Notify("早了", "")
	got := make(chan string, 2)
	s.SetNotify(func(req shell.DesktopNotification) error {
		got <- req.Title + "|" + req.Body
		return nil
	})
	if !cfg.CanNotify() {
		t.Fatal("still unavailable")
	}
	cfg.Notify("晨报", "**写好了**")
	select {
	case note := <-got:
		if note != "晨报|写好了" {
			t.Fatal(note)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not shown")
	}
}

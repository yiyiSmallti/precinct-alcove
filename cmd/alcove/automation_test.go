package main

import (
	"testing"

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
	var got []string
	s.SetNotify(func(_, title, _, body string) { got = append(got, title+"|"+body) })
	if !cfg.CanNotify() {
		t.Fatal("still unavailable")
	}
	cfg.Notify("晨报", "**写好了**")
	if len(got) != 1 || got[0] != "晨报|写好了" {
		t.Fatal(got)
	}
}

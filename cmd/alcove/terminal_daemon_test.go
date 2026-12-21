package main

import (
	"os"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
)

// Ensure re-execs the running binary. Give the test binary the same
// headless entry point, without creating a desktop window.
func init() {
	if terminalDaemonMain() {
		os.Exit(0)
	}
}

func TestTerminalDaemonUpgrade(t *testing.T) {
	data := t.TempDir()
	first := &termdaemon.Manager{Data: data, Version: "1"}
	st, err := first.Ensure()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Stop()
	if st.PID == os.Getpid() || st.PID == 0 {
		t.Fatal(st)
	}
	if unlock, err := lockHost(data); err != nil {
		t.Fatal(err)
	} else {
		unlock()
	}
	next := &termdaemon.Manager{Data: data, Version: "2"}
	again, err := next.Ensure()
	if err != nil || again.PID != st.PID || again.Version != "1" {
		t.Fatalf("adopt: %+v %v", again, err)
	}
	if err = next.Stop(); err != nil {
		t.Fatal(err)
	}
	restarted, err := next.Ensure()
	if err != nil || restarted.Version != "2" || restarted.PID == st.PID {
		t.Fatalf("restart: %+v %v", restarted, err)
	}
	if err = next.Stop(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		unlock, err := lockHost(data + "/terminal-daemon")
		if err == nil {
			unlock()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
}

func TestTerminalDaemonQuitChoices(t *testing.T) {
	for _, terms := range []int{0, 1, 2} {
		q := quitOptions(2, terms)
		if len(q.Buttons) != 3 || q.CancelButton != 2 || q.DefaultButton != 0 || len(q.DestructiveButtons) != 1 || q.DestructiveButtons[0] != 1 {
			t.Fatal(q)
		}
	}
}

func TestUpdateQuitChoicesDoNotLeaveBackgroundOption(t *testing.T) {
	q := updateQuitOptions(2, 1)
	if len(q.Buttons) != 2 || q.Buttons[0] != "结束任务并更新" || q.Buttons[1] != "取消更新" {
		t.Fatal(q)
	}
	if q.CancelButton != 1 || q.DefaultButton != 1 || len(q.DestructiveButtons) != 1 || q.DestructiveButtons[0] != 0 {
		t.Fatal(q)
	}
	if q.Message == "" || q.Detail == "" {
		t.Fatal(q)
	}
}

func TestDesktopUpdaterDefersRelaunchUntilRequested(t *testing.T) {
	called := false
	u := &desktopUpdater{request: func() { called = true }}
	u.Relaunch()
	if !called || u.restarting.Load() {
		t.Fatalf("request=%v restarting=%v", called, u.restarting.Load())
	}
}

func TestTerminalDaemonFailedQuitCanRetry(t *testing.T) {
	finished := false
	finish := func() { finished = true }
	if err := endBeforeQuit(func() error { return os.ErrDeadlineExceeded }, finish); err == nil || finished {
		t.Fatal("quit despite timeout")
	}
	if err := endBeforeQuit(func() error { return nil }, finish); err != nil || !finished {
		t.Fatal("retry did not quit")
	}
}

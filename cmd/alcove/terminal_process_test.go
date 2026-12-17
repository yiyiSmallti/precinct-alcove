//go:build darwin || linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestTerminalDaemonProcess(t *testing.T) {
	data := t.TempDir()
	m := &termdaemon.Manager{Data: data, Version: "1"}
	st, err := m.Ensure()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	sh := filepath.Join(data, "test-login")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\nexec /bin/sh -c \"$3\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	l := termsess.Launch{ID: "term-child", Program: "test", LoginShell: sh, Dir: data, Argv: []string{"/bin/sh", "-c", "echo $$ > started; read value; echo got-$value; exit 43"}}
	link, err := m.Open("workspace", l, false)
	if err != nil {
		t.Fatal(err)
	}
	await := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(8 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	pid := func() []byte { b, _ := os.ReadFile(filepath.Join(data, "started")); return b }
	await("child failed to start", func() bool { return len(pid()) > 0 })
	first := pid()
	// Drop the socket without an end request, like a client crash.
	link.Detach()
	if _, err = m.Open("workspace", l, false); err == nil {
		t.Fatal("duplicate start accepted")
	}
	if _, err = m.Open("other", l, true); err == nil {
		t.Fatal("wrong workspace accepted")
	}
	newer := &termdaemon.Manager{Data: data, Version: "2"}
	adopted, err := newer.Ensure()
	if err != nil || adopted.PID != st.PID {
		t.Fatal(adopted, err)
	}
	second, err := newer.Open("workspace", l, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = second.Write([]byte("hello\r")); err != nil {
		t.Fatal(err)
	}
	second.Detach()
	await("background exit", func() bool {
		status, _ := newer.Status()
		info := status.Sessions[l.ID]
		return info.Exited && info.Code == 43
	})
	b, err := os.ReadFile(filepath.Join(data, "terminals", l.ID, termsess.HistoryName))
	if err != nil || !bytes.Contains(b, []byte("got-hello")) || !bytes.Equal(first, pid()) {
		t.Fatalf("lost final frame or replaced process %q %v", b, err)
	}
	if _, err = newer.Open("workspace", l, true); err == nil {
		t.Fatal("attach restarted an exited session")
	}

	l.Argv = []string{"/bin/sh", "-c", "trap '' HUP; echo waiting; while true; do sleep 1; done"}
	last, err := newer.Open("workspace", l, false)
	if err != nil {
		t.Fatal(err)
	}
	opts := vterm.Options{Conn: last, ResizeByConn: true}
	term, err := vterm.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	go last.Follow(term, opts, nil)
	await("second run", func() bool { return bytes.Contains(term.History(), []byte("waiting")) })
	if err := term.Close(); err != nil {
		t.Fatal(err)
	}
	await("close must kill an uncooperative child", func() bool {
		status, _ := newer.Status()
		info := status.Sessions[l.ID]
		return info.Exited && info.Code != 0
	})
}

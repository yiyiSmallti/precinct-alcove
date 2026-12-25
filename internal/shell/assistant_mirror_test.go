package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// A message the phone sent to the assistant shows in the window's own
// conversation, and one the window typed is seen by the phone: both sides
// read one conversation.
func TestAssistantMirrorBetweenWindowAndPhone(t *testing.T) {
	s, _ := newShell(t)
	f := withPlugin(s, "inbox")
	// As on a desktop: the install record carries the assistant flag the
	// host reads, the window's list the one its own pages read.
	rec := host.Installed{Name: dailySource, Version: "0.1.0", Assistant: true, Sidecar: "bin/daily", Capabilities: []string{"inbox"}}
	b, _ := json.Marshal(map[string]host.Installed{dailySource: rec})
	if err := os.WriteFile(filepath.Join(s.App.Plugins.Dir, "installed.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.plugins[0].Assistant = true
	s.mu.Unlock()
	ts := time.Date(2026, 5, 20, 1, 0, 0, 0, time.UTC)
	// The phone's message reaches the window the way the host hands it over
	// (cfg.InboxSent) once the plugin took it; the host keeps it for the
	// phone's own history first.
	s.App.RecordInboxInput(dailySource, "phone-1", "从手机来的", ts, nil)
	s.App.MarkInboxInputDelivered(dailySource, "phone-1")
	s.InboxSent(dailySource, "phone-1", "从手机来的", ts, nil)
	c := s.chat(dailySource)
	if len(c.entries) != 1 || c.entries[0].out == nil || c.entries[0].out.text != "从手机来的" || c.entries[0].out.state != outDelivered {
		t.Fatalf("phone message not shown: %+v", c.entries)
	}
	s.OnSidecarState(dailySource, sidecar.Status{State: sidecar.Running})
	if in, _ := f.got(); len(in) != 0 {
		t.Fatalf("the phone's message was sent to the plugin again: %v", in)
	}
	msgs := s.App.AssistantMessages()
	if len(msgs) != 1 || msgs[0].ID != "phone-1" || msgs[0].Status != "sent" || msgs[0].From != "me" {
		t.Fatalf("assistant messages = %+v", msgs)
	}
	// The same message arriving twice is not shown twice.
	s.InboxSent(dailySource, "phone-1", "从手机来的", ts, nil)
	if n := len(s.chat(dailySource).entries); n != 1 {
		t.Fatalf("entries after a repeated mirror = %d", n)
	}

	// What the window types is recorded for the phone, queued until the
	// plugin took it.
	s.mu.Lock()
	s.sendInbox(dailySource, s.chat(dailySource), "在电脑上问的")
	s.mu.Unlock()
	// deliver hands the message to the plugin on its own goroutine and
	// marks it taken once that answers.
	deadline := time.Now().Add(5 * time.Second)
	for len(s.App.AssistantMessages()) < 2 || s.App.AssistantMessages()[1].Status != "sent" {
		if time.Now().After(deadline) {
			t.Fatalf("window message not recorded: %+v", s.App.AssistantMessages())
		}
		time.Sleep(5 * time.Millisecond)
	}
	msgs = s.App.AssistantMessages()
	if msgs[1].From != "me" || msgs[1].Text != "在电脑上问的" {
		t.Fatalf("window message = %+v", msgs[1])
	}
	if in, _ := f.got(); len(in) != 1 {
		t.Fatalf("inputs to plugin = %v", in)
	}
}

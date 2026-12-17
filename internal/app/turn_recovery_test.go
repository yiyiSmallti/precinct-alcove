package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecoveryFailure(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, tc := range []struct {
		reason  string
		delay   time.Duration
		network bool
	}{
		{`{"kind":"error","error":{"code":"usage_limit_reached","resets_at":1800000090}}`, 90 * time.Second, false},
		{`{"kind":"error","message":"429","resetAt":1800000060000}`, time.Minute, false},
		{`{"kind":"error","message":"429","retryAfterMs":2500}`, 2500 * time.Millisecond, false},
		{`{"kind":"error","message":"quota exceeded","resets_in_seconds":300}`, 5 * time.Minute, false},
		{`{"kind":"error","message":"429 Retry-After: 15"}`, 15 * time.Second, false},
		{`{"kind":"error","message":"usage limit resets in 3 minutes"}`, 3 * time.Minute, false},
		{`{"kind":"error","message":"rate_limit","resetAt":"2027-01-15T08:01:00Z"}`, time.Minute, false},
		{`{"kind":"error","message":"429","resets_at":1600000060}`, 0, false},
		{`{"kind":"error","message":"socket hang up"}`, 0, true},
		{`{"kind":"aborted","message":"429 Retry-After: 2"}`, 0, false},
		{`{"kind":"error","message":"429"}`, 0, false},
	} {
		data := fmt.Sprintf(`{"event":{"type":"turn/end","data":{"reason":%s}}}`, tc.reason)
		reset, network := TurnFailure(json.RawMessage(data), now)
		if network != tc.network || !reset.IsZero() && reset.Sub(now) != tc.delay || reset.IsZero() && tc.delay != 0 {
			t.Errorf("%s => %v %v", data, reset, network)
		}
		if r, n := TurnFailure(json.RawMessage(strings.Replace(data, "turn/end", "tool/result", 1)), now); !r.IsZero() || n {
			t.Fatal("tool output scheduled retry")
		}
	}
}

func TestRecoveryStore(t *testing.T) {
	a := &App{}
	a.Layout.Root = t.TempDir()
	store, err := a.LoadRecovery()
	if err != nil {
		t.Fatal(err)
	}
	r := RecoveryTurn{Workspace: "ws", Session: "chat-1", Kind: "index", Confirm: true, Reset: time.Now().UTC()}
	if err = store.Record(r, true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.dir, "recovery-settings.json")
	if err = os.WriteFile(path, []byte(`{"future":123}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err = store.Configure(true, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, path + ".bak"} {
		b, err := os.ReadFile(name)
		if err != nil || !strings.Contains(string(b), "future") {
			t.Fatal(name, err)
		}
	}
	fresh, err := a.LoadRecovery()
	if err != nil || !fresh.ManualResume || !fresh.ManualLimit || fresh.Turns["ws\x00chat-1"] != r {
		t.Fatal(fresh, err)
	}
	if err = fresh.Record(r, false); err != nil {
		t.Fatal(err)
	}
	again, err := a.LoadRecovery()
	if err != nil || len(again.Turns) != 0 {
		t.Fatal(again, err)
	}
}

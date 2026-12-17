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

func TestRecoveryLimitReachedForms(t *testing.T) {
	for _, message := range []string{
		"5-hour limit reached ∙ resets 3pm",
		"limit reached|1797494400",
		"Weekly limit reached",
	} {
		if !limitCause.MatchString(message) {
			t.Errorf("limit not recognized: %q", message)
		}
	}
	for _, message := range []string{
		"the task reached the limit",
		"unlimited reached",
		"context limit reached",
		"output token limit reached, shorten the reply",
	} {
		if limitCause.MatchString(message) {
			t.Errorf("normal text taken as a limit: %q", message)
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

func TestRecoveryResetWords(t *testing.T) {
	zone := time.FixedZone("here", 8*3600)
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, zone) // a Thursday, 06:00 UTC
	for _, tc := range []struct {
		message string
		delay   time.Duration
	}{
		{"You've hit your usage limit. Upgrade or try again in 3 days 4 hours 5 minutes.", 3*24*time.Hour + 4*time.Hour + 5*time.Minute},
		{"usage limit: try again in 2 days and 1 hour", 49 * time.Hour},
		{"usage limit: try again in 1 week", 7 * 24 * time.Hour},
		{"rate limit, retry in 1h30m", 90 * time.Minute},
		{"rate limit, try again in 1.5s", 1500 * time.Millisecond},
		{"rate limit, try again in about 2 hrs", 2 * time.Hour},
		{"429: please retry after 3 days", 72 * time.Hour},
		{"429 Retry-After: 120", 2 * time.Minute},
		{`429 {"resets_in_seconds":300}`, 5 * time.Minute},
		{"用量上限，3 天 4 小时后重置", 76 * time.Hour},
		{"限流，请在 5 分钟后重试", 5 * time.Minute},
		{"Claude AI usage limit reached|1797494400", time.Unix(1797494400, 0).Sub(now)},
		{"5-hour limit reached ∙ resets 3pm", time.Hour},
		{"You've hit your session limit · resets 3pm", time.Hour},
		{"You've hit your usage limit. Try again at 3:05 PM.", 65 * time.Minute},
		{"usage limit, resets 1pm", 23 * time.Hour},
		{"usage limit, resets 12am", 10 * time.Hour},
		{"usage limit, resets at 2pm", time.Minute},
		{"weekly limit, resets 8am (Europe/London)", 2 * time.Hour},
		{"usage limit, resets 07:30 UTC", 90 * time.Minute},
		{"usage limit, resets Dec 19 at 2pm", 48 * time.Hour},
		{"usage limit, try again at Jan 2nd, 2027 2:00 PM.", 16 * 24 * time.Hour},
		{"usage limit, resets Jan 2, 2pm", 16 * 24 * time.Hour},
		{"usage limit, resets Sat 2:00 PM", 48 * time.Hour},
		{"usage limit, resets at 2026-12-17 15:00:00", time.Hour},
		{"用量限额，重置时间：15:30", 90 * time.Minute},
		{"5-hour limit resets in 1 hour; usage limit resets in 3 days", 72 * time.Hour},
		// Not understood, or not said: no timer.
		{"usage limit, try again in 3", 0},
		{"usage limit, try again in 3 fortnights", 0},
		{"usage limit, resets 3pm PST", 0},
		{"usage limit, resets 3pm (Nowhere/Land)", 0},
		{"usage limit, resets in 90 days", 0},
		{"usage limit, resets 3", 0},
		{"usage limit, resets 25:00", 0},
		{"usage limit, try again later", 0},
	} {
		why, _ := json.Marshal(tc.message)
		reset, network := TurnFailure(json.RawMessage(fmt.Sprintf(`{"event":{"type":"turn/end","data":{"reason":{"kind":"error","message":%s}}}}`, why)), now)
		var got time.Duration
		if !reset.IsZero() {
			got = reset.Sub(now)
		}
		if got != tc.delay || network {
			t.Errorf("%s: %v, want %v (network %t)", tc.message, got, tc.delay, network)
		}
	}
}

func TestRecoveryDamagedFiles(t *testing.T) {
	a := &App{}
	a.Layout.Root = t.TempDir()
	dir := a.Layout.HostState()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("recovery-settings.json", `{"ManualResume":fal`)
	write("interrupted-turns.json", `{"a":{"Reset":"soon"}}`)
	store, err := a.LoadRecovery()
	if err != nil || store.Damaged == "" || !store.ManualResume || !store.ManualLimit || len(store.Turns) != 0 {
		t.Fatalf("%+v %v", store, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "interrupted-turns.json.corrupt")); err != nil || !strings.Contains(string(b), "soon") {
		t.Fatal("damaged file not kept", err)
	}
	if err := store.Record(RecoveryTurn{Workspace: "w", Session: "s"}, true); err != nil {
		t.Fatal(err)
	}
	// The next start is an ordinary one, with what the last one saved.
	if store, err = a.LoadRecovery(); err != nil || store.Damaged != "" || !store.ManualResume || len(store.Turns) != 1 {
		t.Fatalf("%+v %v", store, err)
	}
}

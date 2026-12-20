package app

import (
	"encoding/json"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

func TestNotificationSettingsDefaultsAndJSON(t *testing.T) {
	def := (NotificationSettings{}).Resolve()
	if !def.Enabled || !def.AgentTaskComplete || !def.AgentNeedsInput || def.TerminalBell || !def.SuppressWhenFocused {
		t.Fatalf("unexpected default booleans: %+v", def)
	}
	if def.Sound != NotificationSoundSystem || def.Volume != DefaultNotificationVolume || def.DockWaitingBadge {
		t.Fatalf("unexpected default sound/volume/badge: %+v", def)
	}

	// Explicit false and 0 survive JSON round-trip and override defaults.
	src := NotificationSettings{
		Enabled:             BoolPtr(false),
		AgentTaskComplete:   BoolPtr(false),
		AgentNeedsInput:     BoolPtr(false),
		TerminalBell:        BoolPtr(true),
		SuppressWhenFocused: BoolPtr(false),
		Sound:               NotificationSoundSonar,
		Volume:              IntPtr(0),
		DockWaitingBadge:    BoolPtr(true),
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	var dst NotificationSettings
	if err := json.Unmarshal(raw, &dst); err != nil {
		t.Fatal(err)
	}
	got := dst.Resolve()
	if got.Enabled || got.AgentTaskComplete || got.AgentNeedsInput || !got.TerminalBell || got.SuppressWhenFocused {
		t.Fatalf("explicit bools lost: %+v", got)
	}
	if got.Sound != NotificationSoundSonar || got.Volume != 0 || !got.DockWaitingBadge {
		t.Fatalf("explicit sound/volume/badge lost: %+v", got)
	}

	// Out-of-bounds volume clamps; unknown sound falls back to system; custom without path falls back to system.
	clamped := (NotificationSettings{
		Sound:  "unknown-sound",
		Volume: IntPtr(180),
	}).Resolve()
	if clamped.Sound != NotificationSoundSystem || clamped.Volume != 100 {
		t.Fatalf("normalization failed: %+v", clamped)
	}
	neg := (NotificationSettings{
		Sound:  NotificationSoundCustom,
		Volume: IntPtr(-20),
	}).Resolve()
	if neg.Sound != NotificationSoundSystem || neg.Volume != 0 {
		t.Fatalf("negative clamp / empty custom path failed: %+v", neg)
	}
	// Legacy custom path with empty sound resolves to custom.
	legacyCustom := (NotificationSettings{CustomSoundPath: "/tmp/a.wav"}).Resolve()
	if legacyCustom.Sound != NotificationSoundCustom {
		t.Fatalf("expected custom sound when custom path is set: %+v", legacyCustom)
	}
}

func TestValidateCustomSoundPath(t *testing.T) {
	dir := t.TempDir()
	wav := filepath.Join(dir, "chime.wav")
	if err := os.WriteFile(wav, []byte("RIFF"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCustomSoundPath(wav); err != nil {
		t.Fatalf("valid wav rejected: %v", err)
	}
	if err := ValidateCustomSoundPath(""); err == nil {
		t.Fatal("empty path accepted")
	}
	if err := ValidateCustomSoundPath("relative.wav"); err == nil {
		t.Fatal("relative path accepted")
	}
	txt := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(txt, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCustomSoundPath(txt); err == nil {
		t.Fatal("unsupported extension accepted")
	}
	if err := ValidateCustomSoundPath(filepath.Join(dir, "missing.mp3")); err == nil {
		t.Fatal("missing file accepted")
	}
	if err := ValidateCustomSoundPath(dir); err == nil {
		t.Fatal("directory accepted")
	}
}

func TestNotificationSettingsPersistence(t *testing.T) {
	dir := t.TempDir()
	a := &App{Layout: paths.Layout{Root: dir}}
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.Notifications = NotificationSettings{
		Enabled:             BoolPtr(true),
		AgentTaskComplete:   BoolPtr(false),
		AgentNeedsInput:     BoolPtr(true),
		TerminalBell:        BoolPtr(true),
		SuppressWhenFocused: BoolPtr(false),
		Sound:               NotificationSoundDing,
		Volume:              IntPtr(65),
		DockWaitingBadge:    BoolPtr(true),
	}
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	loaded, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	res := loaded.Notifications.Resolve()
	if !res.Enabled || res.AgentTaskComplete || !res.AgentNeedsInput || !res.TerminalBell || res.SuppressWhenFocused || res.Sound != NotificationSoundDing || res.Volume != 65 || !res.DockWaitingBadge {
		t.Fatalf("persisted notification settings mismatch: %+v", res)
	}
}

func TestNotificationPatchBacksUpAndPreservesSettings(t *testing.T) {
	a := &App{Layout: paths.Layout{Root: t.TempDir()}}
	path := a.Layout.Settings()
	old := []byte(`{"other":{"n":9007199254740993},"notifications":{"future":42,"enabled":true}}`)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveNotificationSettings(NotificationSettings{Enabled: BoolPtr(false), Volume: IntPtr(0)}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path + ".notifications.bak"); err != nil || string(b) != string(old) {
		t.Fatalf("backup = %q, %v", b, err)
	}
	var doc struct {
		Other         struct{ N int64 }
		Notifications struct {
			Future  int
			Enabled *bool
			Volume  *int
		}
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &doc) != nil || doc.Other.N != 9007199254740993 || doc.Notifications.Future != 42 || doc.Notifications.Enabled == nil || *doc.Notifications.Enabled || doc.Notifications.Volume == nil || *doc.Notifications.Volume != 0 {
		t.Fatalf("settings = %s, %v", b, err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveNotificationSettings(NotificationSettings{}); err == nil {
		t.Fatal("overwrote malformed settings")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{" {
		t.Fatalf("changed malformed file %q", b)
	}
}

func TestNotificationSettingsAreLocal(t *testing.T) {
	local := Settings{Notifications: NotificationSettings{CustomSoundPath: "private.wav", TerminalBell: BoolPtr(true)}}
	redacted := redactSettingsSecrets(local)
	if !reflect.DeepEqual(redacted.Notifications, NotificationSettings{}) {
		t.Fatal("desktop settings sent to peer")
	}
	redacted.Notifications.CustomSoundPath = "remote.wav"
	if restored := restoreSettingsSecrets(redacted, local); !reflect.DeepEqual(restored.Notifications, local.Notifications) {
		t.Fatal("peer replaced local sound path")
	}
}

func TestNotificationCardCategories(t *testing.T) {
	a := &App{}
	for state, kind := range map[string]string{"done": "done", "failed": "failed", "cancelled": "stopped", "waiting": "question", "awaiting_start": "question"} {
		a.alertTransition("test", "42", "running", state)
		got := a.RecentAlerts()[0]
		if got.Kind != kind || got.Session != TaskSessionID("test", "42") {
			t.Fatalf("%s: %+v", state, got)
		}
		b, err := json.Marshal(got)
		if err != nil || !strings.Contains(string(b), `"session":"`+got.Session+`"`) {
			t.Fatal("session missing from alert")
		}
		var decoded mesh.TaskAlert
		if json.Unmarshal(b, &decoded) != nil || decoded.Session != got.Session {
			t.Fatalf("alert session round trip: %s", b)
		}
	}
}

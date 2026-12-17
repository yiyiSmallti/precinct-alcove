package app

import (
	"encoding/json"
	"os"
	"path/filepath"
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

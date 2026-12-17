package speech

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// macOS kills an app that asks for the microphone without saying why, and
// the hardened runtime gives none to one signed without the entitlement.
func TestAppMayUseTheMicrophone(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "mygo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MacOS struct {
			Entitlements string
			InfoPlist    map[string]any
		} `json:"macos"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if why, _ := cfg.MacOS.InfoPlist["NSMicrophoneUsageDescription"].(string); why == "" {
		t.Error("mygo.json: no NSMicrophoneUsageDescription")
	}
	ent, err := os.ReadFile(filepath.Join(root, cfg.MacOS.Entitlements))
	if err != nil || !strings.Contains(string(ent), "com.apple.security.device.audio-input") {
		t.Errorf("entitlements %q: %v", cfg.MacOS.Entitlements, err)
	}
}

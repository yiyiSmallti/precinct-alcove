package bots

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAutomationPatchPreservesFieldsAndBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot.json")
	raw := []byte(`{"brain":{"future":true},"triggers":[{"kind":"chat","future":"chat"},{"kind":"schedule","cron":"0 9 * * *","id":"x","future":"keep"}]}`)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	before := []Trigger{{Kind: "chat"}, {Kind: "schedule", Cron: "0 9 * * *", ID: "x"}}
	after := append([]Trigger(nil), before...)
	after[1].Paused = true
	if err := WriteSchedules(path, "triggers", before, after); err != nil {
		t.Fatal(err)
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil || string(bak) != string(raw) {
		t.Fatal("missing backup", err)
	}
	out, _ := os.ReadFile(path)
	var got struct {
		Brain    struct{ Future bool }
		Triggers []struct {
			Future string
			Paused bool
		}
	}
	if json.Unmarshal(out, &got) != nil || !got.Brain.Future || len(got.Triggers) != 2 || got.Triggers[0].Future != "chat" || got.Triggers[1].Future != "keep" || !got.Triggers[1].Paused {
		t.Fatal(string(out))
	}
	if WriteSchedules(path, "triggers", before, nil) == nil {
		t.Fatal("stale update accepted")
	}
}

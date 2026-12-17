package keybindings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keybindings.json")
	raw := []byte(`{"future":{"v":42},"tasks":["Mod+R"]}`)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	stale, _ := Load(dir)
	if err := f.Set("tasks", []string{}); err != nil {
		t.Fatal(err)
	}
	if err := stale.Set("tasks", nil); err == nil {
		t.Fatal("overwrote newer file")
	}
	if b, err := os.ReadFile(path + ".bak"); err != nil || string(b) != string(raw) {
		t.Fatalf("backup %q: %v", b, err)
	}
	f, err = Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := f.Get("tasks"); err != nil || k == nil || len(k) != 0 {
		t.Fatalf("disabled %v: %v", k, err)
	}
	if err := f.Set("tasks", nil); err != nil {
		t.Fatal(err)
	}
	if k, _ := f.Get("tasks"); k != nil || f.values["future"] == nil {
		t.Fatal("reset or unknown property lost")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("accepted corrupt JSON")
	}
}

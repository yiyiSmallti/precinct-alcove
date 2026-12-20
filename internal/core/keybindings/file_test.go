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
	if k, _ := f.Get("tasks"); len(k) != 1 || k[0] != "Mod+R" || !f.Shared("tasks") || f.values["future"] == nil || f.Shared("platforms") {
		t.Fatal("the entry for every system or an unknown property was lost")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("accepted corrupt JSON")
	}
}

func TestPlatformSections(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keybindings.json")
	write := func(s string) *File {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	defer func(old string) { system = old }(system)
	system = "darwin"
	f := write(`{"tasks":["Mod+R"],"platforms":{"windows":{"tasks":["Ctrl+Alt+T"]}}}`)
	if k, _ := f.Get("tasks"); len(k) != 1 || k[0] != "Mod+R" {
		t.Fatalf("shared entry %v", k)
	}
	if err := f.Set("tasks", []string{"DoubleTap+Shift"}); err != nil {
		t.Fatal(err)
	}
	for sys, want := range map[string]string{"darwin": "DoubleTap+Shift", "windows": "Ctrl+Alt+T", "linux": "Mod+R"} {
		system = sys
		again, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if k, _ := again.Get("tasks"); len(k) != 1 || k[0] != want {
			t.Errorf("%s: %v, want %s", sys, k, want)
		}
	}
	for _, bad := range []string{`{"platforms":[]}`, `{"platforms":null}`, `{"platforms":{"darwin":["x"]}}`} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

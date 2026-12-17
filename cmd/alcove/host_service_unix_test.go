//go:build !windows

package main

import (
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestHostUnits(t *testing.T) {
	for _, tc := range []struct{ platform, want string }{{"darwin", "a&amp;b %i"}, {"linux", "a&b %%i"}} {
		_, body, err := hostUnit(tc.platform, "/opt/a&b %i/alcove", "/tmp/user path")
		if err != nil || !strings.Contains(body, tc.want) || !strings.Contains(body, "--quiet") || !strings.Contains(body, "ALCOVE_DATA_DIR") {
			t.Fatal(body, err)
		}
		if got := unitData(tc.platform, body); got != "/tmp/user path" {
			t.Fatal(tc.platform, got)
		}
		if _, body, _ = hostUnit(tc.platform, "/x", `/a&b "c" 100%/d`); unitData(tc.platform, body) != `/a&b "c" 100%/d` {
			t.Fatal(unitData(tc.platform, body))
		}
		if _, _, err = hostUnit(tc.platform, "/opt/name\nExecStart=/bad", "/x"); err == nil {
			t.Fatal("newline in unit")
		}
	}
}

// The service managers are faked: nothing is installed on this computer.
func TestHostServiceLifecycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ALCOVE_DATA_DIR", t.TempDir())
	var calls []string
	loaded := false
	real := runManager
	defer func() { runManager = real }()
	runManager = func(bin string, args ...string) (string, error) {
		call := bin + " " + strings.Join(args, " ")
		calls = append(calls, call)
		switch {
		case strings.Contains(call, "bootstrap"), strings.Contains(call, "enable --now"):
			loaded = true
		case strings.Contains(call, "bootout"), strings.Contains(call, "disable --now"):
			loaded = false
		case strings.Contains(call, "print"), strings.Contains(call, "is-active"):
			if !loaded {
				return "", errors.New("not loaded")
			}
			return map[string]string{"darwin": "state = running", "linux": "active"}[runtime.GOOS], nil
		}
		return "", nil
	}
	if on, _ := hostServiceState(); on {
		t.Fatal("installed already")
	}
	for range 2 { // installing again is harmless
		if err := installHostService("/opt/alcove/alcove", false); err != nil {
			t.Fatal(err)
		}
	}
	if on, state := hostServiceState(); !on || state != "正在运行" {
		t.Fatal(on, state)
	}
	if n := len(slices.DeleteFunc(slices.Clone(calls), func(s string) bool { return !strings.Contains(s, "bootstrap") })); runtime.GOOS == "darwin" && n != 1 {
		t.Fatal(calls)
	}
	// The management commands find the service's data without being told.
	want := os.Getenv("ALCOVE_DATA_DIR")
	t.Setenv("ALCOVE_DATA_DIR", "")
	if got, err := hostCommandData(); err != nil || got != want {
		t.Fatal(got, err)
	}
	t.Setenv("ALCOVE_DATA_DIR", want)
	if err := installHostService("/somewhere/else", false); err == nil {
		t.Fatal("replaced a different unit")
	}
	if err := uninstallHostService(); err != nil {
		t.Fatal(err)
	}
	path, _ := hostUnitPath()
	if _, err := os.Stat(path); err == nil || loaded {
		t.Fatal("still installed")
	}
	if err := uninstallHostService(); err == nil {
		t.Fatal("removed twice")
	}
}

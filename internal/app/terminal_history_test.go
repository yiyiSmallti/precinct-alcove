//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// With a history per folder, a shell lists what was typed in its own folder
// before, and not what was typed in another, also where the user's startup
// files name a history of their own.
func TestTerminalHistoryPerFolder(t *testing.T) {
	for _, sh := range []string{"/bin/zsh", "/bin/bash"} {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			if _, err := os.Stat(sh); err != nil {
				t.Skip(sh, "unavailable")
			}
			home, one, two := t.TempDir(), t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("SHELL_SESSIONS_DISABLE", "1")
			os.Unsetenv("HISTFILE")
			rc := "HISTFILE=$HOME/own_history\nHISTSIZE=100\nSAVEHIST=100\nPS1='ready> '\n"
			if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(rc), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("PS1='ready> '\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			p, err := termconfig.Read(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			p.Shell, p.ScopeHistory = sh, true
			run := func(dir, line string) string {
				t.Helper()
				l := termsess.Launch{Program: termsess.Shell, Dir: dir, SettingsFile: filepath.Join(t.TempDir(), "settings.json")}
				conn, err := progstatus.NewConn(TerminalCommand(l, p), dir, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				var out strings.Builder
				done := make(chan struct{})
				go func() {
					defer close(done)
					b := make([]byte, 4096)
					sent := false
					for {
						n, err := conn.Read(b)
						out.Write(b[:n])
						if !sent && strings.Contains(out.String(), "ready>") {
							sent = true
							conn.Write([]byte(line + "\rhistory\rexit\r"))
						}
						if err != nil {
							return
						}
					}
				}()
				select {
				case <-done:
				case <-time.After(20 * time.Second):
					t.Fatal("the shell did not end")
				}
				return out.String()
			}
			run(one, "echo first-folder")
			if got := run(two, "echo second-folder"); strings.Contains(got, "first-folder") {
				t.Errorf("another folder's history: %q", got)
			}
			if got := run(one, "echo again"); !strings.Contains(got, "first-folder") || strings.Contains(got, "second-folder") {
				t.Errorf("not this folder's history: %q", got)
			}
			if _, err := os.Stat(filepath.Join(home, "own_history")); err == nil {
				b, _ := os.ReadFile(filepath.Join(home, "own_history"))
				if strings.Contains(string(b), "folder") {
					t.Errorf("wrote the user's own history: %q", b)
				}
			}
			p.ScopeHistory = false
			if got := run(one, "echo plain"); strings.Contains(got, "first-folder") {
				t.Errorf("kept apart with the preference off: %q", got)
			}
		})
	}
}

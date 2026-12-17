//go:build !windows

package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/aivault"
)

// Exercise the real PTY launcher. No login files or installed CLIs.
func TestAIHistoryResume(t *testing.T) {
	for _, tc := range []struct{ agent, view, want string }{
		{"gemini", viewTerminal, "--resume external-1"},
		{"claude", viewConversation, "--resume external-1"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			bin, dir := t.TempDir(), t.TempDir()
			shell := filepath.Join(bin, "login")
			if err := os.WriteFile(shell, []byte("#!/bin/sh\nexec /bin/sh -c \"$3\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, tc.agent), []byte("#!/bin/sh\nprintf '%s' \"$*\" > invocation\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SHELL", shell)
			t.Setenv("PATH", bin+":/bin:/usr/bin")
			s, tt := newShell(t)
			t.Cleanup(s.HangUpTerminals)
			s.agents.report = &agents.Report{}
			path := filepath.Join(dir, "record.jsonl")
			if err := os.WriteFile(path, []byte(`{"type":"user","message":{"role":"user","content":"前一轮"}}`+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			row := aivault.Session{Agent: tc.agent, ID: "external-1", Dir: dir, Title: "继续工作", Path: path}
			s.mu.Lock()
			s.continueHistory(row, dir, tc.view, "")
			s.mu.Unlock()
			until(t, tt, s, func() bool {
				if s.history.busy {
					return false
				}
				if s.history.problem != "" {
					return true
				}
				v := s.pageView()
				if v == nil {
					return true
				}
				k := v.tasks[v.current]
				return k == nil || k.term == nil || !k.term.launching && k.term.term == nil
			})
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.history.problem != "" {
				t.Fatal(s.history.problem)
			}
			v := s.pageView()
			k := v.tasks[v.current]
			if k == nil || k.term == nil || k.term.err != "" || k.term.missing || k.meta.Terminal.AgentSession != row.ID || k.meta.Terminal.View != tc.view {
				t.Fatalf("resume failed: %+v", k)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "invocation")); err != nil || !strings.HasPrefix(string(got), tc.want) {
				t.Fatalf("resume args %q: %v", got, err)
			}
			s.resumeHistory(v, row, tc.view)
			if len(v.tasks) != 1 {
				t.Fatal("duplicate resume")
			}
		})
	}
}

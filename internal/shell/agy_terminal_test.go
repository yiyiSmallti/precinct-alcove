package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestAgyScreenState(t *testing.T) {
	readyScreen := "Antigravity CLI 1.5.29\nAuto is now the default agent mode\nesc to dismiss\n> Auto mode: edits & safe commands auto-approved (shift+tab to cycle)\n? for shortcuts   auto · Gemini 4 Neon · high"
	if !agyReady(readyScreen) {
		t.Fatal("expected agy startup screen with '? for shortcuts' to be ready")
	}
	if agyDialog(readyScreen) {
		t.Fatal("dismissible startup banner must not be treated as a blocking dialog")
	}

	permScreen := "Run command rm -rf?\nAllow once  Always allow  Deny\n? for shortcuts"
	if !agyDialog(permScreen) {
		t.Fatal("expected permission prompt to be detected as blocking dialog")
	}
	if agyReady(permScreen) {
		t.Fatal("screen with blocking dialog must not be ready")
	}
}

func TestAgyTermViewAndConvertBlocked(t *testing.T) {
	tk := &taskView{
		meta: tasks.Task{
			ID:       "t-agy",
			Terminal: &tasks.Terminal{Program: termsess.Agy, View: viewConversation},
		},
		term: &termState{},
	}
	if got := termView(tk); got != viewConversation {
		t.Fatalf("default termView(agy) = %q, want %q", got, viewConversation)
	}
	tk.meta.Terminal.View = viewTerminal
	if got := termView(tk); got != viewTerminal {
		t.Fatalf("switched termView(agy) = %q, want %q", got, viewTerminal)
	}

	s := &Shell{}
	if got := s.convertBlocked(&wsView{}, tk); got != "-" {
		t.Fatalf("convertBlocked(agy) = %q, want -", got)
	}
	if got := s.switchBlocked(tk); got != "" {
		t.Fatalf("switchBlocked(local agy) = %q, want empty", got)
	}
	// Resident host mode (isRemote && showsHost) must also allow switching agents.
	s.hostID = "host-local"
	s.remote.activeID = "host-local"
	if got := s.switchBlocked(tk); got != "" {
		t.Fatalf("switchBlocked(host agy) = %q, want empty", got)
	}
	// Another remote device (not resident host) stays hidden.
	s.remote.activeID = "other-device"
	if got := s.switchBlocked(tk); got != "-" {
		t.Fatalf("switchBlocked(other remote) = %q, want -", got)
	}
}

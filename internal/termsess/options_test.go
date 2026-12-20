package termsess

import (
	"slices"
	"testing"
)

func TestCLIOptions(t *testing.T) {
	for _, tt := range []struct {
		launch Launch
		want   []string
	}{
		{Launch{Program: Agy, LogFile: "file", Options: Options{Model: "neon", Mode: "plan", Effort: "none", Sandbox: true}}, []string{"agy", "--model", "neon", "--mode", "plan", "--effort", "none", "--sandbox", "--log-file", "file"}},
		{Launch{Program: Codex, Options: Options{Mode: "read-only", Effort: "high"}}, []string{"codex", "--sandbox", "read-only", "-c", `model_reasoning_effort="high"`}},
		{Launch{Program: Claude, AgentSession: "id", Options: Options{Mode: "acceptEdits"}}, []string{"claude", "--permission-mode", "acceptEdits", "--session-id", "id"}},
		{Launch{Program: "gemini", Argv: []string{"gemini", "-i", "msg"}, Options: Options{Model: "test", Mode: "plan"}}, []string{"gemini", "--model", "test", "--approval-mode", "plan", "-i", "msg"}},
		{Launch{Program: Claude, Resume: true, AgentSession: "id", Options: Options{Mode: "plan"}}, []string{"claude", "--resume", "id"}},
		{Launch{Program: Codex, Options: Options{Model: "--bad", Mode: "invalid", Effort: "invalid", Sandbox: true}}, []string{"codex"}},
	} {
		if got := tt.launch.Args(); !slices.Equal(got, tt.want) {
			t.Errorf("got %q want %q", got, tt.want)
		}
	}
}

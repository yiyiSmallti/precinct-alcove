package mesh

import (
	"encoding/json"
	"strings"
	"testing"
)

// A desktop without the assistant (older, or the plugin not installed)
// leaves both fields out, so an older phone reads the snapshot as before;
// one with it says so and names the sessions its approvals wait in.
func TestSnapshotAssistantFieldsOmitEmpty(t *testing.T) {
	raw, err := json.Marshal(Snapshot{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "assistant") {
		t.Fatalf("empty assistant fields are not omitted: %s", raw)
	}
	raw, _ = json.Marshal(Snapshot{Assistant: true, AssistantSessions: []string{"task-a", "task-b"}})
	var got struct {
		Assistant         bool     `json:"assistant"`
		AssistantSessions []string `json:"assistantSessions"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || !got.Assistant || strings.Join(got.AssistantSessions, ",") != "task-a,task-b" {
		t.Fatalf("snapshot = %s (%v)", raw, err)
	}
	// Only the flag, no sessions: the list is left out.
	raw, _ = json.Marshal(Snapshot{Assistant: true})
	if strings.Contains(string(raw), "assistantSessions") {
		t.Fatalf("an empty session list is not omitted: %s", raw)
	}
}

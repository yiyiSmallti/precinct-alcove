package termsess

import (
	"encoding/json"
	"strings"
)

// A permission request answered in the program's own terminal has no answer
// Alcove sees: its outcome is read from the transcript afterwards (ADR 0013
// §3) by the id of the call it was about (Conversation.PermissionOutcome).
// The window's and the resident host's sessions both settle it so.

// PermissionReason is a request's line for its card and its ledger event:
// what the tool says it wants to do, or "".
func PermissionReason(tool string, input json.RawMessage) string {
	var m map[string]any
	json.Unmarshal(input, &m)
	for _, k := range []string{"description", "reason", "justification"} {
		if s, _ := m[k].(string); strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

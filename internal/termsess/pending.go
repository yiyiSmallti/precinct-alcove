package termsess

import (
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A permission request answered in the program's own terminal has no answer
// Alcove sees: its outcome is read from the transcript afterwards (ADR 0013
// §3). The window's and the resident host's sessions both settle it so.

// OpenCall is the newest unfinished call of tool among es, or nil: the one
// a permission request arriving after it is about.
func OpenCall(es []*events.Entry, tool string) *events.Entry {
	for i := len(es) - 1; i >= 0; i-- {
		if e := es[i]; e.Kind == events.Tool && e.ToolName == tool && !e.Done {
			return e
		}
	}
	return nil
}

// PendingOutcome is what the transcript shows of a request for tool asked
// when the conversation had after entries (entry: the call it was about,
// when already there): allow (the tool ran), deny (refused), unknown (its
// turn was stopped), "" while it shows nothing yet.
func PendingOutcome(es []*events.Entry, tool string, after int, entry *events.Entry) string {
	var done *events.Entry
	if entry != nil {
		if entry.Done {
			done = entry
		}
	} else {
		for i := min(after, len(es)); i < len(es); i++ {
			if e := es[i]; e.Kind == events.Tool && e.ToolName == tool && e.Done {
				done = e
				break
			}
		}
	}
	switch {
	case done == nil:
		return ""
	case done.IsError && done.Result == InterruptedResult:
		return "unknown"
	case done.IsError && Refused(done.Result):
		return "deny"
	default:
		return "allow"
	}
}

// Refused reports whether a tool's error result is the user's refusal.
func Refused(result string) bool {
	r := strings.ToLower(result)
	for _, w := range []string{"doesn't want to proceed", "does not want to proceed", "rejected", "denied", "declined", "拒绝"} {
		if strings.Contains(r, w) {
			return true
		}
	}
	return false
}

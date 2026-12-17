package termsess

import (
	"encoding/json"
	"runtime"
	"strings"
)

const windows = runtime.GOOS == "windows"

// PluginLaunch is what Alcove's plugins made of a launch (their hooks).
type PluginLaunch struct {
	// Raw is a command line for the shell in place of Args; "" keeps them.
	Raw string
	// ExtraEnv are variables to add, KEY=value.
	ExtraEnv []string
	// AllTools has claude report every tool call, not its dialogs alone.
	AllTools bool
}

// CommandLine is the program's own command line as the user's shell takes
// it: what a plugin is shown and may rewrite.
func (l Launch) CommandLine() string {
	args := l.Args()
	out := make([]string, len(args))
	for i, a := range args {
		if windows {
			out[i] = "'" + strings.ReplaceAll(a, "'", "''") + "'"
		} else {
			out[i] = shQuote(a)
		}
	}
	line := strings.Join(out, " ")
	if windows && line != "" {
		line = "& " + line
	}
	return line
}

// kept leaves out of the dropped variables those a plugin gave a value.
func (l Launch) kept(drop []string) []string {
	set := map[string]bool{}
	for _, kv := range l.ExtraEnv {
		k, _, _ := strings.Cut(kv, "=")
		set[k] = true
	}
	var out []string
	for _, k := range drop {
		if !set[k] {
			out = append(out, k)
		}
	}
	return out
}

// ValidEnvName reports whether k can name an environment variable.
func ValidEnvName(k string) bool { return validName(k) }

// ToolDenied is a PreToolUse hook's output that refuses the call; the agent
// is told why.
func ToolDenied(why string) []byte {
	return preToolUse(map[string]any{"permissionDecision": "deny", "permissionDecisionReason": why})
}

// ToolInput is a PreToolUse hook's output that changes the call's input and
// leaves asking the user as it was.
func ToolInput(input json.RawMessage) []byte {
	return preToolUse(map[string]any{"updatedInput": input})
}

func preToolUse(fields map[string]any) []byte {
	fields["hookEventName"] = "PreToolUse"
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": fields})
	return b
}

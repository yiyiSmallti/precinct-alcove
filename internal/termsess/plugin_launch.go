package termsess

import (
	"encoding/json"
	"runtime"
	"slices"
	"strings"
)

const windows = runtime.GOOS == "windows"

// PluginLaunch is what Alcove's plugins made of a launch (their hooks).
type PluginLaunch struct {
	// Raw is a command line for the shell in place of Args; "" keeps them.
	Raw string
	// PluginEnv are variables to add, KEY=value, after the user's own
	// (Launch.ExtraEnv).
	PluginEnv []string
	// AllTools has claude report every tool call, not its dialogs alone.
	AllTools bool
}

// CommandLine is the program's own command line as the user's shell takes
// it: what a plugin is shown and may rewrite.
func (l Launch) CommandLine() string {
	return CommandLine(l.Args())
}

// CommandLine is args as the user's shell takes them.
func CommandLine(args []string) string {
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

// addedEnv is what the user's settings for the agent and then the plugins
// add: of two values for a name the later holds.
func (l Launch) addedEnv() []string {
	return slices.Concat(l.ExtraEnv, l.PluginEnv)
}

// kept leaves out of the dropped variables those the user's settings or a
// plugin gave a value.
func (l Launch) kept(drop []string) []string {
	for _, kv := range l.addedEnv() {
		key, _, _ := strings.Cut(kv, "=")
		drop = slices.DeleteFunc(drop, func(k string) bool { return strings.EqualFold(k, key) })
	}
	return drop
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

package shell

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

const (
	noMatches        = "未找到匹配项"
	missingPath      = "路径检查未命中"
	recoveredCommand = "已恢复"
)

// Keep presentation separate from the durable failure and its original output.
// A long transcript can be painted many times between command completions.
type commandFeedbackCache struct {
	last            *events.Entry
	count, finished int
	notes           map[*events.Entry]string
	past            map[*events.Entry]bool
}

func (tk *taskView) unresolved(e *events.Entry) bool {
	return e.IsError && tk.commandNote(e) == ""
}

// blocking reports whether a failed step is one the work stopped on: a
// failure with no note (recovered, an expected negative) that no later step
// of its turn got past. Only such a step paints its group and its turn as
// failed; one the work went on from stays red on its own row alone.
func (tk *taskView) blocking(e *events.Entry) bool {
	if !tk.unresolved(e) {
		return false
	}
	c := tk.feedback()
	return c == nil || !c.past[e]
}

// gotPast reports whether the work went on past a failed command: a later
// step of its turn succeeded.
func (tk *taskView) gotPast(e *events.Entry) bool {
	if !e.IsError || tk == nil || tk.cut[e.Key] {
		return false
	}
	c := tk.feedback()
	return c != nil && c.past[e]
}

func (tk *taskView) commandNote(e *events.Entry) string {
	if !e.IsError || tk == nil || tk.session == nil || !commandTool(e.ToolName) || tk.cut[e.Key] {
		return ""
	}
	if c := tk.feedback(); c != nil {
		return c.notes[e]
	}
	return ""
}

// feedback is the session's command notes and the failures it got past,
// worked out again only when the transcript changed.
func (tk *taskView) feedback() *commandFeedbackCache {
	if tk == nil || tk.session == nil {
		return nil
	}
	entries := tk.session.Entries
	if len(entries) == 0 {
		return nil
	}
	c := &tk.commandFeedback
	if c.count != len(entries) || c.last != entries[len(entries)-1] || c.finished != tk.session.Finished {
		*c = commandFeedbackCache{entries[len(entries)-1], len(entries), tk.session.Finished, commandNotes(entries), failuresPassed(entries)}
	}
	return c
}

// failuresPassed are the failed commands of the main thread a later step of
// the same turn succeeded after: the work went on, so the failure did not
// stop it. A user's message or a notice ends a turn's reach.
func failuresPassed(entries []*events.Entry) map[*events.Entry]bool {
	past := make(map[*events.Entry]bool)
	var open []*events.Entry
	for _, e := range entries {
		if e.Kind == events.User || e.Kind == events.Notice {
			open = open[:0]
			continue
		}
		if e.Kind != events.Tool || !e.Done || e.Streaming || e.Agent != "" {
			continue
		}
		if e.IsError {
			if commandTool(e.ToolName) {
				open = append(open, e)
			}
			continue
		}
		if _, failed := exitedNonZero(e); failed {
			continue
		}
		for _, f := range open {
			past[f] = true
		}
		open = open[:0]
	}
	return past
}

func commandExit(e *events.Entry) (string, bool) {
	if e.ExitCode != nil {
		return strconv.Itoa(*e.ExitCode), true
	}
	return exitStatus(e.Result)
}

// Ignore operators inside literal arguments (e.g. grep -E 'a|b'). Leave
// substitutions and ambiguous quoting alone so they cannot hide a failure.
var probeLiteral = regexp.MustCompile(`'[^']*'|"[^"$\x60\\]*"`)

// Only a single, quiet predicate with status 1 is an expected negative.
// Compound commands, diagnostics and unknown exit codes stay visible.
func probeNote(cmd string, e *events.Entry) string {
	code, ok := commandExit(e)
	if !ok || code != "1" {
		return ""
	}
	output := strings.TrimSpace(e.Result)
	if e.ExitCode == nil && exitLine.MatchString(output) {
		output = ""
	}
	if output != "" && output != "(no output)" {
		return ""
	}
	cmd = strings.TrimSpace(innerCommand(cmd))
	if strings.Contains(cmd, "\\'") || strings.Contains(cmd, "\\\"") {
		return ""
	}
	cmd = probeLiteral.ReplaceAllString(cmd, "arg")
	if strings.ContainsAny(cmd, ";&|<>\n\r`$(){}") {
		return ""
	}
	words := strings.Fields(cmd)
	if len(words) < 2 {
		return ""
	}
	switch words[0] {
	case "grep", "rg":
		return noMatches
	case "git":
		if len(words) > 2 && words[1] == "grep" {
			return noMatches
		}
	case "test", "[":
		if (words[0] == "test" && len(words) == 3 || words[0] == "[" && len(words) == 4 && words[3] == "]") &&
			(words[1] == "-f" || words[1] == "-e" || words[1] == "-d") {
			return missingPath
		}
	}
	return ""
}

type commandKey struct{ tool, dir, cmd string }

func commandNotes(entries []*events.Entry) map[*events.Entry]string {
	notes := make(map[*events.Entry]string)
	pending := make(map[commandKey][]*events.Entry)
	queries := make(map[commandKey][]*events.Entry)
	for _, e := range entries {
		if e.Kind == events.User || e.Kind == events.Notice {
			clear(pending)
			clear(queries)
			continue
		}
		if e.Kind != events.Tool || !e.Done || e.Streaming || e.Agent != "" || !commandTool(e.ToolName) || (!e.IsError && len(pending)+len(queries) == 0) {
			continue
		}
		var a struct{ Command, Cmd, Cwd, Workdir string }
		if json.Unmarshal([]byte(e.Args), &a) != nil {
			continue
		}
		if a.Command == "" {
			a.Command = a.Cmd
		}
		if a.Cwd == "" {
			a.Cwd = a.Workdir
		}
		if a.Command == "" {
			continue
		}
		key := commandKey{e.ToolName, a.Cwd, a.Command}
		if e.IsError {
			if label := probeNote(a.Command, e); label != "" {
				notes[e] = label
				continue
			}
			pending[key] = append(pending[key], e)
			if revisionFailure.MatchString(strings.TrimSpace(e.Result)) {
				if q := revisionQuery(a.Command, true); q != "" {
					key.cmd = q
					queries[key] = append(queries[key], e)
				}
			}
			continue
		}
		if (e.ExitCode != nil && *e.ExitCode != 0) || commandOutcome(e) != "" || strings.Contains(e.Result, "fatal: ") {
			continue
		}
		for _, f := range pending[key] {
			notes[f] = recoveredCommand
		}
		delete(pending, key)
		if len(queries) > 0 {
			key.cmd = revisionQuery(a.Command, false)
			if key.cmd != "" && len(hashLine.FindAllString(e.Result, -1)) == strings.Count(key.cmd, "\n") {
				for _, f := range queries[key] {
					notes[f] = recoveredCommand
				}
				delete(queries, key)
			}
		}
	}
	return notes
}

var (
	revisionFailure = regexp.MustCompile(`^(fatal: Needed a single revision\s*)+$`)
	hashLine        = regexp.MustCompile(`(?m)^[0-9a-f]{4,64}$`)
	revisionPart    = regexp.MustCompile(`\s*(?:&&|;)\s*`)
	assignment      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*='[^']*'$`)
	fetchOrigin     = regexp.MustCompile(`^git fetch(?: -q| --quiet)? [A-Za-z0-9._/-]+$`)
	logPreview      = regexp.MustCompile(`^git log --oneline [a-zA-Z0-9_./~-]+( \| head( -[0-9]+)?)?$`)
	simpleRef       = regexp.MustCompile(`^[a-zA-Z0-9_./~-]+$`)
)

// A corrected rev-parse can split one invalid query into several reads.
// Match the ordered directories and refs, and require an ID per ref.
// Reject unknown shell fragments instead of guessing what they did.
func revisionQuery(cmd string, failed bool) string {
	if !strings.Contains(cmd, "git rev-parse --short ") {
		return ""
	}
	var b strings.Builder
	dir, prev := "", ""
	for _, part := range revisionPart.Split(strings.TrimSpace(innerCommand(cmd)), -1) {
		switch {
		case part == "cd - >/dev/null" && dir != "":
			dir, prev = prev, dir
		case strings.HasPrefix(part, "cd /") && simpleRef.MatchString(part[3:]):
			dir, prev = part[3:], dir
		case failed && (fetchOrigin.MatchString(part) || assignment.MatchString(part) && !strings.HasPrefix(part, "GIT_")):
		case logPreview.MatchString(part):
		case strings.HasPrefix(part, "git rev-parse --short "):
			refs := strings.Fields(strings.TrimPrefix(part, "git rev-parse --short "))
			if len(refs) == 0 || (len(refs) > 1) != failed {
				return ""
			}
			for _, ref := range refs {
				if !simpleRef.MatchString(ref) || strings.HasPrefix(ref, "-") {
					return ""
				}
				b.WriteString(dir + " " + ref + "\n")
			}
		default:
			return ""
		}
	}
	return b.String()
}

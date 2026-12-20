package shell

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// unsettled reports whether continuing the turn could repeat something: a
// step that may have an effect has no result yet, a subagent is at work, or
// the user is being asked. A step whose result came is in the session, so a
// continuation knows of it.
func (s *Shell) unsettled(v *wsView, t *taskView, w *turnWatch) bool {
	if t.run != nil || v.waiting(t) || t.session.AgentsRunning() > 0 {
		return true
	}
	entries := t.session.Entries
	for _, e := range entries[min(w.from, len(entries)):] {
		// A call still being written has not been made.
		if e.Kind == events.Tool && !e.Done && !e.Streaming && !readOnlyStep(e) {
			return true
		}
	}
	return false
}

// noteUnsettled brings the saved record of a running turn up to date.
func (s *Shell) noteUnsettled(v *wsView, t *taskView, w *turnWatch) {
	if now := s.unsettled(v, t, w); now != w.record.Confirm {
		w.record.Confirm = now
		s.persistTurn(w.record, true)
	}
}

// readOnlyStep reports whether a call only looks, so doing it twice is the
// same as once. A tool it does not know may do anything.
func readOnlyStep(e *events.Entry) bool {
	if commandTool(e.ToolName) {
		return readOnlyCommand(innerCommand(firstString(e.Args, "command", "cmd")))
	}
	switch strings.ToLower(e.ToolName) {
	case "read", "read_file", "view", "ls", "list", "list_dir", "list_files", "glob", "grep", "search",
		"websearch", "web_search", "webfetch", "web_fetch", "browser_snapshot", "browser_screenshot":
		return true
	}
	return false
}

var sedPrint = regexp.MustCompile(`^[0-9]+(,([0-9]+|\$))?p$`)

// readOnlyCommand knows the few shell commands agents read files with. All
// that it cannot follow, a redirection or a substitution for one, is not.
func readOnlyCommand(cmd string) bool {
	parts, ok := shellWords(cmd)
	if !ok || len(parts) == 0 {
		return false
	}
	for _, words := range parts {
		if !readOnlyWords(words) {
			return false
		}
	}
	return true
}

func readOnlyWords(words []string) bool {
	args := words[1:]
	none := func(prefixes ...string) bool {
		for _, a := range args {
			for _, p := range prefixes {
				if strings.HasPrefix(a, p) {
					return false
				}
			}
		}
		return true
	}
	switch filepath.Base(words[0]) {
	case "cat", "ls", "head", "tail", "wc", "pwd", "grep", "egrep", "fgrep", "stat", "file", "du", "df",
		"which", "basename", "dirname", "nl", "cut", "tr", "echo", "true", "cd":
		return true
	case "rg":
		return none("--pre", "--hostname-bin")
	case "find":
		return none("-exec", "-ok", "-delete", "-fprint", "-fls")
	case "sed":
		return len(args) >= 2 && args[0] == "-n" && sedPrint.MatchString(args[1]) && none("-i", "--in-place", "-e", "-f", "--expression", "--file")
	case "git":
		if len(args) == 0 {
			return false
		}
		switch args[0] {
		case "status", "log", "diff", "show", "rev-parse", "ls-files", "blame", "grep":
			return none("--output", "--ext-diff", "--textconv", "-O", "--open-files-in-pager")
		}
	}
	return false
}

// shellWords splits a command line into its commands and their words; not
// ok when it holds more shell than quotes, pipes and lists.
func shellWords(cmd string) (parts [][]string, ok bool) {
	var words []string
	var word strings.Builder
	in, quote := false, rune(0)
	endWord := func() {
		if in {
			words = append(words, word.String())
			word.Reset()
			in = false
		}
	}
	endPart := func() {
		endWord()
		if len(words) > 0 {
			parts = append(parts, words)
			words = nil
		}
	}
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == '\'':
			word.WriteRune(r)
		case strings.ContainsRune("$`\\", r):
			return nil, false
		case quote != 0:
			word.WriteRune(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case strings.ContainsRune("<>(){}#!", r):
			return nil, false
		case r == '&':
			if i+1 >= len(rs) || rs[i+1] != '&' {
				return nil, false
			}
			i++
			endPart()
		case r == '|' || r == ';' || r == '\n':
			endPart()
		case r == ' ' || r == '\t' || r == '\r':
			endWord()
		default:
			word.WriteRune(r)
			in = true
		}
	}
	endPart()
	return parts, quote == 0
}

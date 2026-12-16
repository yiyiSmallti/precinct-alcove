package shell

import (
	"encoding/json"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// What a task's steps did to its files, in lines: what each step added and
// removed, what each file gained and lost over the task, and the whole of
// it. A step's numbers come from its arguments — an edit's two strings
// diffed, a written file counted by its lines against what the task wrote
// there before — so that a step's line and the title bar's count agree.

// change is lines added and removed.
type change struct{ added, removed int }

// fileChange is one file a task wrote or edited: what it gained and lost
// in the task, and whether the task made it.
type fileChange struct {
	path           string
	added, removed int
	created        bool
	// deleted is a file the task removed (rm, git rm, a patch's Delete
	// File) and did not write again after.
	deleted bool
	// outside is a file a command wrote outside the task's folder with the
	// user's leave (outsideWrites): its lines are not counted.
	outside bool
}

// changes are the lines the steps of a session added and removed: each
// step's, by its entry key; each file's, in the order first touched; and
// the session's own count of both.
type changes struct {
	steps          map[string]change
	files          []fileChange
	added, removed int
}

// changesIn reads the tool calls among entries and works out what their
// writes and edits did, line by line.
func changesIn(entries []*events.Entry) changes {
	out := changes{steps: map[string]change{}}
	held := map[string]string{} // what each file held, as far as the steps tell
	at := map[string]int{}      // a file's place in files
	for _, e := range entries {
		if e.Kind != events.Tool || e.IsError {
			continue
		}
		verb := toolVerb(e.ToolName)
		if verb == "运行命令" || verb == "修改文件" {
			for _, path := range deletedBy(verb, e.Args) {
				lines := 0
				if before, known := held[path]; known {
					lines = countLines(before)
				}
				delete(held, path)
				out.removed += lines
				if i, ok := at[path]; ok {
					f := &out.files[i]
					if f.created {
						// Made and removed in the same task: nothing is left
						// of it to show.
						out.added -= f.added
						out.removed -= f.removed + lines
						out.files = append(out.files[:i], out.files[i+1:]...)
						delete(at, path)
						for p, j := range at {
							if j > i {
								at[p] = j - 1
							}
						}
						continue
					}
					f.deleted, f.removed = true, f.removed+lines
				} else {
					at[path] = len(out.files)
					out.files = append(out.files, fileChange{path: path, removed: lines, deleted: true})
				}
			}
		}
		if verb != "写入文件" && verb != "修改文件" {
			continue
		}
		path := argPath(e.Args)
		if path == "" {
			continue
		}
		before, known := held[path]
		c := changeOf(verb, e.Args, before, known)
		if e.Key != "" {
			out.steps[e.Key] = c
		}
		switch verb {
		case "写入文件":
			held[path] = jsonString(e.Args, "content")
		case "修改文件":
			// What the file holds now, as far as the steps tell: a write
			// after an edit counts against what the edit left.
			if now, ok := applyEdit(before, e.Args); known && ok {
				held[path] = now
			} else {
				delete(held, path)
			}
		}
		if i, ok := at[path]; ok {
			out.files[i].added += c.added
			out.files[i].removed += c.removed
			if out.files[i].deleted && verb == "写入文件" {
				out.files[i].deleted, out.files[i].created = false, true
			}
		} else {
			at[path] = len(out.files)
			out.files = append(out.files, fileChange{path: path, added: c.added, removed: c.removed,
				created: verb == "写入文件" && !known})
		}
		out.added += c.added
		out.removed += c.removed
	}
	return out
}

// changeOf is the lines one step added and removed. before is what the file
// held before it, as far as the steps before it tell; a file it does not
// know is one the step wrote anew, counted by its lines alone.
func changeOf(verb, args, before string, known bool) change {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return change{}
	}
	str := func(k string) string {
		v, _ := m[k].(string)
		return v
	}
	if verb == "写入文件" {
		content := str("content")
		if known {
			return countDiff(before, content)
		}
		return change{added: countLines(content)}
	}
	var c change
	old, new := str("old_string"), str("new_string")
	if old != "" || new != "" {
		c = countDiff(old, new)
	}
	if edits, ok := m["edits"].([]any); ok {
		for _, ed := range edits {
			em, _ := ed.(map[string]any)
			o, _ := em["old_string"].(string)
			n, _ := em["new_string"].(string)
			ec := countDiff(o, n)
			c.added += ec.added
			c.removed += ec.removed
		}
	}
	for _, k := range []string{"patch", "input", "diff"} {
		if p := str(k); p != "" {
			added, removed := linediff.Count(linediff.Patch(p))
			c.added += added
			c.removed += removed
		}
	}
	return c
}

// applyEdit is the text an edit leaves, given the text it found.
func applyEdit(text, args string) (string, bool) {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return "", false
	}
	pairs := [][2]string{}
	str := func(v any) string { s, _ := v.(string); return s }
	if old, ok := m["old_string"].(string); ok {
		pairs = append(pairs, [2]string{old, str(m["new_string"])})
	}
	if edits, ok := m["edits"].([]any); ok {
		for _, ed := range edits {
			em, _ := ed.(map[string]any)
			pairs = append(pairs, [2]string{str(em["old_string"]), str(em["new_string"])})
		}
	}
	if len(pairs) == 0 {
		return "", false
	}
	for _, p := range pairs {
		if !strings.Contains(text, p[0]) {
			return "", false
		}
		text = strings.Replace(text, p[0], p[1], 1)
	}
	return text, true
}

// countDiff is the lines two texts add and remove.
func countDiff(old, new string) change {
	added, removed := linediff.Counts(old, new)
	return change{added: added, removed: removed}
}

// countLines is how many lines a text has.
func countLines(text string) int {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return 0
	}
	return strings.Count(text, "\n") + 1
}

// deletedBy are the files a call removes: the plain paths an rm or git rm
// of a command names (not globs or variables, whose files cannot be told
// from the words), or the files a patch deletes.
func deletedBy(verb, args string) []string {
	var out []string
	if verb == "修改文件" {
		for _, k := range []string{"patch", "input", "diff"} {
			for _, line := range strings.Split(jsonString(args, k), "\n") {
				if p, ok := strings.CutPrefix(strings.TrimSpace(line), "*** Delete File:"); ok && strings.TrimSpace(p) != "" {
					out = append(out, strings.TrimSpace(p))
				}
			}
		}
		return out
	}
	cmd := firstString(args, "command", "cmd")
	for _, seg := range strings.FieldsFunc(cmd, func(r rune) bool { return r == '\n' || r == ';' || r == '&' || r == '|' }) {
		words := strings.Fields(seg)
		switch {
		case len(words) > 1 && words[0] == "rm":
			words = words[1:]
		case len(words) > 2 && words[0] == "git" && words[1] == "rm":
			words = words[2:]
		default:
			continue
		}
		for _, w := range words {
			w = strings.Trim(w, `"'`)
			if w == "" || strings.HasPrefix(w, "-") || strings.ContainsAny(w, "*?$`~{}[]<>()") || strings.HasSuffix(w, "/") {
				continue
			}
			out = append(out, w)
		}
	}
	return out
}

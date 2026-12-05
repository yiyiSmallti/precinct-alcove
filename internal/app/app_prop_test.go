package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

var pluginName = rapid.Custom(func(t *rapid.T) string {
	seg := rapid.SampledFrom([]string{"a", "b", "a__b", "a_b", "daily", "x:y", "x_y"})
	n := seg.Draw(t, "name")
	if rapid.Bool().Draw(t, "scoped") {
		n = "@" + seg.Draw(t, "scope") + "/" + n
	}
	return n
})

// TestProp_TaskSessionIDPerPlugin: two plugins starting tasks with the same
// id (or ids that read alike) never share a session. Covers 4548c28 (the
// session was "task-<id>", shared by every plugin's task <id>).
func TestProp_TaskSessionIDPerPlugin(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		id := rapid.SampledFrom([]string{"1", "t-1", "abc", "x/y"})
		seen := map[string][2]string{}
		for i, n := 0, rapid.IntRange(2, 6).Draw(t, "tasks"); i < n; i++ {
			k := [2]string{pluginName.Draw(t, "plugin"), id.Draw(t, "id")}
			sid := TaskSessionID(k[0], k[1])
			if prev, ok := seen[sid]; ok && prev != k {
				t.Fatalf("plugin %q task %q and plugin %q task %q share session %q", prev[0], prev[1], k[0], k[1], sid)
			}
			seen[sid] = k
		}
	})
}

// TestProp_InboxFilePerPlugin: every plugin keeps its conversation view in
// its own file, one path element directly in plugins/inbox, even when names
// read alike once made safe ("@a/b" and "a__b", "x:y" and "x_y"). Covers
// bebafe0.
func TestProp_InboxFilePerPlugin(t *testing.T) {
	a := &App{Layout: paths.Layout{Root: "/r"}}
	rapid.Check(t, func(t *rapid.T) {
		names := rapid.SliceOfNDistinct(pluginName, 2, 5, rapid.ID[string]).Draw(t, "plugins")
		byPath := map[string]string{}
		for _, n := range names {
			p := a.inboxPath(n)
			if filepath.Dir(p) != a.Layout.PluginInbox() {
				t.Fatalf("plugin %q inbox %q is not directly in %q", n, p, a.Layout.PluginInbox())
			}
			if other, ok := byPath[p]; ok {
				t.Fatalf("plugins %q and %q share inbox %q", other, n, p)
			}
			byPath[p] = n
		}
	})
}

// TestProp_MCPConfigValuesDecoded: the version cleanup sees every string
// of a runtime's MCP file as written (decoded), whatever it holds: Windows
// paths with backslashes, quotes, <>&, non-ASCII. Covers c82c3f0 (the raw
// JSON text was searched, where such paths are escaped, so a version still
// in use could be pruned).
func TestProp_MCPConfigValuesDecoded(t *testing.T) {
	dir := t.TempDir()
	str := rapid.Custom(func(t *rapid.T) string {
		parts := rapid.SliceOfN(rapid.SampledFrom([]string{`C:\Users\me\plugins`, `/home/me/plugins`, "versions", `1.0.1`, `"q"`, "<&>", "插件", "--flag=", " ", "\t"}), 1, 4).Draw(t, "parts")
		return strings.Join(parts, rapid.SampledFrom([]string{`\`, "/", ""}).Draw(t, "sep"))
	})
	rapid.Check(t, func(t *rapid.T) {
		var want []string
		servers := map[string]any{}
		for i, n := 0, rapid.IntRange(1, 3).Draw(t, "servers"); i < n; i++ {
			cmd, args := str.Draw(t, "command"), rapid.SliceOfN(str, 0, 3).Draw(t, "args")
			env := map[string]string{"P": str.Draw(t, "env")}
			servers[string(rune('a'+i))] = map[string]any{"command": cmd, "args": args, "env": env}
			want = append(append(append(want, cmd), args...), env["P"])
		}
		b, _ := json.Marshal(map[string]any{"mcpServers": servers})
		f := filepath.Join(dir, "mcp.json")
		if err := os.WriteFile(f, b, 0o600); err != nil {
			t.Fatal(err)
		}
		got := mcpConfigValues([]string{"PATH=/bin", MCPConfigEnv + "=" + f})
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Fatalf("value %q of %s missing from %q", w, b, got)
			}
		}
	})
}

// TestProp_DecisionsSummaryHoldsNoConversation: the diagnostics bundle's
// copy of the approval and question log keeps one line per record (time,
// kind, runtime, tool, outcome, question count) and none of what was asked
// or answered, whatever the records hold, a torn last line included. Covers
// 2dadadc (the full log, with reasons, questions and answers, was exported).
func TestProp_DecisionsSummaryHoldsNoConversation(t *testing.T) {
	dir := t.TempDir()
	conv := rapid.Custom(func(t *rapid.T) string {
		return "CONV" + rapid.SampledFrom([]string{"rm -rf build", "我的病历.pdf", `say "hi"`, "<&>", "token=abc"}).Draw(t, "text")
	})
	rapid.Check(t, func(t *rapid.T) {
		var lines []string

		n := rapid.IntRange(1, 6).Draw(t, "records")
		for i := 0; i < n; i++ {
			c := conv.Draw(t, "conv")

			var rec map[string]any
			if rapid.Bool().Draw(t, "approval") {
				rec = map[string]any{"time": "2026-12-05T00:00:00Z", "kind": "approval", "runtime": "rt",
					"request": map[string]any{"requestId": "r", "sessionId": "s", "toolName": "bash", "reason": c, "displayReason": map[string]string{"zh": c}},
					"outcome": rapid.SampledFrom([]string{"allowed_once", "rejected", "cancelled"}).Draw(t, "outcome")}
			} else {
				rec = map[string]any{"time": "2026-12-05T00:00:00Z", "kind": "questions", "runtime": "rt",
					"request": map[string]any{"requestId": "r", "questions": []map[string]any{{"id": "q", "question": c, "detail": c, "options": []map[string]string{{"label": c}}}}},
					"answers": []map[string]any{{"id": "q", "selected": []string{c}, "custom": c}}}
			}
			b, _ := json.Marshal(rec)
			lines = append(lines, string(b))
		}
		if rapid.Bool().Draw(t, "torn") { // a write cut short
			last := lines[len(lines)-1]
			lines[len(lines)-1] = last[:rapid.IntRange(1, len(last)-1).Draw(t, "cut")]
		}
		p := filepath.Join(dir, "decisions.jsonl")
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := decisionsSummary(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(got), "CONV") {
			t.Fatalf("summary holds conversation text: %s", got)
		}
		if c := strings.Count(string(got), "\n"); c != len(lines) {
			t.Fatalf("summary has %d lines for %d records", c, len(lines))
		}
	})
}

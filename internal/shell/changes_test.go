package shell

// The line counts a task's steps and its overview show: a step that edited
// or wrote a file says what it did in lines (+N −M), and the overview sums
// them up for the task, in its files list and beside 查看全部改动.
//
// The failure modes, written before the code:
//   - a step's line names the file and nothing of what changed in it;
//   - the overview counts files alone, so a task that rewrote one file and
//     one that touched three read the same;
//   - the popover lists files without a count, so a file changed twice in
//     the task does not add up.

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// TestStepAndTaskLineCounts: two edits of one file and a write of a new one
// are 2 个文件 +6 −1, and each step says its own share.
func TestStepAndTaskLineCounts(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-count"}
	r.status(s, "running")
	r.user(s, "给问候加上名字，再写个 notes.md")
	openPage(s, v, "chat-count")
	// A task in its own copy has a whole diff to open from the list.
	s.mu.Lock()
	v.tasks["chat-count"].meta.Worktree = &worktree.Info{Path: v.ws.Dir, Branch: "feat/greet"}
	s.mu.Unlock()

	// One line replaced by one: +1 −1.
	r.tool(s, "e1", "edit",
		`{"file_path":"greet.go","old_string":"func hello() string { return \"hi\" }","new_string":"func hello() string { return \"hello\" }"}`,
		"ok", true)
	// One line replaced by three: +2 −0.
	r.tool(s, "e2", "edit",
		`{"file_path":"greet.go","old_string":"package main","new_string":"package main\n\n// a package that greets"}`,
		"ok", true)
	// A new file of three lines: +3 −0.
	r.tool(s, "w1", "write", `{"file_path":"notes.md","content":"one\ntwo\nthree\n"}`, "ok", true)
	tt.Frame()

	// The turn is over: its work folds under one line over its answer, its
	// calls one line in it, and each step in it says the lines it changed
	// once the line is open.
	r.status(s, "idle")
	tt.Frame()
	clickLine(t, tt, "共 3 步")
	tt.Frame()
	clickLine(t, tt, "改了 2 个文件")
	tt.Frame()
	for _, want := range []string{"+1 −1", "+2", "+3"} {
		if !tt.HasText(want) {
			t.Errorf("no step line counts %q; texts: %v", want, tt.Texts())
		}
	}
	// greet.go is +3 −1 over the two edits, notes.md +3: +6 −1 in all, in the
	// rail's 改动 section.
	if !tt.HasText("2 个文件 +6 −1") {
		t.Errorf("the rail does not read 2 个文件 +6 −1; texts: %v", tt.Texts())
	}

	// The column's menu says the same total, and its 改动 panel counts each
	// file on its own, twice-edited greet.go added up.
	railOpen(t, tt, "改动")
	for _, want := range []string{"greet.go", "+3 −1", "notes.md", "浏览全部文件"} {
		if !tt.HasText(want) {
			t.Errorf("the 改动 panel does not show %q; texts: %v", want, tt.Texts())
		}
	}
	s.mu.Lock()
	s.sideOf(v).folded = true
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("显示任务概览"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("本任务改动") || !tt.HasText("2 个文件 +6 −1") {
		t.Errorf("the floating card does not sum the task up; texts: %v", tt.Texts())
	}
	if err := tt.Click("查看任务改动"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("浏览全部文件") || tt.HasText("Git 状态") {
		t.Fatalf("card did not yield to the changes panel: %v", tt.Texts())
	}
}

// TestWriteOverAKnownFileCountsBothWays: a file the task wrote before, then
// wrote again, counts against what it held, its old lines removed.
func TestWriteOverAKnownFileCountsBothWays(t *testing.T) {
	write := func(key, args string) *events.Entry {
		return &events.Entry{Key: key, Kind: events.Tool, ToolName: "write", Args: args, Done: true}
	}
	ch := changesIn([]*events.Entry{
		write("w1", `{"file_path":"a.md","content":"one\ntwo\nthree\n"}`),
		write("w2", `{"file_path":"a.md","content":"one\nTWO\nthree\nfour\n"}`),
	})
	if len(ch.files) != 1 {
		t.Fatalf("the changes list %d files, want one", len(ch.files))
	}
	// The second write takes one line out and puts two in: +5 −1 with the
	// first write's three.
	if f := ch.files[0]; f.added != 5 || f.removed != 1 {
		t.Errorf("a.md is +%d −%d, want +5 −1", f.added, f.removed)
	}
	if ch.steps["w2"] != (change{added: 2, removed: 1}) {
		t.Errorf("the second write is %+v, want +2 −1", ch.steps["w2"])
	}
}

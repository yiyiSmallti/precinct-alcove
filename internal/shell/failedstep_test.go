package shell

// 失败那一步默认摊开 (queue-r5-states 3)：组摘要里已经有红点，失败的那一步自己
// 展开，退出码和输出直接看得见，不用一次点击。

import (
	"testing"
)

// TestExitStatus: the exit code a result reports, in the user's words.
func TestExitStatus(t *testing.T) {
	for _, c := range []struct {
		name   string
		result string
		code   string
		ok     bool
	}{
		{"dsh style", "readlink: illegal option -- f\nusage: readlink\n\nexit status 1", "1", true},
		{"other style", "boom\nExit code: 2", "2", true},
		{"colon", "exit code: 127", "127", true},
		{"none", "ok", "", false},
		{"no digits", "exit status failed", "", false},
	} {
		code, ok := exitStatus(c.result)
		if code != c.code || ok != c.ok {
			t.Errorf("%s: exitStatus = (%q, %v), want (%q, %v)", c.name, code, ok, c.code, c.ok)
		}
	}
	if got := exitWord("boom\n\nexit status 1"); got != "命令失败（代码 1）" {
		t.Errorf("exitWord = %q", got)
	}
	if got := exitWord("boom"); got != "这条命令失败了" {
		t.Errorf("exitWord without a code = %q", got)
	}
}

// TestFailedStepOpensItself: a step that failed shows its exit code and what
// it printed without a click, while a step that worked stays folded.
func TestFailedStepOpensItself(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	e := &ev{sid: "chat-build"}
	e.user(s, "修一下 build.sh：在 macOS 上找不到 dist 目录")
	e.tool(s, "f1", "bash", `{"command":"./build.sh"}`, "readlink: illegal option -- f\nusage: readlink [-n] [file ...]\n\nexit status 1", true)
	e.tool(s, "f2", "bash", `{"command":"ls dist"}`, "Q3.md", true)
	errs := 0
	s.mu.Lock()
	if tk := v.tasks["chat-build"]; tk != nil {
		tk.meta.Runtime = "index"
		for _, en := range tk.session.Entries {
			if en.CallID == "f1" {
				en.IsError, errs = true, errs+1
			}
		}
	}
	s.openTask(v, "chat-build")
	s.mu.Unlock()
	if errs != 1 {
		t.Fatalf("the failed call was not marked: %d", errs)
	}
	tt.Frame()
	// The turn completed: its work is one line over its answer, and opened
	// it shows the failed step open by itself.
	clickLine(t, tt, "共 2 步")
	tt.Frame()

	// The step that failed: its exit code and output, already open.
	if !tt.HasText("命令失败（代码 1）") {
		t.Fatalf("the exit code is not shown; texts: %v", tt.Texts())
	}
	if !tt.HasText("readlink: illegal option") {
		t.Fatalf("the failed step's output is folded away; texts: %v", tt.Texts())
	}
	// The step that worked stays folded: its output is not on screen.
	if tt.HasText("Q3.md") {
		t.Fatalf("a step that worked opened itself; texts: %v", tt.Texts())
	}
}

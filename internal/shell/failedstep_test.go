package shell

// 失败的命令默认收起：组和这一步都只标「失败」，退出码和输出点开才看，
// 不自己摊开占满对话。

import (
	"strings"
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

// TestFailedStepStaysFolded: a step that failed stays one line marked 失败;
// a click on it shows its exit code and what it printed, while a step that
// worked stays folded.
func TestFailedStepStaysFolded(t *testing.T) {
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

	// The stretch of work is one line counting the failure, and nothing
	// of the failure is spread out.
	if !hasExact(tt, "运行了 2 条命令 · 1 条失败") {
		t.Fatalf("the group does not count its failure folded; texts: %v", tt.Texts())
	}
	shown := func() bool { return strings.Contains(strings.Join(tt.Texts(), "\n"), "readlink: illegal option") }
	if shown() {
		t.Fatalf("the failed step opened itself; texts: %v", tt.Texts())
	}

	// Opening the group shows the failed step as one line with its exit
	// code, still folded.
	clickLine(t, tt, "运行了 2 条命令")
	tt.Frame()
	if !hasExact(tt, "运行 ./build.sh · 命令失败（代码 1）") || shown() {
		t.Fatalf("the failed step is not one folded line with its exit code; texts: %v", tt.Texts())
	}
	timelineShot(t, tt, "failed-folded")

	// A click on its line shows what it printed.
	clickLine(t, tt, "运行 ./build.sh")
	tt.Frame()
	if !shown() {
		t.Fatalf("a click does not show the failure; texts: %v", tt.Texts())
	}
	timelineShot(t, tt, "failed-opened")
	// The step that worked stays folded: its output is not on screen.
	if tt.HasText("Q3.md") {
		t.Fatalf("a step that worked opened itself; texts: %v", tt.Texts())
	}
}

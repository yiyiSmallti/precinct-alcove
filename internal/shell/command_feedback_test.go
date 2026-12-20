package shell

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func feedbackCall(cmd, dir, out string, status int) *events.Entry {
	args, _ := json.Marshal(map[string]string{"command": cmd, "cwd": dir})
	return &events.Entry{Kind: events.Tool, Done: true, ToolName: "bash", Args: string(args), Result: out, ExitCode: &status, IsError: status != 0}
}

func TestCommandProbes(t *testing.T) {
	for _, tc := range []struct {
		cmd, out string
		status   int
		want     string
	}{
		{"grep -n missing file", "", 1, noMatches},
		{`/bin/zsh -lc "rg -n missing src"`, "(no output)", 1, noMatches},
		{"git grep missing", "", 1, noMatches},
		{"grep -E 'one|two' src", "", 1, noMatches},
		{"rg 'one|two' && false", "", 1, ""},
		{`rg "$(false)"`, "", 1, ""},
		{"test -f .env", "", 1, missingPath},
		{`test -f "path with spaces"`, "", 1, missingPath},
		{"[ -d dist ]", "", 1, missingPath},
		{"rg missing", "Permission denied", 1, ""},
		{"rg missing", "", 2, ""},
		{"grep a b && go test", "", 1, ""},
		{"go test | grep fail", "", 1, ""},
		{"rg missing; false", "", 1, ""},
		{"go test", "", 1, ""},
		{"grep a b", "", 130, ""},
		{"cat missing", "No such file or directory", 1, ""},
	} {
		e := feedbackCall(tc.cmd, "", tc.out, tc.status)
		if got := commandNotes([]*events.Entry{e})[e]; got != tc.want {
			t.Errorf("%s (%d, %q): %q", tc.cmd, tc.status, tc.out, got)
		}
	}
	legacy := feedbackCall("rg missing", "", "exit status 1", 1)
	legacy.ExitCode = nil
	if probeNote("rg missing", legacy) != noMatches {
		t.Fatal("legacy status lost")
	}
	legacy.Result = "(no output)"
	if probeNote("rg missing", legacy) != "" {
		t.Fatal("unknown exit status hidden")
	}
}

func TestCommandRetryBoundaries(t *testing.T) {
	fail := feedbackCall("go test ./...", "/one", "FAIL", 1)
	ok := feedbackCall("go test ./...", "/one", "ok", 0)
	for _, next := range [][]*events.Entry{
		{feedbackCall("ls", "/one", "", 0)},
		{feedbackCall("go test ./...", "/two", "ok", 0)},
		{{Kind: events.User}, ok},
		{{Kind: events.Notice}, ok},
		{feedbackCall("go test ./...", "/one", "command not found: go", 0)},
		{feedbackCall("go test ./...", "/one", "FAIL", 1)},
	} {
		if commandNotes(append([]*events.Entry{fail}, next...))[fail] != "" {
			t.Fatal("unrelated success suppressed failure")
		}
	}
	other := feedbackCall("go vet", "/one", "vet error", 1)
	ok.Done = false
	tk := &taskView{session: &events.Session{Entries: []*events.Entry{fail, other, {Kind: events.Assistant}, ok}}}
	if tk.commandNote(fail) != "" {
		t.Fatal("unfinished retry")
	}
	ok.Done = true
	tk.session.Finished++
	if tk.commandNote(fail) != recoveredCommand || tk.commandNote(other) != "" || !fail.IsError || fail.Result != "FAIL" {
		t.Fatal("wrong recovery or altered history")
	}
	if a := tk.latestActivity(tk.session.Entries); a.failed != 1 || a.done != 2 {
		t.Fatal(a)
	}
	_, _, n, _ := tk.foldSummary(tk.session.Entries)
	if n != 1 || tk.failedFirst(tk.session.Entries)[0] != other {
		t.Fatal("remaining error must stay visible")
	}
}

func TestCommandCorrectedGitQuery(t *testing.T) {
	bad := "git fetch -q origin && git rev-parse --short HEAD origin/topic && git log --oneline HEAD..origin/main | head"
	good := "git rev-parse --short HEAD; git rev-parse --short origin/topic; git log --oneline HEAD..origin/main | head"
	makeCmd := func(q string) string { return "cd /tmp/repo && " + q + "; cd - >/dev/null; " + q }
	f := feedbackCall("GH='/tmp/path with spaces/gh'; "+makeCmd(bad), "/src", strings.Repeat("fatal: Needed a single revision\n", 2), 128)
	ids := "abc1234\nabc1234\n1234abc\n1234abc\nabc1234 Merge"
	for _, tc := range []struct{ cmd, out, want string }{
		{makeCmd(good), ids, recoveredCommand},
		{makeCmd(good), "abc1234\nabc1234", ""},
		{strings.ReplaceAll(makeCmd(good), "origin/topic", "origin/other"), ids, ""},
		{strings.ReplaceAll(makeCmd(good), "/tmp/repo", "/tmp/other"), ids, ""},
		{makeCmd(good) + "; echo done", ids, ""},
	} {
		retry := feedbackCall(tc.cmd, "/src", tc.out, 0)
		if got := commandNotes([]*events.Entry{f, retry})[f]; got != tc.want {
			t.Errorf("got %q for %q %q", got, tc.cmd, tc.out)
		}
	}
}

func TestCommandFeedbackTimeline(t *testing.T) {
	s, tt, r := timelineShell(t, "chat-feedback")
	fail := func(id, cmd, out string, status int) {
		r.emit(s, "tool/call", map[string]string{"callId": id, "name": "bash", "arguments": feedbackCall(cmd, "", out, status).Args})
		r.emit(s, "tool/result", map[string]any{"message": map[string]any{"toolCallId": id, "isError": true, "exitCode": status, "content": []map[string]string{{"type": "text", "text": out}}}})
	}
	fail("a", "rg missing", "(no output)", 1)
	fail("b", "go test ./...", "original diagnostics", 1)
	tt.Frame()
	// Each stays one line: the failure says its exit code and the empty
	// search that it found nothing; what they printed waits for a click.
	if !tt.HasText(noMatches) || tt.HasText("original diagnostics") || !hasExact(tt, "运行 go test · 命令失败（代码 1）") {
		t.Fatal(tt.Texts())
	}
	r.tool(s, "c", "bash", `{"command":"go test ./..."}`, "ok", true)
	tt.Frame()
	if !tt.HasText(recoveredCommand) || tt.HasText("original diagnostics") || tt.HasText("命令失败") || tt.HasText("再跑一次") {
		t.Fatal(tt.Texts())
	}
	timelineShot(t, tt, "feedback")
	clickLine(t, tt, recoveredCommand)
	tt.Frame()
	if !tt.HasText("original diagnostics") || tt.HasText("命令失败") || tt.HasText("再跑一次") {
		t.Fatal(tt.Texts())
	}
	clickLine(t, tt, recoveredCommand)
	r.say(s, 1, 4, "检查完成。")
	r.status(s, "idle")
	tt.Frame()
	// The turn stays open under its line until the next one starts; the
	// failure it got past stays behind its recovered step.
	if !tt.HasText("共 3 步") || tt.HasText("original diagnostics") || !tt.HasText("运行了 3 条命令") {
		t.Fatal(tt.Texts())
	}
}

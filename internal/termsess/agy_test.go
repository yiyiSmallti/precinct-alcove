package termsess

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestAgyRichAndTitle(t *testing.T) {
	if !Rich(Agy) {
		t.Fatal("expected Agy to be Rich")
	}
	if got := Title(Agy); got != "Antigravity CLI" {
		t.Fatalf("Title(Agy) = %q, want Antigravity CLI", got)
	}
}

func TestAgyLaunchAndFindConversation(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, AgyLogName)

	fresh := Launch{Program: Agy, LogFile: logPath}
	wantFresh := []string{"agy", "--log-file", logPath}
	if got := fresh.Args(); !reflect.DeepEqual(got, wantFresh) {
		t.Fatalf("fresh Args = %v, want %v", got, wantFresh)
	}

	resumed := Launch{Program: Agy, LogFile: logPath, AgentSession: "conv-123", Resume: true}
	wantResumed := []string{"agy", "--log-file", logPath, "--resume", "conv-123"}
	if got := resumed.Args(); !reflect.DeepEqual(got, wantResumed) {
		t.Fatalf("resumed Args = %v, want %v", got, wantResumed)
	}

	// FindAgyConversation returns "" before log exists.
	if got := FindAgyConversation(logPath); got != "" {
		t.Fatalf("missing log returned %q, want empty", got)
	}

	logContent := strings.Join([]string{
		"I1211 05:38:52.125 server.go:1373] Created conversation conv-aaa (backend=BACKEND_TYPE_UNSPECIFIED)",
		"I1211 05:38:52.126 conversation_manager.go:1788] Streaming conversation conv-aaa",
		"I1211 05:40:01.000 conversation_manager.go:1788] Streaming conversation conv-bbb",
	}, "\n")
	if err := os.WriteFile(logPath, []byte(logContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := FindAgyConversation(logPath); got != "conv-bbb" {
		t.Fatalf("FindAgyConversation = %q, want conv-bbb", got)
	}

	t.Setenv("ANTIGRAVITY_CLI_HOME", dir)
	wantPath := filepath.Join(dir, "brain", "conv-bbb", ".system_generated", "logs", "transcript.jsonl")
	if got := AgyTranscript("conv-bbb"); got != wantPath {
		t.Fatalf("AgyTranscript = %q, want %q", got, wantPath)
	}
}

func TestAgyTranscriptConversation(t *testing.T) {
	c := NewConversation(Agy)

	lines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n检查 git 状态\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnow\n</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","thinking":"Let me check git status.","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"git status -s\"","toolSummary":"\"Check git status\""}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Created At: 2026-12-11T05:34:19-08:00\nCompleted At: 2026-12-11T05:34:20-08:00\nM main.go"}`,
		`{"step_index":3,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","content":"system note"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"当前有 1 个修改文件：main.go"}`,
	}

	if !c.Feed([]byte(lines[0])) {
		t.Fatal("expected USER_INPUT to change conversation")
	}
	if !c.Running {
		t.Fatal("expected Running=true after USER_INPUT")
	}
	if !c.Feed([]byte(lines[1])) {
		t.Fatal("expected PLANNER_RESPONSE with thinking+tool_calls to change conversation")
	}
	if !c.Running {
		t.Fatal("expected Running=true while tool_calls pending")
	}
	if !c.Feed([]byte(lines[2])) {
		t.Fatal("expected GENERIC tool result to change conversation")
	}
	if c.Feed([]byte(lines[3])) {
		t.Fatal("expected SYSTEM_MESSAGE to be skipped")
	}
	if !c.Feed([]byte(lines[4])) {
		t.Fatal("expected final PLANNER_RESPONSE to change conversation")
	}
	if c.Running {
		t.Fatal("expected Running=false after final DONE PLANNER_RESPONSE")
	}
	if c.Unreadable() {
		t.Fatal("expected transcript to be readable")
	}
	if len(c.Entries) != 4 {
		t.Fatalf("got %d entries, want 4", len(c.Entries))
	}
	if c.Entries[0].Kind != events.User || c.Entries[0].Text != "检查 git 状态" {
		t.Fatalf("entry 0 = %+v", c.Entries[0])
	}
	if c.Entries[1].Kind != events.Reasoning || c.Entries[1].Text != "Let me check git status." {
		t.Fatalf("entry 1 = %+v", c.Entries[1])
	}
	tool := c.Entries[2]
	if tool.Kind != events.Tool || tool.ToolName != "run_command" || !tool.Done || tool.IsError || tool.Result != "M main.go" {
		t.Fatalf("entry 2 = %+v", tool)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(tool.Args), &args); err != nil {
		t.Fatalf("tool args json invalid: %v (%s)", err, tool.Args)
	}
	if args["command"] != "git status -s" || args["description"] != "Check git status" {
		t.Fatalf("normalized tool args = %v", args)
	}
	if c.Entries[3].Kind != events.Assistant || c.Entries[3].Text != "当前有 1 个修改文件：main.go" {
		t.Fatalf("entry 3 = %+v", c.Entries[3])
	}
}

func TestAgyCommands(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, ".agents", "skills", "my-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: my-skill\ndescription: Custom skill\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmds := Commands(Agy, dir)
	foundModel, foundSkill := false, false
	for _, cmd := range cmds {
		if cmd.Name == "model" && cmd.Terminal {
			foundModel = true
		}
		if cmd.Name == "my-skill" && cmd.Custom {
			foundSkill = true
		}
	}
	if !foundModel || !foundSkill {
		t.Fatalf("Commands(Agy) missing expected items: foundModel=%v foundSkill=%v", foundModel, foundSkill)
	}
	if !OpensTerminal(Agy, "/model") {
		t.Fatal("expected /model to open terminal")
	}
	if OpensTerminal(Agy, "/clear") {
		t.Fatal("expected /clear to stay in conversation view")
	}
}

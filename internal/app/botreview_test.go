package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestReviewBoundaries(t *testing.T) {
	root := t.TempDir()
	proc := &alrt.Process{Spec: alrt.LaunchSpec{Kind: alrt.KindIndex, Cwd: root}}
	for _, tc := range []struct {
		tool, reason string
		want         bool
	}{
		{"bash", "Run command: go test ./...", true},
		{"bash", "Run command: git status --short", true},
		{"bash", "Run command: git status; git push", false},
		{"bash", "Run command without workspace write sandbox: pwd", false},
		{"bash", "Run command: rm -rf .", false},
		{"edit", "Modify file: " + filepath.Join(root, "src", "a.go"), true},
		{"edit", "Modify file: " + filepath.Join(root, "..", "a.go"), false},
		{"edit", "Modify file: " + filepath.Join(root, ".git", "post-checkout.js"), false},
		{"write", "Modify file: " + filepath.Join(root, ".env"), false},
		{"vault", "Run command: pwd", false},
	} {
		if got := reviewableOperation(proc, alrt.ApprovalRequest{ToolName: tc.tool, Reason: tc.reason}); got != tc.want {
			t.Errorf("%s: %t", tc.reason, got)
		}
	}
}

func TestReviewReplies(t *testing.T) {
	var q alrt.QuestionRequest
	if err := json.Unmarshal([]byte(`{"questions":[{"id":"one","options":[{"label":"A"},{"label":"B"}]},{"id":"two"}]}`), &q); err != nil {
		t.Fatal(err)
	}
	valid := `{"decision":"answer","answers":[{"id":"one","selected":["A"]},{"id":"two","custom":"继续验证"}]}`
	if r := parseReview(valid, "parent", &q); r.By != "parent" || len(r.Answers) != 2 {
		t.Fatal(r)
	}
	for _, s := range []string{
		`{"decision":"allow"}`,
		`{"decision":"answer","answers":[{"id":"one","selected":["A"]}]}`,
		`{"decision":"answer","answers":[{"id":"one","selected":["C"]},{"id":"two","custom":"x"}]}`,
		`{"decision":"answer","answers":[{"id":"one","selected":["A","B"]},{"id":"two","custom":"x"}]}`,
		`{"decision":"answer","answers":[{"id":"one","selected":["A"]},{"id":"one","custom":"x"}]}`,
		`{"decision":"answer","answers":[{"id":"one","selected":["A"]},{"id":"two","custom":""}]}`,
	} {
		if r := parseReview(s, "parent", &q); r.By != "" {
			t.Fatal(r)
		}
	}
	for text, want := range map[string]string{`{"decision":"allow"}`: alrt.AllowedOnce, `{"decision":"deny"}`: alrt.Rejected, `{"decision":"escalate"}`: "", valid: "", "yes": ""} {
		if r := parseReview(text, "parent", nil); r.Outcome != want {
			t.Errorf("%s: %+v", text, r)
		}
	}
}

func TestReviewParentsAreRuntimeScoped(t *testing.T) {
	a := &App{}
	event := alrt.Event{Method: "subagent.started", Params: json.RawMessage(`{"parentSessionId":"root","childSessionId":"c"}`)}
	a.tapReviewEvent("first", event)
	a.tapReviewEvent("second", event)
	event.Method = "subagent.finished"
	a.tapReviewEvent("first", event)
	if a.sessions.parents[reviewKey{"first", "c"}] != "" || a.sessions.parents[reviewKey{"second", "c"}] != "root" {
		t.Fatal(a.sessions.parents)
	}
	a.forgetPluginRuntime("second")
	if len(a.sessions.parents) != 0 {
		t.Fatal(a.sessions.parents)
	}
}

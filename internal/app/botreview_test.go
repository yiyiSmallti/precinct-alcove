package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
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

func TestReviewDispatchWorkspace(t *testing.T) {
	a := invApp(t)
	if _, err := a.SetBotAssignee("code", "maker", true); err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Create("demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(c board.Card) {
		t.Helper()
		if _, err := a.Board.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	parent := board.Card{ID: "parent", Title: "测试", Home: a.Identity.ID, WorkspaceID: w.ID, Assignee: "code", State: board.Running, Origin: "index"}
	child := board.Card{ID: "child", ParentID: parent.ID, Home: a.Identity.ID, WorkspaceID: w.ID, Assignee: "maker", State: board.Queued, Delivered: true, Origin: "bot:code", ReviewedChild: true}
	put(parent)
	put(child)
	root := sidecar.TaskRequest{Bot: "code", Origin: "daily", ReviewCard: parent.ID}
	sub := sidecar.TaskRequest{Bot: "maker", Origin: "daily", ReviewCard: child.ID}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	a.cfg.ConfirmTask = func(ctx context.Context, plugin string, r sidecar.TaskRequest) (string, bool) {
		if calls.Add(1) == 1 {
			if !strings.Contains(r.Detail, "共用一次") {
				t.Error("missing disclosure")
			}
			close(entered)
			select {
			case <-ctx.Done():
				return "", false
			case <-release:
			}
		}
		return w.ID, true
	}
	ask := func(ctx context.Context, r sidecar.TaskRequest) bool {
		ws, ok := a.confirmDispatch(ctx, dailyBrain, r, alrt.KindIndex, permission.Workspace)
		return ok && ws == w.ID
	}
	result := make(chan bool, 2)
	go func() { result <- ask(ctx, sub) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("no prompt")
	}
	withdrawn, stop := context.WithCancel(ctx)
	stop()
	if ask(withdrawn, root) {
		t.Error("cancelled waiter received a workspace")
	}
	go func() { result <- ask(ctx, root) }()
	close(release)
	if !<-result || !<-result || !ask(ctx, sub) || calls.Load() != 1 {
		t.Fatalf("workspace prompts: %d", calls.Load())
	}
	checkSeparate := func(r sidecar.TaskRequest) {
		t.Helper()
		before := calls.Load()
		if !ask(ctx, r) || calls.Load() != before+1 {
			t.Fatal("unrelated task borrowed a grant")
		}
	}
	other := parent
	other.ID = "other"
	put(other)
	checkSeparate(sidecar.TaskRequest{Bot: "code", Origin: "daily", ReviewCard: other.ID})
	child.ReviewedChild = false
	put(child)
	checkSeparate(sub)
	child.ReviewedChild = true
	child.FromPeer = true
	put(child)
	checkSeparate(sub)
	child.FromPeer = false
	put(child)
	if _, err = a.SetBotAssignee("code", "maker", false); err != nil {
		t.Fatal(err)
	}
	checkSeparate(sub)
	st, _ := a.Settings()
	st.Bots.ManualReview = true
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	checkSeparate(root)
	st.Bots.ManualReview = false
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	checkSeparate(root)
	parent.State = board.Done
	put(parent)
	checkSeparate(root)
}

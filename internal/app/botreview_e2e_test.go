//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type humanFallback struct{ t *testing.T }

func (f humanFallback) Approve(_ context.Context, _ string, r alrt.ApprovalRequest) (string, error) {
	f.t.Errorf("unexpected human approval: %s", r.ToolName)
	return alrt.Rejected, nil
}
func (f humanFallback) AnswerQuestions(_ context.Context, _ string, r alrt.QuestionRequest) ([]alrt.Answer, error) {
	f.t.Errorf("unexpected human question: %s", r.SessionID)
	return nil, nil
}

// An actual Index parent is blocked on its child. The independent review
// turn must be able to resolve both requests before the parent can finish.
func TestDispatchReviewIndex(t *testing.T) {
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	cfg := Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}, Answerer: humanFallback{t},
		Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.IndexBin == "" || cfg.Node == "" || cfg.RuntimeModules == "" {
		t.Skip("Index runtime not staged")
	}
	reviewStarted, finishReview := make(chan struct{}, 1), make(chan struct{})
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		var req struct {
			Messages []struct{ Content json.RawMessage }
			Tools    []json.RawMessage
		}
		if err := json.Unmarshal(body, &req); err != nil || len(req.Messages) == 0 {
			t.Errorf("invalid request: %v", err)
			return nil, "bad request"
		}
		if strings.Contains(string(body), "派单的主 Bot") {
			if strings.Contains(string(body), "等待撤回") {
				reviewStarted <- struct{}{}
				select {
				case <-finishReview:
				case <-time.After(5 * time.Second):
					t.Error("review was not released")
				}
			}
			if len(req.Tools) > 0 {
				t.Error("review had tools")
			}
			if strings.Contains(string(body), "Run command: pwd") || strings.Contains(string(body), "仅审批转派") {
				return nil, `{"decision":"allow"}`
			}
			return nil, `{"decision":"answer","answers":[{"id":"order","custom":"优先跑单测"}]}`
		}
		first := string(req.Messages[0].Content)
		if strings.Contains(string(body), "tool_result") {
			if strings.Contains(first, "子任务验证") && strings.Count(string(body), "tool_result") == 1 {
				if !strings.Contains(string(body), "优先跑单测") {
					t.Error("worker did not receive the decision")
				}
				return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": "pwd"}}, ""
			}
			return nil, "已完成"
		}
		if strings.Contains(first, "子任务验证") {
			return &fakemodel.ToolCall{Name: "ask_user_question", Input: map[string]any{"questions": []any{map[string]string{"id": "order", "question": "先跑哪组测试？"}}}}, ""
		}
		return &fakemodel.ToolCall{Name: "subagent", Input: map[string]any{"prompt": "子任务验证"}}, ""
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("test", "deepseek-official", model.URL, "sk-test", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	ws, err := a.Workspaces.Create("测试", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	task := tasks.Task{ID: "chat-dispatch-e2e", Runtime: alrt.KindIndex, Title: "先测试再汇报", Permission: permission.AcceptEdits}
	if err = a.Tasks.Put(ws.ID, task); err != nil {
		t.Fatal(err)
	}
	p, err := a.OpenTaskRuntime(ctx, ws.ID, &task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.promptTask(ctx, p, ws.ID, task.ID, "执行验证"); err != nil {
		t.Fatal(err)
	}
	if err = p.Wait(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(a.Bridge.AuditLog)
	log := string(raw)
	if err != nil || strings.Count(log, `"reviewedBy":"parent:chat-dispatch-e2e"`) != 2 || !strings.Contains(log, "优先跑单测") || !strings.Contains(log, alrt.AllowedOnce) {
		t.Fatalf("missing decisions: %v %s", err, raw)
	}

	// The plugin's parent (Index) is a different runtime from the worker.
	dir := filepath.Join(a.Layout.Root, "bot")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	brain, err := a.launchWith(ctx, runtimeCmd{kind: alrt.KindIndex, command: cfg.Node, args: []string{cfg.IndexBin, "--home", filepath.Join(dir, ".alcove-index")}}, "daily", dir, nil, nil, "", true, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	a.sessions.mu.Lock()
	a.sessions.handles = map[runtimeGrant]*alrt.Process{{dailyBrain, brain.ID}: brain}
	a.sessions.mu.Unlock()
	if _, err = a.SetBotAssignee("code", "maker", true); err != nil {
		t.Fatal(err)
	}
	parent, err := a.Board.Put(board.Card{ID: "primary", Title: "验证", Assignee: "code", Home: a.Identity.ID, Origin: "index", State: board.Running, WorkspaceID: ws.ID, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	child := CardInput{Title: "转派验证", ParentID: parent.ID, Assignee: "maker"}
	next, err := a.createCard(ctx, child, "bot:code")
	if err != nil || next.State != board.Queued || !strings.Contains(next.Note, "index") {
		t.Fatal(next, err)
	}
	// A grant alone is insufficient after the owner turns review off.
	st.Bots.ManualReview = true
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if next, err = a.createCard(ctx, child, "bot:code"); err != nil || next.State != board.Proposed {
		t.Fatal(next, err)
	}
	st.Bots.ManualReview = false
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	req := sidecar.TaskRequest{ID: "dispatch-test", Origin: "daily", Title: "验证", Bot: "code", ReviewCard: parent.ID, Prompt: "子任务验证"}
	sid := TaskSessionID(dailyBrain, req.ID)
	if _, err = a.startIn(ctx, dailyBrain, req, sid, alrt.KindIndex, permission.AcceptEdits, ws.ID, false); err != nil {
		t.Fatal(err)
	}
	// A bot's task has a process of its own, not the first task's.
	a.sessions.mu.Lock()
	worker := a.Runtimes.ByID(a.sessions.get(ws.ID, sid).runtime)
	a.sessions.mu.Unlock()
	if worker == nil {
		t.Fatal("the card's task has no runtime")
	}
	if err = worker.Wait(ctx, sid); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(a.Bridge.AuditLog)
	if err != nil || strings.Count(string(raw), `"reviewedBy":"bot:index"`) != 2 {
		t.Fatalf("missing card decisions: %v %s", err, raw)
	}

	// Revocation while the model is thinking invalidates even an allow result.
	pending := make(chan string, 1)
	go func() {
		state, _ := a.reviewProposal(ctx, parent, board.Card{Title: "等待撤回", Home: a.Identity.ID, ParentID: parent.ID, Assignee: "maker", Origin: "bot:code"})
		pending <- state
	}()
	select {
	case <-reviewStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("no pending review")
	}
	_, err = a.SetBotAssignee("code", "maker", false)
	close(finishReview)
	if err != nil {
		t.Fatal(err)
	}
	if state := <-pending; state != board.Proposed {
		t.Fatalf("late approval after revocation: %s", state)
	}
}

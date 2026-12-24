package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
)

type blockingAnswerer struct{ seen chan context.Context }

func (a blockingAnswerer) Approve(ctx context.Context, _ string, _ ApprovalRequest) (string, error) {
	a.seen <- ctx
	<-ctx.Done()
	return AllowedOnce, nil
}

func (a blockingAnswerer) AnswerQuestions(ctx context.Context, _ string, _ QuestionRequest) ([]Answer, error) {
	return nil, nil
}

func newTestBridge(a Answerer, audit string) *Bridge {
	return &Bridge{Answerer: a, AuditLog: audit, cancels: map[string]pendingReq{}, early: map[string]time.Time{}}
}

// request.cancel that overtakes its request still closes the card.
func TestEarlyCancelIsKept(t *testing.T) {
	a := blockingAnswerer{seen: make(chan context.Context, 1)}
	b := newTestBridge(a, filepath.Join(t.TempDir(), "d.jsonl"))
	att := &hostipc.Attachment{Target: "rt"}
	b.Notify(att, "request.cancel", json.RawMessage(`{"requestId":"r1"}`))
	done := make(chan any, 1)
	go func() {
		res, _ := b.Request(context.Background(), att, "approval.ask", json.RawMessage(`{"requestId":"r1","toolName":"bash"}`))
		done <- res
	}()
	select {
	case res := <-done:
		if m, _ := res.(map[string]string); m["outcome"] != Cancelled {
			t.Fatalf("outcome = %v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("card stayed open after an early cancel")
	}
}

type allowAll struct{}

func (allowAll) Approve(context.Context, string, ApprovalRequest) (string, error) {
	return AllowedOnce, nil
}
func (allowAll) AnswerQuestions(context.Context, string, QuestionRequest) ([]Answer, error) {
	return nil, nil
}

// No record, no grant.
func TestApprovalFailsWhenAuditCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	os.WriteFile(blocker, nil, 0o644)
	b := newTestBridge(allowAll{}, filepath.Join(blocker, "logs", "d.jsonl")) // parent is a file
	res, err := b.Request(context.Background(), &hostipc.Attachment{Target: "rt"}, "approval.ask", json.RawMessage(`{"requestId":"r2","toolName":"bash"}`))
	if err == nil {
		t.Fatalf("granted without a record: %v", res)
	}
}

type manualReview struct{ approvals, questions int }

func (m *manualReview) Approve(context.Context, string, ApprovalRequest) (string, error) {
	m.approvals++
	return Rejected, nil
}
func (m *manualReview) AnswerQuestions(context.Context, string, QuestionRequest) ([]Answer, error) {
	m.questions++
	return []Answer{{ID: "q", Custom: "manual"}}, nil
}

func TestDispatchReviewFallbackAndWithdrawal(t *testing.T) {
	manual := new(manualReview)
	b := newTestBridge(manual, filepath.Join(t.TempDir(), "audit.jsonl"))
	att := &hostipc.Attachment{Target: "rt"}
	b.Review = func(_ context.Context, rt, sid string, ap *ApprovalRequest, q *QuestionRequest) ReviewResult {
		if rt != "rt" || sid != "child" {
			t.Fatal(rt, sid)
		}
		if ap != nil && ap.RequestID == "withdraw" {
			b.Notify(att, "request.cancel", json.RawMessage(`{"requestId":"withdraw"}`))
			return ReviewResult{By: "bot:index", Outcome: AllowedOnce}
		}
		return ReviewResult{}
	}
	for _, tc := range []struct{ id, want string }{{"unknown", Rejected}, {"withdraw", Cancelled}} {
		raw, _ := json.Marshal(ApprovalRequest{RequestID: tc.id, SessionID: "child"})
		got, err := b.Request(t.Context(), att, "approval.ask", raw)
		if err != nil || got.(map[string]string)["outcome"] != tc.want {
			t.Fatal(got, err)
		}
	}
	got, err := b.Request(t.Context(), att, "questions.ask", json.RawMessage(`{"requestId":"r","sessionId":"child","questions":[{"id":"q","question":"需要决定"}]}`))
	raw, _ := json.Marshal(got)
	if err != nil || string(raw) != `{"answers":[{"id":"q","selected":null,"custom":"manual"}]}` || manual.approvals != 1 || manual.questions != 1 {
		t.Fatal(string(raw), err, manual)
	}
}

func TestRenderHTMLBoundToRuntime(t *testing.T) {
	b := newTestBridge(allowAll{}, "")
	spec := LaunchSpec{Kind: KindIndex, BotMemory: BotMemoryPolicy{Own: t.TempDir(), TaskHome: t.TempDir()}}
	if err := b.bindTaskBrowser("mine", spec); err != nil {
		t.Fatal(err)
	}
	spec.ReadOnly = true
	if err := b.bindTaskBrowser("read", spec); err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"runtime":"mine","options":{"page":"index.html","output":"shot.png"}}`)
	for _, id := range []string{"read", "other"} {
		_, err := b.Request(t.Context(), &hostipc.Attachment{Target: id}, renderHTMLMethod, raw)
		if err == nil || err.Error() != "仅隔离任务可以使用任务浏览器" {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if _, ok := b.browsers.Load("mine"); !ok {
		t.Fatal("missing isolated runtime binding")
	}
	b.revoke("mine")
	if _, ok := b.browsers.Load("mine"); ok {
		t.Fatal("browser still bound after exit")
	}
}

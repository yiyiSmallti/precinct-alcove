package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestConnectorQuestionChoices(t *testing.T) {
	var q alrt.Question
	if err := json.Unmarshal([]byte(`{"id":"q","options":[{"label":"甲"},{"label":"乙"}]}`), &q); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", "0", "3", "2，1", "1,1", "自由输入"} {
		if _, ok := chatAnswer(q, v); ok {
			t.Fatalf("accepted %q", v)
		}
	}
	q.MultiSelect = true
	if a, ok := chatAnswer(q, "2，1"); !ok || a.ID != "q" || len(a.Selected) != 2 || a.Selected[0] != "乙" {
		t.Fatalf("%+v", a)
	}
}
func TestConnectorReviewScopes(t *testing.T) {
	a := &App{}
	key := reviewKey{"rt", "sid"}
	turn := connectors.Turn{Ask: func(ctx context.Context, prompt string, approval bool, valid func(string) bool) (string, error) {
		if !approval || !valid("允许") {
			t.Fatal(prompt)
		}
		return "允许", nil
	}}
	req := &alrt.ApprovalRequest{ToolName: "bash", Reason: "pwd"}
	a.ChatLinks.active.Store(key, turn)
	if r := a.connectorReview(t.Context(), "rt", "sid", req, nil); r.Outcome != alrt.Rejected {
		t.Fatal(r)
	}
	turn.Owner = true
	a.ChatLinks.active.Store(key, turn)
	if r := a.connectorReview(t.Context(), "rt", "sid", req, nil); r.Outcome != alrt.AllowedOnce {
		t.Fatal(r)
	}
}

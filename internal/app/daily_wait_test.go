package app

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestDailyCardWait(t *testing.T) {
	a, _ := newTask41App(t)
	defer a.Close()
	c, err := a.Board.Put(board.Card{ID: "card-demo", Title: "离线测试", Home: a.Identity.ID, WorkspaceID: "ws", State: board.Running, Assignee: "code", Origin: "bot:maker"})
	if err != nil {
		t.Fatal(err)
	}
	sid := TaskSessionID(dailyBrain, "demo")
	g := TaskGrant{Bot: "code", ReviewCard: c.ID, Workspace: "ws", Plugin: dailyBrain, Session: sid, Runtime: "index"}
	if err := a.addGrant(g); err != nil {
		t.Fatal(err)
	}
	if items := a.BoardView(); len(items) != 1 || len(items[0].Sessions) != 1 || items[0].Sessions[0].SessionID != sid {
		t.Fatalf("missing worker %+v", items)
	}
	raw := json.RawMessage(`{"context":"previous","tools":["orchestrator_read"]}`)
	status := func(bot string) string { return string(a.dailyDispatchContext(bot, raw)) }
	pending := &pendingQuestionEntry{info: mesh.PendingQuestion{WorkspaceID: "ws", Request: alrt.QuestionRequest{SessionID: sid, Questions: []alrt.Question{{Question: "private-data"}}}}}
	a.remote.questions["q"] = pending
	if got := status("code"); !strings.Contains(got, c.ID) || !strings.Contains(got, "回答问题") || !strings.Contains(got, "previous") || strings.Contains(got, "private-data") {
		t.Fatal(got)
	}
	if got := status("maker"); strings.Contains(got, c.ID) {
		t.Fatal("cross-bot leak", got)
	}
	pending.info.RuntimeID = "worker"
	pending.info.Request.SessionID = "child"
	a.sessions.parents = map[reviewKey]string{{"worker", "child"}: sid}
	if got := status("code"); !strings.Contains(got, c.ID) {
		t.Fatal("missing child wait", got)
	}
	pending.info.RuntimeID = "unrelated"
	if got := status("code"); strings.Contains(got, c.ID) {
		t.Fatal("cross-runtime child leak", got)
	}
	pending.info.Request.SessionID = sid
	pending.info.WorkspaceID = "other"
	if got := status("code"); strings.Contains(got, c.ID) {
		t.Fatal("cross-workspace leak", got)
	}
	delete(a.remote.questions, "q")
	a.remote.approvals["ap"] = &pendingApprovalEntry{info: mesh.PendingApproval{WorkspaceID: "ws", Request: alrt.ApprovalRequest{SessionID: sid}}}
	if got := status("code"); !strings.Contains(got, "审批") || strings.Contains(got, "回答问题") {
		t.Fatal(got)
	}
	c.State = board.Cancelled
	if _, err := a.Board.Put(c); err != nil {
		t.Fatal(err)
	}
	if got := status("code"); strings.Contains(got, c.ID) {
		t.Fatal("stale wait", got)
	}
}

func TestDailyExecutorsReflectCurrentBot(t *testing.T) {
	a, _ := newTask41App(t)
	defer a.Close()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a.Runtimes.IndexBin = bin
	if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "codex", Command: bin, Plugin: "@precinct/codex"}); err != nil {
		t.Fatal(err)
	}
	d, soul, err := bots.FirstParty("code")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ allowed, want []string }{
		{[]string{"index"}, []string{"index"}},
		{[]string{"pi"}, nil},
		{nil, []string{"index", "codex"}},
	} {
		d.Hands.Executors = tc.allowed
		if _, err := a.Bots.Put(d, soul); err != nil {
			t.Fatal(err)
		}
		if got, ok := a.dailyExecutors("code"); !ok || !slices.Equal(got, tc.want) {
			t.Fatalf("allowed %v got %v ok=%v", tc.allowed, got, ok)
		}
	}
	a.Runtimes.LocalEnabled = func() bool { return false }
	if got, ok := a.dailyExecutors("code"); !ok || len(got) != 0 {
		t.Fatal("local execution disabled", got)
	}
}

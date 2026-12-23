package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestDailyCardWaitWithoutHand(t *testing.T) {
	sid := app.TaskSessionID(dailySource, "worker")
	q := &question{req: alrt.QuestionRequest{SessionID: sid}}
	v := &wsView{questions: []*question{q}}
	s := &Shell{views: map[string]*wsView{"ws": v}}
	s.bots.board = []app.BoardItem{{
		Card:     board.Card{ID: "card-1", State: board.Running, Assignee: "code"},
		Sessions: []board.HandExec{{WorkspaceID: "ws", SessionID: sid}},
	}}
	if got := s.boardItems()[0]; got.State != board.Waiting || got.Column != board.ColYours || s.cardWaits()[got.ID] != 1 {
		t.Fatalf("worker question not on card: %+v", got)
	}
	flow := func() string {
		t.Helper()
		flows, _ := s.botFlows(app.Contact{ID: "code"}, []bots.Message{{From: "bot", ID: "task-started-worker"}})
		if len(flows) != 1 {
			t.Fatal("missing conversation card")
		}
		return flows[0].card.State
	}
	if flow() != board.Waiting {
		t.Fatal("conversation card still running")
	}
	if s.bots.board[0].State != board.Running {
		t.Fatal("changed engine state")
	}
	q.answered = true
	if s.boardItems()[0].State != board.Running || flow() != board.Running {
		t.Fatal("answered question stayed on card")
	}
	q.answered = false
	s.bots.board[0].State = board.Cancelled
	if s.boardItems()[0].State != board.Cancelled {
		t.Fatal("cancelled card shown as waiting")
	}
}

func TestDailyCardOpenPending(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	v := taskPage(t, s, t.TempDir())
	sid := app.TaskSessionID(dailySource, "worker")
	openPage(s, v, sid)
	tk := v.tasks[sid]
	tk.meta.Source, tk.meta.Runtime, tk.meta.Title = dailySource, "index", "离线测试"
	home := s.App.Identity.ID
	m := bots.Message{ID: "task-started-worker", From: "bot", Kind: "message", Text: "开始离线测试", TS: time.Now()}
	if _, err := s.App.Chats.Upsert(home, "code", m); err != nil {
		t.Fatal(err)
	}
	if err := s.App.Chats.MarkRead(home, "code"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.contacts) > 0 })
	openBotPage(s, "code")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	s.mu.Lock()
	s.bots.board = []app.BoardItem{{
		Card:     board.Card{ID: "card-1", Title: "离线测试", State: board.Running, Home: home, Assignee: "code", WorkspaceID: v.ws.ID},
		Sessions: []board.HandExec{{WorkspaceID: v.ws.ID, SessionID: sid, Executor: "index"}},
	}}
	q := &question{req: alrt.QuestionRequest{SessionID: sid, RequestID: "ask", Questions: []alrt.Question{{ID: "one", Question: "怎么测试依赖？"}}}, choice: []int{-1}, multi: [][]bool{nil}, custom: []string{"离线测试"}, answer: make(chan []alrt.Answer, 1)}
	v.questions = []*question{q}
	s.mu.Unlock()
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if err := tt.Click("去处理"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("怎么测试依赖") || s.page != PageWaiting {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("提交"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if !q.answered || len(q.answer) != 1 || s.cardWaits()["card-1"] != 0 {
		t.Fatal("question not resolved")
	}
}

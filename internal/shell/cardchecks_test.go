package shell

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func setBoardCard(t *testing.T, s *Shell, tt *ui.Tester, c board.Card, selectIt bool) {
	t.Helper()
	if _, err := s.App.Board.Put(c); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = PageTasks
	if selectIt {
		s.taskSel = "b:" + c.ID
	}
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if s.bots.loading {
			return false
		}
		for _, it := range s.bots.board {
			if it.ID == c.ID {
				return true
			}
		}
		return false
	})
	tt.Frame()
}

func allText(tt *ui.Tester) string { return strings.Join(tt.Texts(), "\n") }

func TestCardCheckPendingShowsCheckerName(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1440, 900)
	until(t, tt, s, func() bool { return !s.bots.loading })
	home := s.App.Identity.ID
	if _, err := s.App.PutBot(bots.Def{ID: "agui", Name: "阿桂", Source: bots.SourceSelf, Home: home}, "# 阿桂\n"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		for _, ct := range s.bots.contacts {
			if ct.ID == "agui" {
				return !s.bots.loading
			}
		}
		return false
	})
	setBoardCard(t, s, tt, board.Card{ID: "card-check-index", Title: "等 Index 验收", Assignee: "index", Home: home,
		Origin: "index", State: board.Waiting, Review: true, Checker: "index"}, true)
	if !strings.Contains(allText(tt), "Index 验收中") {
		t.Fatalf("missing Index 验收中: %v", tt.Texts())
	}
	setBoardCard(t, s, tt, board.Card{ID: "card-check-bot", Title: "等阿桂验收", Assignee: "agui", Home: home,
		Origin: "bot:agui", State: board.Waiting, Review: true, Checker: "bot:agui"}, true)
	if !strings.Contains(allText(tt), "阿桂 验收中") {
		t.Fatalf("checker bot name not used: %v", tt.Texts())
	}
}

func TestCardCheckDetailAndOwnerActions(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1440, 900)
	until(t, tt, s, func() bool { return !s.bots.loading })
	home := s.App.Identity.ID
	setBoardCard(t, s, tt, board.Card{ID: "card-dep-title", Title: "准备资料", Assignee: "index", Home: home,
		Origin: "index", State: board.Queued}, false)
	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.Local)
	card := board.Card{ID: "card-detail", Title: "整理报告", Assignee: "index", Home: home, Origin: "index",
		State: board.Waiting, Checker: "index", CheckAsked: true, Executor: "index", UserWords: "周五前一定要交", Needs: []string{"card-dep-title"},
		Checks: []board.Check{
			{By: "index", Verdict: board.CheckPass, Note: "可以", At: at},
			{By: "index", Verdict: board.CheckReturn, Note: "还缺数据", At: at.Add(time.Minute)},
			{By: "index", Verdict: board.CheckAsk, Note: "请确认口径", At: at.Add(2 * time.Minute)},
		}}
	setBoardCard(t, s, tt, card, true)
	text := allText(tt)
	for _, want := range []string{"用户原话", "周五前一定要交", "验收记录", "合格", "退回", "交给你", "可以", "还缺数据", "请确认口径", "01-02 03:04", "在等：", "准备资料", "执行者：内置执行者", "算完成", "退回重做"} {
		if !strings.Contains(text, want) {
			t.Fatalf("detail missing %q: %v", want, tt.Texts())
		}
	}
	if strings.Contains(text, "card-dep-title") {
		t.Fatalf("detail showed dependency id instead of title: %v", tt.Texts())
	}
	if err := tt.Click("算完成"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		got, err := s.App.Board.Get(card.ID)
		return err == nil && got.State == board.Done
	})

	ret := board.Card{ID: "card-return", Title: "退回的活", Assignee: "index", Home: home, Origin: "index",
		State: board.Waiting, Checker: "index", CheckAsked: true, Question: "请你看一下"}
	setBoardCard(t, s, tt, ret, true)
	if err := tt.Click("退回重做"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("退回原因") {
		t.Fatalf("return form missing: %v", tt.Texts())
	}
	if err := tt.Click("退回重做"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got, _ := s.App.Board.Get(ret.ID); got.State != board.Waiting {
		t.Fatalf("empty reason returned the card: %+v", got)
	}
	if !strings.Contains(allText(tt), "退回必须写明原因") {
		t.Fatalf("empty reason not explained: %v", tt.Texts())
	}
	tt.Frame()
	tt.Type("改用表格给出来")
	tt.Frame()
	if err := tt.Click("退回重做"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		got, err := s.App.Board.Get(ret.ID)
		return err == nil && got.State == board.Queued && len(got.Answers) == 1 && got.Answers[0].Text == "改用表格给出来"
	})
}

func TestAdoptCardSingleIndexRowWithExecutor(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1440, 900)
	until(t, tt, s, func() bool { return !s.bots.loading })
	card, err := s.App.AdoptCard(context.Background(), sidecar.AdoptCardRequest{By: "index", Key: "ticket-ui", Title: "认领的活", Executor: "index"})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = PageTasks
	s.taskSel = "b:" + card.ID
	s.panelTasks = func() []app.PanelTask {
		return []app.PanelTask{{Plugin: dailySource, PanelTask: sidecar.PanelTask{ID: "ticket-ui", Title: "旧的只读行", State: "running", Origin: "daily"}}}
	}
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if s.bots.loading {
			return false
		}
		for _, it := range s.bots.board {
			if it.ID == card.ID {
				return true
			}
		}
		return false
	})
	tt.Frame()
	text := allText(tt)
	if !strings.Contains(text, "认领的活") || !strings.Contains(text, "Index") || !strings.Contains(text, "执行者：内置执行者") {
		t.Fatalf("adopted card row/detail wrong: %v", tt.Texts())
	}
	if strings.Contains(text, "旧的只读行") {
		t.Fatalf("adopted card showed a second read-only row: %v", tt.Texts())
	}
	s.mu.Lock()
	rows := s.taskRows()
	s.mu.Unlock()
	n := 0
	for _, r := range rows {
		if r.id == card.ID || r.id == "ticket-ui" {
			if r.id == card.ID {
				n++
			}
		}
	}
	if n != 1 {
		t.Fatalf("adopted card rows = %d, want 1: %+v", n, rows)
	}
}

func TestCardOrdinaryQuestionHasNoCheckActions(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1440, 900)
	until(t, tt, s, func() bool { return !s.bots.loading })
	home := s.App.Identity.ID
	card := board.Card{ID: "card-question", Title: "中途提问", Assignee: "index", Home: home, Origin: "index",
		State: board.Waiting, Checker: "index", Delivered: true, Question: "用什么颜色？"}
	setBoardCard(t, s, tt, card, true)
	text := allText(tt)
	if strings.Contains(text, "算完成") || strings.Contains(text, "退回重做") {
		t.Fatalf("ordinary question showed check actions: %v", tt.Texts())
	}
	if !strings.Contains(text, "用什么颜色？") {
		t.Fatalf("ordinary question missing: %v", tt.Texts())
	}
}

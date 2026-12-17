package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

func TestSchedulerSettingsAndBoard(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "任务并发")
	if _, ok := tt.Find("全局并发上限"); !ok {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "全局并发上限")
	boardClick(t, tt, "3")
	// Two choices in a row: the disk is written behind the window, and the
	// first is not lost.
	tt.Scroll(700, 400, 0, 300)
	tt.Frame()
	boardClick(t, tt, "单轮时长上限")
	boardClick(t, tt, "2 小时")
	db, err := s.App.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	want := sched.Limits{Global: 3, Timeout: 2 * time.Hour}
	for end := time.Now().Add(20 * time.Second); db.Limits() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("settings not persisted: %v", db.Limits())
		}
	}
	c, err := s.App.TryAutomation(t.Context(), app.AutomationInput{Bot: "code", Prompt: "检查排队"})
	if err != nil {
		t.Fatal(err)
	}
	items := s.App.BoardView()
	for _, item := range items {
		if item.ID == c.ID && item.QueueLabel != "" && cardNote(item) == item.QueueLabel {
			return
		}
	}
	t.Fatal("missing queue label", items)
}

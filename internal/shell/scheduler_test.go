package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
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
	db, err := s.App.Scheduler()
	if err != nil || db.Limits().Global != 3 {
		t.Fatalf("settings not persisted: %v, %v", err, db.Limits())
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

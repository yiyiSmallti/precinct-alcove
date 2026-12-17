package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestAutomationEditorRoundTrip(t *testing.T) {
	s := &Shell{}
	for _, spec := range []string{"5 9 * * *", "4 20 * * 0", "15 * * * *", "30 8 * * 1-5", "0,30 8-18 * * 1,3,5"} {
		at := app.Automation{ID: "a", Name: "例行", TZ: "Asia/Shanghai", Cron: spec, Options: app.AutomationOptions{GraceMinutes: 35, Precheck: "exit 1", TimeoutSeconds: 4, Worktree: true, Runtime: "index", Results: "notify"}}
		s.editAutomation(at)
		in, err := s.automationInput(s.autos.editing)
		if err != nil || in.Cron != spec || in.Options != at.Options || in.Name != at.Name || in.TZ != at.TZ {
			t.Errorf("%s: %+v, %v", spec, in, err)
		}
	}
	f := autoForm{autoEditor: newAutoEditor()}
	f.mode, f.once, f.zone = "once", "2026-03-08 02:30", "America/Los_Angeles"
	if _, err := s.automationInput(&f); err == nil {
		t.Fatal("accepted nonexistent local time")
	}
	f.once = "2026-03-08 03:30"
	in, err := s.automationInput(&f)
	if err != nil || !in.Options.Once.Equal(time.Date(2026, 3, 8, 10, 30, 0, 0, time.UTC)) {
		t.Fatal(in, err)
	}
}
func TestAutomationHourlyForm(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.contacts) > 0 })
	if err := tt.Click("新建"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("什么时候 每小时"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	f := s.autos.editing
	f.prompt = "检查"
	f.minute = "17"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.autos.editing == nil && len(s.autos.list) > 0 })
	tt.Frame()
	if !tt.HasText("每小时 17 分") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.autos.history != nil && !s.autos.history.loading })
	tt.Frame()
	if !tt.HasText("运行历史") {
		t.Fatal(tt.Texts())
	}
}

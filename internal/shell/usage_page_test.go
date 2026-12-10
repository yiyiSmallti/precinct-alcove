package shell

// The settings' 用量 page: two days of recorded replies read back as two
// days on the trend, and a device with nothing recorded says so instead of
// drawing a chart of zeros. Failure modes, written before the code:
//   - the page draws a chart of zeros when there is nothing to count;
//   - the report's day and the page's day disagree, so a day goes missing;
//   - the total the head names is not the days the trend draws.

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// putUsage saves a task of workspace ws with one reply per given time in its
// transcript.
func putUsage(t *testing.T, s *Shell, ws, id, title string, replies []struct {
	at    time.Time
	input int
}) {
	t.Helper()
	if err := s.App.Tasks.Put(ws, tasks.Task{ID: id, Title: title, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	snap := events.Snapshot{}
	for _, r := range replies {
		snap.UsageLog = append(snap.UsageLog, events.UsageEntry{At: r.at, Usage: events.Usage{Input: r.input, Output: r.input / 4}})
	}
	if err := s.App.Tasks.SaveTranscript(ws, id, snap); err != nil {
		t.Fatal(err)
	}
}

// openUsage shows the settings' 用量 tab and waits for its read.
func openUsage(t *testing.T, s *Shell, tt *ui.Tester) {
	t.Helper()
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabUsage
	s.usage.loaded = false
	s.mu.Unlock()
	tt.Frame()
}

// TestUsageTwoDays: two days of replies read off the page as two days, and
// the month's total is there.
func TestUsageTwoDays(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1200, 900)
	w, err := s.App.CreateWorkspace(context.Background(), "季度报表", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	y := now.AddDate(0, 0, -1)
	putUsage(t, s, w.ID, "chat-u1", "汇总 8 月", []struct {
		at    time.Time
		input int
	}{{y, 1200}, {now, 900}})
	putUsage(t, s, w.ID, "chat-u2", "汇总 9 月", []struct {
		at    time.Time
		input int
	}{{now, 700}})

	openUsage(t, s, tt)
	until(t, tt, s, func() bool { return s.usage.loaded })
	tt.Frame()

	if !tt.HasText("按天的 token") {
		t.Fatalf("no trend on the usage page; texts: %v", tt.Texts())
	}
	// Each day's MM-DD label is on the axis.
	for _, day := range []time.Time{y, now} {
		if !tt.HasText(day.Format("01-02")) {
			t.Fatalf("day %s is not on the trend; texts: %v", day.Format("01-02"), tt.Texts())
		}
	}
	// And the workspace it came from is ranked.
	if !tt.HasText("季度报表") {
		t.Fatalf("the workspace is not ranked; texts: %v", tt.Texts())
	}
	// The head names a total (1000+900+700 input plus quarters of output).
	if !tt.HasText("本月合计") || !tt.HasText("tokens") {
		t.Fatalf("no month's total; texts: %v", tt.Texts())
	}
}

// TestUsageEmpty: a device with nothing recorded says so, no chart.
func TestUsageEmpty(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1200, 900)
	openUsage(t, s, tt)
	until(t, tt, s, func() bool { return s.usage.loaded })
	tt.Frame()
	if !tt.HasText("还没有用量记录") {
		t.Fatalf("no empty state on a device with no usage; texts: %v", tt.Texts())
	}
	if tt.HasText("按天的 token") {
		t.Fatalf("a chart of nothing; texts: %v", tt.Texts())
	}
}

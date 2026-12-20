package shell

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The first dispatch has only a trigger. There need not be a task-panel
// row after the daily plugin restarts.
func historyFixture(t *testing.T, s *Shell, v *wsView) []*taskView {
	t.Helper()
	var runs []*taskView
	for i := 1; i <= 3; i++ {
		id := app.TaskSessionID(dailySource, fmt.Sprintf("attempt-%d", i))
		at := time.Date(2026, 12, 16, 8, 10*i, 0, 0, time.Local)
		tk := s.addTask(v, tasks.Task{ID: id, Title: "检查运行记录", Source: dailySource, Runtime: "codex", CreatedAt: at, UpdatedAt: at})
		body := strings.Replace(dailyTestPrompt, "\"assignment\":\"Routing note (not the source request): 显示真实进度\",", "", 1)
		tk.session.Entries = []*events.Entry{
			{Key: "request", Kind: events.User, Text: body},
			{Key: "step", Kind: events.Tool, ToolName: "bash", Args: `{"command":"git status"}`, Done: true, Result: "ok"},
			{Key: "answer", Kind: events.Assistant, Text: fmt.Sprintf("本次检查已结束，共核对 %d 份记录。", i)},
		}
		runs = append(runs, tk)
	}
	return runs
}

func TestDispatchHistorySidebar(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 780)
	v := taskPage(t, s, t.TempDir())
	runs := historyFixture(t, s, v)
	runs[0].meta.UpdatedAt = runs[2].meta.CreatedAt.Add(time.Hour)
	other := s.addTask(v, tasks.Task{ID: "chat-other", Title: "整理项目清单", CreatedAt: runs[0].meta.CreatedAt.Add(-time.Hour)})
	s.openTask(v, runs[2].meta.ID)
	shots := func(name string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		if dir := os.Getenv("ALCOVE_HISTORY_SCREENS"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, byStatus := range []bool{false, true} {
		s.settings.SidebarGTD = byStatus
		s.statusToggled[groupDone] = true
		rows := s.projectSessions(v)
		if byStatus {
			rows = s.statusSessions()
		}
		var series *dispatchGroup
		for _, row := range rows {
			if row.v == v && row.tk != other {
				if row.tk != runs[2] || series != nil {
					t.Fatal("visible duplicate or wrong primary")
				}
				series = row.series
			}
		}
		if series == nil || len(series.runs) != 3 {
			t.Fatal("history lost")
		}
		shots(fmt.Sprintf("sidebar-%t", byStatus))
		if !tt.HasText("3 次") {
			t.Fatal(tt.Texts())
		}
		boardClick(t, tt, "查看3次执行")
		shots(fmt.Sprintf("history-%t", byStatus))
		boardClick(t, tt, executionLabel(1, series.runs[0]))
		if v.current != runs[0].meta.ID || !tt.HasText("第 1 次") || !tt.HasText("核对 1 份记录") {
			t.Fatal(v.current, tt.Texts())
		}
		boardClick(t, tt, "查看3次执行")
		if v.current != runs[0].meta.ID {
			t.Fatal("opening history switched the task")
		}
		boardClick(t, tt, executionLabel(3, series.runs[2]))
		if v.current != runs[2].meta.ID {
			t.Fatal("newest not accessible")
		}
	}
	s.settings.SidebarGTD = false
	s.openTask(v, runs[0].meta.ID)
	s.stepTask(1)
	if v.current != other.meta.ID {
		t.Fatal("keyboard stopped at hidden row", v.current)
	}
	if len(v.tasks) != 4 {
		t.Fatal("removed a session")
	}
}

func TestDispatchHistoryIdentityAndActivity(t *testing.T) {
	s, tt := newShell(t)
	// Load still reads the contacts, which replaces the dispatchers set below.
	until(t, tt, s, func() bool { return !s.bots.loading })
	v := taskPage(t, s, t.TempDir())
	runs := historyFixture(t, s, v)
	board := func() []taskRow {
		var rows []taskRow
		for _, tk := range v.tasks {
			r := s.sidebarSession(v, tk)
			rows = append(rows, taskRow{ws: v.ws.ID, tk: r.tk, mark: r.status.mark, state: r.status.word})
		}
		return joinDispatches(rows)
	}
	check := func(n int) {
		t.Helper()
		if rows := s.projectSessions(v); len(rows) != n {
			t.Fatalf("time: got %d want %d", len(rows), n)
		}
		if rows := board(); len(rows) != n {
			t.Fatalf("board: got %d want %d", len(rows), n)
		}
	}
	check(1)
	runs[0].meta.Unread = true
	rows := board()
	if !rows[0].series.unreadHistory {
		t.Fatal("missing unread history")
	}
	runs[0].err = "执行中断"
	rows = board()
	if loose := markBoardPending(rows, s.inboxEntries()); len(loose) != 0 || rows[0].pending != 1 {
		t.Fatal("historic failure detached from its task", len(loose), rows[0].pending)
	}
	runs[0].err = ""
	runs[0].meta.Unread = false
	// Load reads contacts in the background; let it finish before installing
	// the synthetic dispatcher list, or the read replaces it.
	for {
		s.mu.Lock()
		done := !s.bots.loading && !s.bots.again
		s.mu.Unlock()
		if done {
			break
		}
		time.Sleep(time.Millisecond)
	}
	ct := app.Contact{ID: "code", Home: s.App.Identity.ID, DispatchRuns: []string{"attempt-1", "attempt-2", "attempt-3"}}
	// As a frame holds it: the contacts loading in the background would put
	// their own dispatchers back.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bots.dispatchers = dispatchers([]app.Contact{ct})
	if jobs := s.collaboration(ct).jobs; len(jobs) != 1 || jobs[0].task != runs[2] {
		t.Fatal("duplicate progress")
	}
	runs[0].starting = true
	if got := s.projectSessions(v); len(got) != 1 || got[0].tk != runs[0] {
		t.Fatal("running session hidden")
	}
	a := &approval{}
	a.req.SessionID = runs[1].meta.ID
	v.approvals = []*approval{a}
	check(2)
	if jobs := s.collaboration(ct).jobs; len(jobs) != 2 {
		t.Fatal("hidden approval")
	}
	runs[2].meta.Pinned = true
	check(3)
	a.answered = true
	runs[0].starting = false
	runs[2].meta.Pinned = false
	check(1)
	runs[0].session.Entries[0].Text = strings.Replace(dailyTestPrompt, "\"ticket\"", "\"different\"", 1)
	check(2)
	runs[1].meta.Source = ""
	check(3)
	runs[1].meta.Source = dailySource
	if rows := joinDispatches([]taskRow{{ws: "a", tk: runs[1]}, {ws: "b", tk: runs[2]}}); len(rows) != 2 {
		t.Fatal("crossed workspaces")
	}
	for i := 0; i < 3; i++ {
		s.addTask(v, tasks.Task{ID: fmt.Sprint(i), Title: runs[2].meta.Title})
	}
	check(5)
}

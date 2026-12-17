package app

// UsageReport counts the replies sessions recorded: two days of them in
// one workspace read back as two days, this workspace on top; a fresh
// install counts nothing at all. Failure modes, written before the code:
//   - a reply's tokens counted twice, once from its history and once from
//     the latest-reply snapshot beside it;
//   - a session saved before reply history was kept counted on no day;
//   - a day keyed in UTC while the page groups it in local time.

import (
	"context"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestUsageReportCountsTwoDays(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(context.Background(), "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "chat-u1", Title: "甲", UpdatedAt: yesterday}); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.SaveTranscript(w.ID, "chat-u1", events.Snapshot{UsageLog: []events.UsageEntry{
		{At: yesterday, Usage: events.Usage{Input: 1000, Output: 200, CacheRead: 50}},
		{At: time.Now(), Usage: events.Usage{Input: 500, Output: 100}},
	}}); err != nil {
		t.Fatal(err)
	}
	rep := a.UsageReport()
	if len(rep.Days) != 2 {
		t.Fatalf("days: %v", rep.Days)
	}
	if want := yesterday.Local().Format("2006-01-02"); rep.Days[0].Day != want {
		t.Fatalf("first day %q, want %q", rep.Days[0].Day, want)
	}
	if rep.Total.Total != 1850 || rep.Total.Replies != 2 {
		t.Fatalf("total: %+v, want 1850 tokens in 2 replies", rep.Total)
	}
	if rep.Month.Total < 600 || rep.Month.Total > rep.Total.Total {
		t.Fatalf("month total %d outside today's 600 and the overall %d", rep.Month.Total, rep.Total.Total)
	}
	if len(rep.Workspaces) != 1 || rep.Workspaces[0].Name != "项目" || rep.Workspaces[0].Total != 1850 {
		t.Fatalf("workspaces: %+v", rep.Workspaces)
	}
}

func TestUsageReportEmptyWithoutReplies(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	rep := a.UsageReport()
	if rep.Total.Total != 0 || len(rep.Days) != 0 || len(rep.Workspaces) != 0 {
		t.Fatalf("a fresh install counted usage: %+v", rep)
	}
}

package app

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// The shell lists an agreed task before task.start records its worktree:
// recordGrantedTask must fill the worktree in, whichever write lands first,
// or the first prompt refuses the task as deleted.
func TestRecordGrantedTaskFillsWorktree(t *testing.T) {
	wt := &worktree.Info{Name: "p--n", Path: "/wt/p--n", Branch: "alcove/p--n"}
	g := TaskGrant{Plugin: "@p/x", Workspace: "w1", Session: "task-abcd-1", Runtime: "index", At: time.Now().UTC(), Unstarted: true, Worktree: "n", WorktreeInfo: wt}
	shell := tasks.Task{ID: g.Session, Title: "t", Source: g.Plugin, Runtime: "index"}

	for _, shellFirst := range []bool{true, false} {
		a := invApp(t)
		if shellFirst {
			if err := a.Tasks.Put(g.Workspace, shell); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.recordGrantedTask(g, "t"); err != nil {
			t.Fatal(err)
		}
		if !shellFirst {
			if err := a.Tasks.Put(g.Workspace, shell); err != nil {
				t.Fatal(err)
			}
		}
		got, ok := a.Tasks.Get(g.Workspace, g.Session)
		if !ok || got.Worktree == nil || got.Worktree.Path != wt.Path {
			t.Fatalf("shellFirst=%v: task %+v", shellFirst, got)
		}
	}
}

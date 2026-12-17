package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A rewind gives the task a new id: its place among the tasks, its subtasks
// in other workspaces and its checkout all follow.
func TestChatRewindKeepsPlacement(t *testing.T) {
	a := &App{}
	a.Layout.Root = t.TempDir()
	a.Tasks = &tasks.Store{Path: a.Layout.Tasks(), Dir: a.Layout.Transcripts()}
	src := tasks.Task{ID: "chat-old", Runtime: "index", Worktree: &worktree.Info{Path: filepath.Join(a.Layout.Worktrees(), "chat-old")}, Placement: tasks.Placement{Status: "review"}}
	child := tasks.Task{ID: "chat-child", Placement: tasks.Placement{Parent: tasks.Ref{Workspace: "ws", ID: src.ID}}}
	for ws, task := range map[string]tasks.Task{"ws": src, "other": child} {
		if err := a.Tasks.Put(ws, task); err != nil {
			t.Fatal(err)
		}
	}
	log := a.chatLog(src.ID)
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a.live.task(a, "ws", src.ID).mu.Unlock()
	next := src
	next.ID, next.Checkout = "chat-new", src.ID
	p := &ChatBranch{ws: "ws", source: src, log: log, Rewind: true, snapshot: events.Snapshot{}}

	release, err := a.spaceUse.acquire(src.Worktree.Path, true)
	if err != nil {
		t.Fatal(err)
	}
	if a.PublishChat(p, next, nil) == nil {
		t.Fatal("rewound while the checkout was being cleaned")
	}
	release()
	if err := a.PublishChat(p, next, nil); err != nil {
		t.Fatal(err)
	}
	if got, ok := a.Tasks.Get("ws", next.ID); !ok || got.Placement.Status != "review" || got.Checkout != src.ID {
		t.Fatalf("%+v", got)
	}
	if got, _ := a.Tasks.Get("other", child.ID); got.Placement.Parent != (tasks.Ref{Workspace: "ws", ID: next.ID}) {
		t.Fatalf("subtask: %+v", got.Placement)
	}
	if len(a.live.of("ws")) != 0 {
		t.Fatal("the replaced task is still live")
	}
}

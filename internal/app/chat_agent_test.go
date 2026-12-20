package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func agentChatApp(t *testing.T) *App {
	a := &App{}
	a.Layout.Root = t.TempDir()
	a.Tasks = &tasks.Store{Path: a.Layout.Tasks(), Dir: a.Layout.Transcripts()}
	return a
}

func agentSnap() events.Snapshot {
	return events.Snapshot{Title: "排序", Seq: 9, UsageLog: []events.UsageEntry{{}}, Entries: []events.Entry{
		{Kind: events.User, Text: "one"},
		{Kind: events.Assistant, Text: "r1"},
		// What Alcove put before the message (pinned notes) shows with it.
		{Kind: events.User, Text: "批注：第 3 行\n\ntwo"},
		{Kind: events.Tool, ToolName: "write"},
		{Kind: events.Assistant, Text: "r2"},
		{Kind: events.User, Text: "three"},
		{Kind: events.Assistant, Text: "r3"},
	}}
}

// A rewind of another executor's task, when the executor cannot fork:
// the task is replaced by a new session that is told the conversation
// before the cut with its first message, and the file snapshots of the
// messages kept go with it.
func TestAgentChatRewindRebuilds(t *testing.T) {
	a := agentChatApp(t)
	src := tasks.Task{ID: "chat-src", Title: "排序", Runtime: "claude-code", Pinned: true}
	if err := a.Tasks.Put("ws", src); err != nil {
		t.Fatal(err)
	}
	for _, m := range []tasks.ChatMark{{ID: "c1", Text: "one"}, {ID: "c2", Text: "two"}, {ID: "c3", Text: "three"}} {
		if err := a.Tasks.AddChatMark("ws", src.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	snap := agentSnap()
	p, err := a.PlanChat("ws", src, snap, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Rewind || !p.Agent() || p.MessageID != "c2" || p.keepTurns != 1 || p.dropTurns != 2 || len(p.snapshot.Entries) != 2 || len(p.snapshot.UsageLog) != 1 {
		t.Fatalf("plan %+v", p)
	}
	next := ChatNext(src, true, "chat-new", "分叉 · ")
	if err := a.PublishChat(p, next, nil); err != nil {
		t.Fatal(err)
	}
	if !p.Next.Rebuilt {
		t.Fatal("not marked rebuilt")
	}
	if _, ok := a.Tasks.Get("ws", src.ID); ok {
		t.Fatal("the rewound task is still there")
	}
	got, ok := a.Tasks.Get("ws", "chat-new")
	if !ok || !got.Rebuilt || !got.Pinned || got.Runtime != "claude-code" {
		t.Fatalf("new task %+v", got)
	}
	var saved events.Snapshot
	if err := a.Tasks.LoadTranscript("ws", "chat-new", &saved); err != nil || len(saved.Entries) != 2 || saved.Entries[1].Text != "r1" {
		t.Fatalf("transcript %v %+v", err, saved)
	}
	if m := a.Tasks.ChatMarks("ws", "chat-new"); len(m) != 1 || m[0].ID != "c1" {
		t.Fatalf("marks %+v", m)
	}
	if a.Tasks.ChatMarks("ws", src.ID) != nil || a.Tasks.Seed("ws", src.ID) != "" {
		t.Fatal("the old task's files are left")
	}
	// The first message carries the history, once.
	prompt, sent := a.RebuiltPrompt("ws", "chat-new", "改成降序")
	if !agents.IsRebuilt(prompt) || !strings.Contains(prompt, "one") || !strings.Contains(prompt, "r1") || strings.Contains(prompt, "three") || agents.StripRebuild(prompt) != "改成降序" {
		t.Fatalf("first prompt %q", prompt)
	}
	sent()
	if again, _ := a.RebuiltPrompt("ws", "chat-new", "再来"); again != "再来" {
		t.Fatalf("second prompt %q", again)
	}
}

// A fork keeps the reply's whole turn, and the old task goes on.
func TestAgentChatFork(t *testing.T) {
	a := agentChatApp(t)
	src := tasks.Task{ID: "chat-src", Title: "排序", Runtime: "codex"}
	if err := a.Tasks.Put("ws", src); err != nil {
		t.Fatal(err)
	}
	p, err := a.PlanChat("ws", src, agentSnap(), 4)
	if err != nil {
		t.Fatal(err)
	}
	if p.Rewind || p.keepTurns != 2 || p.dropTurns != 1 || len(p.snapshot.Entries) != 5 || p.snapshot.UsageLog != nil {
		t.Fatalf("plan %+v", p)
	}
	next := ChatNext(src, false, "chat-fork", "分叉 · ")
	if next.ForkedFrom != src.ID || next.Title != "分叉 · 排序" || next.Runtime != "codex" {
		t.Fatalf("next %+v", next)
	}
	if err := a.PublishChat(p, next, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Tasks.Get("ws", src.ID); !ok {
		t.Fatal("the forked task is gone")
	}
	if !strings.Contains(a.Tasks.Seed("ws", "chat-fork"), "r2") {
		t.Fatal("no history for the fork")
	}
	// Forking at the start carries nothing: a plain new session.
	p, err = a.PlanChat("ws", src, agentSnap(), 0)
	if err != nil || p.brief != "" {
		t.Fatalf("%v %q", err, p.brief)
	}
}

// A rebuilt task's session begins at its first message: the turns before
// it are inherited rows, not the executor's.
func TestAgentChatRebuiltTurns(t *testing.T) {
	a := agentChatApp(t)
	src := tasks.Task{ID: "chat-src", Runtime: "pi", Rebuilt: true}
	snap := agentSnap()
	snap.Entries[5].Text = agents.WithRebuild("old", "three")
	p, err := a.PlanChat("ws", src, snap, 6)
	if err != nil || p.keepTurns != 1 || p.dropTurns != 0 {
		t.Fatalf("%v %+v", err, p)
	}
	if strings.Contains(p.brief, "old") {
		t.Fatalf("history nested: %q", p.brief)
	}
	if p, err = a.PlanChat("ws", src, snap, 2); err != nil || p.keepTurns != 0 {
		t.Fatalf("before its session: %v %+v", err, p)
	}
	// Terminals and plugins' tasks are not cut.
	for _, bad := range []tasks.Task{{ID: "chat-t", Runtime: tasks.RuntimeTerminal}, {ID: "chat-p", Runtime: "pi", Source: "@x/y"}, {ID: "task-1", Runtime: "pi"}} {
		if _, err := a.PlanChat("ws", bad, snap, 0); !errors.Is(err, errChatChanged) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
}

func TestChatRow(t *testing.T) {
	entries := []events.Entry{{Kind: events.User, Text: "go"}, {Kind: events.Assistant, Text: "ok"}, {Kind: events.User, Text: "go"}}
	if ChatRow(entries, mesh.TaskChatRequest{Kind: events.User, Text: "go", Nth: 1}) != 2 || ChatRow(entries, mesh.TaskChatRequest{Kind: events.User, Text: "ok"}) != -1 {
		t.Fatal("wrong row")
	}
}

// A device with no window (alcove --host) rewinds for another device
// itself, and only for a device with full control.
func TestServeChatHeadless(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &credentials.MemorySecrets{}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := tasks.Task{ID: "chat-src", Title: "排序", Runtime: "claude-code"}
	if err := a.Tasks.Put(w.ID, src); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.SaveTranscript(w.ID, src.ID, agentSnap()); err != nil {
		t.Fatal(err)
	}
	req, _ := json.Marshal(mesh.TaskChatRequest{WorkspaceID: w.ID, SessionID: src.ID, Kind: events.User, Text: "three"})
	if _, err := a.serveChat(context.Background(), mesh.RoleReadOnly, req); err == nil {
		t.Fatal("read-only device rewound a task")
	}
	out, err := a.serveChat(context.Background(), mesh.RoleFull, req)
	if err != nil {
		t.Fatal(err)
	}
	resp := out.(mesh.TaskChatResponse)
	if !resp.Rewind || !resp.Rebuilt {
		t.Fatalf("%+v", resp)
	}
	if _, ok := a.Tasks.Get(w.ID, src.ID); ok {
		t.Fatal("old task left")
	}
	var saved events.Snapshot
	if err := a.Tasks.LoadTranscript(w.ID, resp.SessionID, &saved); err != nil || len(saved.Entries) != 5 {
		t.Fatalf("%v %d", err, len(saved.Entries))
	}
}

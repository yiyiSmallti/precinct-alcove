package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// What a read left out of the page (Note) does not stop the watch; a verdict
// or checks read in part (Warning) are no change, and the rest is still told.
func TestPRWatchPartialReads(t *testing.T) {
	a := &App{cfg: Config{DataDir: t.TempDir()}}
	p := &forge.PR{URL: "https://gitlab.com/t/a/-/merge_requests/8", Number: 8, State: "open", Mergeable: "mergeable",
		Warning: "检查：offline", Note: "仅显示前 1000 个讨论"}
	save := func(on *bool) PRWatch {
		t.Helper()
		w, err := a.UpdatePRWatch("ws", "task", p, 1, on)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	on := true
	save(&on)
	p.Warning, p.Review = "", "approved"
	p.Checks = []forge.Check{{Name: "unit", State: "success"}}
	if w := save(nil); len(w.Notices) != 0 {
		t.Fatal("the first whole read was taken for a change", w.Notices)
	}
	p.Review = "changes_requested"
	if w := save(nil); len(w.Notices) != 1 || !strings.Contains(w.Notices[0].Text, "要求修改") {
		t.Fatal("a note silenced the watch", w.Notices)
	}
	p.Warning, p.Review, p.Checks, p.Mergeable = "检查：offline", "", nil, "conflicting"
	w := save(nil)
	if len(w.Notices) != 2 || !strings.Contains(w.Notices[1].Text, "有合并冲突") || strings.Contains(w.Notices[1].Text, "待评审") {
		t.Fatal(w.Notices)
	}
	p.State = "merged"
	if w := save(nil); len(w.Notices) != 3 || !strings.Contains(w.Notices[2].Text, "已合并") {
		t.Fatal(w.Notices)
	}
}

func TestPRWatchReopenedAndDeleted(t *testing.T) {
	old := LookupPR
	t.Cleanup(func() { LookupPR = old })
	now := forge.PR{URL: "https://github.com/team/app/pull/8", Number: 8, State: "open"}
	reads := 0
	LookupPR = func(context.Context, string, string, forge.Options) (*forge.PR, error) {
		reads++
		p := now
		return &p, nil
	}
	data, dir := t.TempDir(), t.TempDir()
	a := &App{cfg: Config{DataDir: data}, Tasks: &tasks.Store{Path: filepath.Join(data, "tasks.json")}}
	if err := a.Tasks.Put("ws", tasks.Task{ID: "task"}); err != nil {
		t.Fatal(err)
	}
	start := now
	if _, err := a.WatchPR("ws", "task", dir, &start, 1, true); err != nil {
		t.Fatal(err)
	}
	file := a.prWatchFile("ws", "task")
	now.State = "closed"
	a.pollPRWatches(t.Context())
	a.pollPRWatches(t.Context()) // once as closed, and then seldom
	before := reads
	if a.pollPRWatches(t.Context()); reads != before {
		t.Fatal("a closed request is read every round")
	}
	now.State = "open"
	prClosedRead.Store(file, time.Now().Add(-prWatchEveryClosed))
	a.pollPRWatches(t.Context())
	w, err := a.UpdatePRWatch("ws", "task", nil, 0, nil)
	if err != nil || len(w.Notices) != 2 || !strings.Contains(w.Notices[1].Text, "已重开") {
		t.Fatal(w.Notices, err)
	}

	// The session shares the workspace's folder, which outlives it.
	if err := a.Tasks.Remove("ws", "task"); err != nil {
		t.Fatal(err)
	}
	before = reads
	a.pollPRWatches(t.Context())
	if _, err := os.Stat(file); reads != before || !os.IsNotExist(err) {
		t.Fatal("a deleted session is still read", reads-before, err)
	}
	// A read that was under way does not bring the watch back.
	if w, err := a.UpdatePRWatch("ws", "task", &start, 1, nil); err != nil || w.Enabled {
		t.Fatal(w, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("the watch came back")
	}
}

// The resident host's sessions are in no list of this window's own: its
// snapshot says which are left.
func TestPRWatchHostSessions(t *testing.T) {
	data := t.TempDir()
	a := &App{cfg: Config{DataDir: data}, Tasks: &tasks.Store{Path: filepath.Join(data, "tasks.json")}}
	if err := a.Tasks.Put("ws", tasks.Task{ID: "own"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"own", "kept", "gone"} {
		if _, err := a.WatchPR("ws", id, data, &forge.PR{URL: "https://github.com/t/a/pull/1", State: "merged"}, 0, true); err != nil {
			t.Fatal(err)
		}
	}
	a.pollPRWatches(t.Context())
	a.KeepPRWatches(map[string]bool{"ws\x00kept": true})
	for id, want := range map[string]bool{"own": true, "kept": true, "gone": false} {
		if _, err := os.Stat(a.prWatchFile("ws", id)); (err == nil) != want {
			t.Error(id, err)
		}
	}
}

func TestSnapshotMarksUnreadableTasksAndWatchesKeepTheySurvive(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bad := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bad, "as-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	validTasksPath := a.Tasks.Path
	a.Tasks.Path = filepath.Join(bad, "as-dir")
	snap, err := a.BuildSnapshot(mesh.RoleFull)
	if err != nil {
		t.Fatal(err)
	}
	if snap.WorkspacesUnreadable || len(snap.UnreadableTasks) != 1 || snap.UnreadableTasks[0] != w.ID {
		t.Fatalf("failure not recorded: wsUnreadable=%v tasksUnreadable=%v", snap.WorkspacesUnreadable, snap.UnreadableTasks)
	}
	if _, listed := snap.Tasks[w.ID]; listed {
		t.Fatalf("failed task list was sent as listed: %v", snap.Tasks)
	}

	// Watches of the unreadable workspace stay; a watch in a listed workspace
	// whose task is gone still goes. A deleted workspace is not in the
	// snapshot at all and its watch goes too.
	for _, id := range []string{"kept", "gone"} {
		if _, err := a.WatchPR(w.ID, id, w.Dir, &forge.PR{URL: "https://github.com/t/a/pull/1", State: "merged"}, 0, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.WatchPR("deleted-ws", "old", w.Dir, &forge.PR{URL: "https://github.com/t/a/pull/1", State: "merged"}, 0, true); err != nil {
		t.Fatal(err)
	}
	unreadable := map[string]bool{}
	for _, id := range snap.UnreadableTasks {
		unreadable[id] = true
	}
	a.KeepPRWatchesUnreadable(map[string]bool{}, unreadable)
	for id, want := range map[string]bool{w.ID + "\x00kept": true, w.ID + "\x00gone": true, "deleted-ws\x00old": false} {
		ws, task, _ := strings.Cut(id, "\x00")
		if _, err := os.Stat(a.prWatchFile(ws, task)); (err == nil) != want {
			t.Errorf("%s exists=%v want=%v", id, err == nil, want)
		}
	}

	// A failed workspace read says so and is not mistaken for an empty list.
	a.Tasks.Path = validTasksPath
	validWS := a.Workspaces.Path
	a.Workspaces.Path = filepath.Join(bad, "as-dir")
	snap, err = a.BuildSnapshot(mesh.RoleFull)
	if err != nil {
		t.Fatal(err)
	}
	a.Workspaces.Path = validWS
	if !snap.WorkspacesUnreadable || snap.UnreadableTasks == nil {
		t.Fatalf("workspace read failure not recorded: %+v", snap)
	}
}

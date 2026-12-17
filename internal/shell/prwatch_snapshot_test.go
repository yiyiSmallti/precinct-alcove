package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestKeepPRWatchesSnapshotAndOldHost(t *testing.T) {
	s, _ := newShell(t)
	dir := t.TempDir()
	pr := &forge.PR{URL: "https://github.com/t/a/pull/1", State: "merged"}
	watch := func(ws, id string) {
		t.Helper()
		if _, err := s.App.WatchPR(ws, id, dir, pr, 0, true); err != nil {
			t.Fatal(err)
		}
	}
	alive := func(ws, id string) bool {
		w, err := s.App.UpdatePRWatch(ws, id, nil, 0, nil)
		return err == nil && w.Enabled
	}

	// An old host does not say whether a missing workspace was unreadable, so
	// nothing is pruned from its snapshot.
	watch("ws-old-host", "host")
	s.keepPRWatchesSnapshot(&mesh.Snapshot{})
	time.Sleep(30 * time.Millisecond)
	if !alive("ws-old-host", "host") {
		t.Fatal("a watch was pruned from an old host snapshot without failure fields")
	}

	// A new host whose task list failed for ws-a keeps its host-session
	// watch; listed ws-b has no such task and the deleted ws-gone is absent.
	watch("ws-a", "host-a")
	watch("ws-b", "host-b")
	watch("ws-gone", "host-gone")
	snap := &mesh.Snapshot{
		Workspaces:      []workspace.Workspace{{ID: "ws-a"}, {ID: "ws-b"}},
		Tasks:           map[string][]tasks.Task{"ws-b": nil},
		UnreadableTasks: []string{"ws-a"},
	}
	s.keepPRWatchesSnapshot(snap)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !alive("ws-b", "host-b") && !alive("ws-gone", "host-gone") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !alive("ws-a", "host-a") {
		t.Fatal("watch of a workspace with unreadable tasks was pruned")
	}
	if alive("ws-b", "host-b") {
		t.Fatal("watch of a listed workspace whose task is gone stayed")
	}
	if alive("ws-gone", "host-gone") {
		t.Fatal("watch of a deleted workspace stayed")
	}
}

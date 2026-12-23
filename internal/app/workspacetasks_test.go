package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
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

func TestFreshBotProject(t *testing.T) {
	a := invApp(t)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.ScratchDir = parent
	b := bots.Def{ID: "maker", Name: "测试", Source: bots.SourceSelf, Home: a.Identity.ID, Hands: bots.Hands{Workspaces: "bound", Executors: []string{"index"}}}
	if _, err := a.Bots.Put(b, "test"); err != nil {
		t.Fatal(err)
	}
	req := sidecar.TaskRequest{ID: "first", Bot: b.ID, Origin: "daily", Title: "../项目/测试", Prompt: "test", Executor: "index", Worktree: "scratch-test", Permission: "ask"}
	if !a.freshBotProject(dailyBrain, req, "index") || a.freshBotProject("other", req, "index") || a.freshBotProject(dailyBrain, req, "other") {
		t.Fatal("unexpected dispatch scope")
	}
	for _, change := range []func(*sidecar.TaskRequest){
		func(r *sidecar.TaskRequest) { r.Device = "remote" },
		func(r *sidecar.TaskRequest) { r.ID = "from.remote" },
		func(r *sidecar.TaskRequest) { r.Bot = "org:maker" },
		func(r *sidecar.TaskRequest) { r.WorkspaceID = "bound" },
		func(r *sidecar.TaskRequest) { r.ReviewCard = "card" },
		func(r *sidecar.TaskRequest) { r.ReuseOf = "parent" },
		func(r *sidecar.TaskRequest) { r.Base = baseRemoteDefault },
		func(r *sidecar.TaskRequest) { r.Origin = "schedule" },
	} {
		r := req
		change(&r)
		if a.freshBotProject(dailyBrain, r, "index") {
			t.Errorf("unexpected auto dispatch %+v", r)
		}
	}
	// This fixture has no model. The workspace and its grant must survive
	// failure to start the executor so that a retry uses the same directory.
	for _, id := range []string{"first", "first", "second"} {
		req.ID = id
		_, startErr := a.startTask(t.Context(), dailyBrain, req)
		g, ok := a.grantFor(dailyBrain, TaskSessionID(dailyBrain, id))
		if !ok || !g.Dedicated || g.Bot != b.ID || g.Permission != "ask" || g.Worktree != "" || g.WorktreeInfo != nil {
			t.Fatalf("grant %+v, start %v", g, startErr)
		}
		w, err := a.Workspaces.Find(g.Workspace)
		if err != nil || filepath.Dir(w.Dir) != parent {
			t.Fatalf("workspace %+v %v", w, err)
		}
	}
	dirs, err := os.ReadDir(parent)
	if err != nil || len(dirs) != 2 {
		t.Fatalf("wanted two distinct projects, got %v %v", dirs, err)
	}
	snap, err := a.BuildSnapshot("")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		g, _ := a.grantFor(dailyBrain, TaskSessionID(dailyBrain, id))
		list := snap.Tasks[g.Workspace]
		if len(list) != 1 || list[0].BotID != b.ID {
			t.Errorf("bad snapshot: %+v", list)
		}
	}
	req.ID, req.ReuseOf, req.Permission = "child", "first", ""
	_, _ = a.startTask(t.Context(), dailyBrain, req)
	first, _ := a.grantFor(dailyBrain, TaskSessionID(dailyBrain, "first"))
	child, ok := a.grantFor(dailyBrain, TaskSessionID(dailyBrain, "child"))
	if !ok || !child.Dedicated || child.Workspace != first.Workspace || child.Worktree != "" || child.Permission != "ask" {
		t.Fatalf("child left project or widened access: %+v", child)
	}
	req.ReuseOf = ""
	b.Hands.Workspaces = "ask"
	if _, err := a.Bots.Put(b, "test"); err != nil {
		t.Fatal(err)
	}
	if a.freshBotProject(dailyBrain, req, "index") {
		t.Fatal("ignored explicit ask")
	}
}

func TestBotSnapshotUsesOnlyMatchingGrants(t *testing.T) {
	a := invApp(t)
	first, err := a.Workspaces.Create("one", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.Workspaces.Create("two", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := TaskGrant{Plugin: dailyBrain, Session: TaskSessionID(dailyBrain, "a"), Workspace: first.ID, Bot: "maker"}
	if err := a.addGrant(g); err != nil {
		t.Fatal(err)
	}
	meta := tasks.Task{ID: g.Session, Title: "same title", Source: dailyBrain, BotID: "wrong"}
	if err := a.Tasks.Put(second.ID, meta); err != nil {
		t.Fatal(err)
	}
	meta.Source = "other"
	if err := a.Tasks.Put(first.ID, meta); err != nil {
		t.Fatal(err)
	}
	snap, err := a.BuildSnapshot("")
	if err != nil {
		t.Fatal(err)
	}
	for _, ws := range []string{first.ID, second.ID} {
		if list := snap.Tasks[ws]; len(list) != 1 || list[0].BotID != "" {
			t.Fatalf("unrelated task linked to bot: %+v", list)
		}
	}
}

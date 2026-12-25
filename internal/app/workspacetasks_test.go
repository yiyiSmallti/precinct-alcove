package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func TestIsolatedBotProject(t *testing.T) {
	a := invApp(t)
	a.cfg.ConfirmTask = func(context.Context, string, sidecar.TaskRequest) (string, bool) {
		t.Fatal("unexpected workspace picker")
		return "", false
	}
	a.cfg.ScratchDir = t.TempDir()
	b, err := a.Bots.Put(bots.Def{ID: "writer", Name: "测试", Source: bots.SourceSelf, Hands: bots.Hands{Workspaces: bots.WorkspaceIsolated, Executors: []string{"index", "other"}}}, "test")
	if err != nil {
		t.Fatal(err)
	}
	profile, ok := a.BotProfile(b.ID)
	if !ok || !profile.Isolated || !slices.Equal(profile.Executors, []string{"index"}) {
		t.Fatal("incorrect active executors", profile)
	}
	memory := a.botMemoryPolicy(t.Context(), Settings{Bots: BotsSettings{Memory: BotMemoryShared}}, b.Dir, true)
	if err := a.sealIsolatedBot(&memory, "index"); err != nil || memory.Shared || !slices.Contains(memory.Sealed, a.cfg.ScratchDir) {
		t.Fatal("unsealed coordinator", memory, err)
	}
	req := sidecar.TaskRequest{ID: "one", Bot: b.ID, Origin: "daily", Title: "同名项目", Prompt: "test", ReviewCard: "review", Worktree: "same"}
	for _, change := range []func(*sidecar.TaskRequest){
		func(r *sidecar.TaskRequest) { r.WorkspaceID = "shared" },
		func(r *sidecar.TaskRequest) { r.CardID = "bound" },
		func(r *sidecar.TaskRequest) { r.Device = "remote" },
		func(r *sidecar.TaskRequest) { r.Executor = "other" },
	} {
		r := req
		change(&r)
		if got, err := a.startTask(t.Context(), dailyBrain, r); err == nil && (got.Accepted || got.Reason == "") {
			t.Fatalf("unsafe route %+v", got)
		}
	}
	if a.Sandboxes.Kind() == "none" {
		if _, err := a.startTask(t.Context(), dailyBrain, req); err == nil {
			t.Fatal("missing sandbox accepted")
		}
		return
	}
	project := func() string {
		t.Helper()
		// No model is configured. The failed launch must leave the original
		// grant in place so a retry cannot switch to a shared project.
		if _, err := a.startTask(t.Context(), dailyBrain, req); err == nil {
			t.Fatal("missing model succeeded")
		}
		g, ok := a.grantFor(dailyBrain, TaskSessionID(dailyBrain, req.ID))
		if !ok || !g.Isolated || !g.Dedicated || g.Worktree != "" || g.Bot != b.ID || g.Runtime != "index" || g.ReviewCard != "review" {
			t.Fatalf("bad grant %+v", g)
		}
		w, err := a.Workspaces.Find(g.Workspace)
		if err != nil || w.Isolation == nil || w.Isolation.Bot != b.ID || w.Isolation.Session != g.Session {
			t.Fatalf("missing isolation %+v %v", w, err)
		}
		return w.ID
	}
	first := project()
	if project() != first {
		t.Fatal("retry switched projects")
	}
	req.ID, req.ReuseOf, req.LayerFrom = "two", "one", "one"
	second := project()
	if first == second {
		t.Fatal("reused another project's folder")
	}
	if err := a.Workspaces.Move(first, t.TempDir()); err == nil {
		t.Fatal("relocated isolated workspace")
	}
	if _, err := a.OpenSessionRuntime(t.Context(), first, TaskSessionID(dailyBrain, "two"), "index"); err == nil || !strings.Contains(err.Error(), "原任务") {
		t.Fatalf("unrelated session: %v", err)
	}
	w, _ := a.Workspaces.Find(first)
	skill := filepath.Join(b.Dir, "skills", "task-isolation")
	if err := os.MkdirAll(skill, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(b.Dir, "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	policy, err := a.taskIsolation(w)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(a.Layout.Root)
	if err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(a.Layout.Root, "bot-skills", b.ID, "task-isolation", "SKILL.md")
	other := filepath.Join(a.Layout.Root, "bot-skills", "other", "task-isolation", "SKILL.md")
	prompt := a.isolatedWorkerPrompt("read "+mirror+" then "+other, *policy)
	if strings.Contains(prompt, mirror) || !strings.Contains(prompt, filepath.Join(root, "bots", b.ID, "skills", "task-isolation", "SKILL.md")) || !strings.Contains(prompt, filepath.Join(root, "bots", b.ID, "scripts")) || !strings.Contains(prompt, other) || len(policy.Reads) != 2 {
		t.Fatalf("wrong resource paths %q %v", prompt, policy.Reads)
	}
	if err := os.Remove(filepath.Join(b.Dir, "scripts")); err != nil {
		t.Fatal(err)
	}
	a.removeIsolatedState(w)
	if _, err := os.Stat(policy.TaskHome); !os.IsNotExist(err) || w.Missing() {
		t.Fatal("state cleanup must preserve the project")
	}
	if err = os.Symlink(w.Dir, filepath.Join(b.Dir, "scripts")); err == nil {
		if _, err := a.taskIsolation(w); err == nil {
			t.Fatal("followed scripts symlink")
		}
	}
	req.ID = "three"
	a.cfg.ScratchDir = filepath.Join(b.Dir, "bot.json")
	if _, err := a.startTask(t.Context(), dailyBrain, req); err == nil {
		t.Fatal("did not stop after create failure")
	}
	if _, ok := a.grantFor(dailyBrain, TaskSessionID(dailyBrain, req.ID)); ok {
		t.Fatal("granted fallback")
	}
	b.Hands.Workspaces = "bound"
	if _, err := a.Bots.Put(b.Def, ""); err != nil {
		t.Fatal(err)
	}
	if res, err := a.startTask(t.Context(), dailyBrain, req); err == nil && (res.Accepted || res.Reason == "") {
		t.Fatal("isolated workspace lent to non-isolated task")
	}
}

func TestWorkerSoulIsSeparate(t *testing.T) {
	a := invApp(t)
	worker := withTask(t.Context(), &tasks.Task{Source: dailyBrain})
	for name, c := range map[string]context.Context{"ordinary": t.Context(), "worker": worker} {
		for _, isolated := range []bool{false, true} {
			env, hash, done, err := a.runtimeSoul(c, false, isolated)
			if err != nil || hash != "" || !slices.Equal(env, []string{SoulFileEnv + "="}) {
				t.Fatalf("%s isolated=%v: %v %q %v", name, isolated, env, hash, err)
			}
			done()
		}
	}
	for _, c := range []context.Context{withStewardSoul(t.Context()), withStewardSoul(worker)} {
		env, _, done, err := a.runtimeSoul(c, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if path := envValue(env, SoulFileEnv); path == "" {
			t.Fatal("lost the steward's persona")
		}
		done()
	}
	for _, c := range []context.Context{t.Context(), worker} {
		env, _, done, err := a.runtimeSoul(c, true, false)
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		if path := envValue(env, SoulFileEnv); path == "" {
			t.Fatal("lost the org persona")
		}
	}
}

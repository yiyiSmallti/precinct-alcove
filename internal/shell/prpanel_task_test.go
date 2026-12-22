package shell

// The task page's 拉取请求: a task (Index's own, not a terminal session) shows
// the pull request it pushes to or opens. Failure modes, written before the
// code:
//   - the panel is only built for terminal sessions the resident host runs,
//     so a task's push or gh pr create leaves its page without it;
//   - gh pr create's link is not read from the call's output, so the task is
//     not linked to the pull request it opened;
//   - a push from a checkout the command cd'd into is looked up in the
//     workspace's folder instead;
//   - a task without a pull request takes the panel's room anyway.
//
// The forge is a stand-in (app.LookupPR): no network, no git.

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// standInForge answers the panel's reads for one folder: no pull request
// until opened is set, then the one its openedat URL names.
type standInForge struct {
	mu     sync.Mutex
	for_   string
	asked  []string
	opened bool
	check  string // the head's CI, pending until set
	review string // the forge's review verdict
}

func (f *standInForge) lookup(ctx context.Context, dir, known string, o forge.Options) (*forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, dir)
	if known == "" && (!f.opened || dir != f.for_) {
		return nil, nil
	}
	check := f.check
	if check == "" {
		check = "pending"
	}
	return &forge.PR{Forge: "gitea", URL: "https://gitea.test/acme/app/pulls/7", Number: 7,
		Title: "给问候加上名字", State: "open", Branch: "feat/greet", Base: "main", Review: f.review,
		Checks: []forge.Check{{Name: "ci / test", State: check}}}, nil
}

func (f *standInForge) dirs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

func (f *standInForge) set(check, review string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.check, f.review = check, review
}

func (f *standInForge) setOpened() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = true
}

// taskPage is a workspace of the given folder whose tasks are read, focused
// and ready to show one's page.
func taskPage(t *testing.T, s *Shell, dir string) *wsView {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w1", Name: "项目", Dir: dir, Profile: "ws-w1"})
	v := s.view("w1")
	v.runtimeID = "rt1"
	s.byRuntime["rt1"] = "w1"
	s.focus("w1")
	return v
}

func openPage(s *Shell, v *wsView, ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if v.tasks[id] == nil {
			v.tasks[id] = s.addTask(v, tasks.Task{ID: id, Title: "改问候"})
		}
	}
	s.page, v.current = pageWS+v.ws.ID, ids[len(ids)-1]
}

// TestTaskShowsThePullRequestItOpened: a task whose command printed gh pr
// create's link shows that pull request beside its conversation, with the
// state the forge reports, and keeps the link.
func TestTaskShowsThePullRequestItOpened(t *testing.T) {
	f := &standInForge{for_: t.TempDir()}
	old := app.LookupPR
	app.LookupPR = f.lookup
	t.Cleanup(func() { app.LookupPR = old })

	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, f.for_)

	r := &ev{sid: "chat-pr"}
	r.status(s, "running")
	r.user(s, "把问候加上名字，推上去开个 PR")
	openPage(s, v, "chat-pr")
	tt.Frame()
	if err := tt.Click("显示任务概览"); err != nil {
		t.Fatalf("cannot open task overview: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("拉取请求") {
		t.Fatalf("a panel without a pull request; texts: %v", tt.Texts())
	}

	f.setOpened()
	r.tool(s, "c1", "bash", `{"command":"gh pr create --fill --base main"}`,
		"Creating pull request for feat/greet into main in acme/app\n\nhttps://gitea.test/acme/app/pulls/7\n", true)

	until(t, tt, s, func() bool {
		tk := v.tasks["chat-pr"]
		return tk != nil && tk.pr.pr != nil && !tk.pr.busy
	})
	tt.Frame()
	// The overview names the request by its title, how its
	// checks stand, where it goes, and the way out; the number is the
	// forge's, not the page's.
	for _, want := range []string{"拉取请求", "给问候加上名字", "1 项检查中", "feat/greet → main", "在浏览器里打开"} {
		if !tt.HasText(want) {
			t.Errorf("%q is not on the page; panel error %q; texts: %v", want, v.tasks["chat-pr"].pr.err, tt.Texts())
		}
	}
	// The state pill opens the checks under it.
	if err := tt.Click("拉取请求的检查"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("ci / test") {
		t.Errorf("the checks do not open; texts: %v", tt.Texts())
	}
	if u, n := s.App.SessionPRLink(v.ws.ID, "chat-pr"); n != 7 || u != "https://gitea.test/acme/app/pulls/7" {
		t.Fatalf("the task is linked to %q #%d", u, n)
	}
	if got := f.dirs(); len(got) == 0 || got[len(got)-1] != f.for_ {
		t.Fatalf("the panel read %v, want the task's folder %q", got, f.for_)
	}

	// CI passes but a reviewer asks for changes: the one word says what is
	// left to do, not that the checks passed.
	f.set("success", "changes_requested")
	if err := tt.Click("刷新拉取请求"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-pr"]
		return !tk.pr.busy && tk.pr.pr != nil && tk.pr.pr.Review == "changes_requested"
	})
	tt.Frame()
	if !tt.HasText("要求修改") || tt.HasText("检查通过") {
		t.Fatalf("a review asking for changes reads as passed checks; texts: %v", tt.Texts())
	}
}

// TestTaskLooksUpTheFolderItPushedFrom: a task with its own worktree reads
// there, and a command that cd's into another checkout has the panel read
// that checkout's pull request instead.
func TestTaskLooksUpTheFolderItPushedFrom(t *testing.T) {
	wt, elsewhere := t.TempDir(), t.TempDir()
	f := &standInForge{for_: wt, opened: true}
	old := app.LookupPR
	app.LookupPR = f.lookup
	t.Cleanup(func() { app.LookupPR = old })

	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	if err := s.App.Tasks.Put(v.ws.ID, tasks.Task{ID: "chat-wt", Title: "在独立副本里改",
		Worktree: &worktree.Info{Name: "wt", Path: wt, Branch: "feat/greet", Base: "main"}}); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.mu.Unlock()

	r := &ev{sid: "chat-wt"}
	r.status(s, "running")
	r.user(s, "在独立副本里改问候")
	openPage(s, v, "chat-wt")
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-wt"]
		return tk != nil && tk.meta.Worktree != nil && tk.pr.pr != nil && !tk.pr.busy
	})
	tt.Frame()
	if got := f.dirs(); len(got) == 0 || got[len(got)-1] != wt {
		t.Fatalf("the panel read %v, want the worktree %q", got, wt)
	}

	// The command moves to another checkout before pushing: the panel reads
	// that checkout's pull request, not the worktree's.
	args, _ := json.Marshal(map[string]string{"command": fmt.Sprintf("cd %s && git push -u origin feat/greet", elsewhere)})
	r.tool(s, "c1", "bash", string(args), "To gitea.test:acme/app.git\n * [new branch] feat/greet -> feat/greet", true)
	until(t, tt, s, func() bool { return v.tasks["chat-wt"].pr.dir == elsewhere })
	if got := f.dirs(); got[len(got)-1] != elsewhere {
		t.Fatalf("the panel read %v, want the checkout the command cd'd into, %q", got, elsewhere)
	}
}

// TestTaskShowsNoPullRequestItDidNotMake: a workspace itself on a branch
// with a pull request does not put that pull request on each of its tasks;
// only a task that pushed, opened one, or runs in a worktree of its own has
// one, and git stash push is not a push.
func TestTaskShowsNoPullRequestItDidNotMake(t *testing.T) {
	dir := t.TempDir()
	f := &standInForge{for_: dir, opened: true}
	old := app.LookupPR
	app.LookupPR = f.lookup
	t.Cleanup(func() { app.LookupPR = old })

	s, tt := newShell(t)
	tt.SetSize(1560, 860)
	v := taskPage(t, s, dir)
	r := &ev{sid: "chat-mine"}
	r.status(s, "running")
	r.user(s, "改问候")
	openPage(s, v, "chat-mine")
	tt.Frame()
	if tt.HasText("拉取请求") {
		t.Fatalf("a panel for the workspace's own branch; texts: %v", tt.Texts())
	}

	// git stash push keeps work aside; it sends no branch.
	r.tool(s, "c1", "bash", `{"command":"git stash push -m wip"}`, "Saved working directory and index state", true)
	tt.Frame()
	if tt.HasText("拉取请求") {
		t.Fatalf("git stash push read a pull request; texts: %v", tt.Texts())
	}
	if got := f.dirs(); len(got) != 0 {
		t.Fatalf("the panel read %v before the task pushed", got)
	}

	// Its own push: now the folder's pull request is the task's to show.
	r.tool(s, "c2", "bash", `{"command":"git push -u origin feat/greet"}`, "To gitea.test:acme/app.git\n * [new branch] feat/greet -> feat/greet", true)
	until(t, tt, s, func() bool {
		tk := v.tasks["chat-mine"]
		return tk != nil && tk.pr.pr != nil && !tk.pr.busy
	})
	tt.Frame()
	if !tt.HasText("拉取请求") || !tt.HasText("给问候加上名字") {
		t.Fatalf("the panel did not show the pull request it pushed; texts: %v", tt.Texts())
	}
	if got := f.dirs(); len(got) == 0 || got[len(got)-1] != dir {
		t.Fatalf("the panel read %v, want the task's folder %q", got, dir)
	}
}

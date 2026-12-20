package shell

import (
	"context"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func stackTask(v *wsView, id, branch, on string, at int) *taskView {
	wt := &worktree.Info{Branch: branch}
	if on != "" {
		wt.Stack = &worktree.Stack{Task: on, Branch: v.tasks[on].meta.Worktree.Branch}
	}
	tk := &taskView{meta: tasks.Task{ID: id, Title: id, Worktree: wt, CreatedAt: time.Unix(int64(at), 0)}}
	v.tasks[id] = tk
	return tk
}

func TestTaskStack(t *testing.T) {
	v := &wsView{tasks: map[string]*taskView{}}
	a := stackTask(v, "a", "feat/a", "", 1)
	b := stackTask(v, "b", "feat/b", "a", 2)
	c := stackTask(v, "c", "feat/c", "b", 3)
	lone := stackTask(v, "lone", "feat/lone", "", 4)
	ids := func(l []*taskView) (out []string) {
		for _, t := range l {
			out = append(out, t.meta.ID)
		}
		return
	}
	for _, tk := range []*taskView{a, b, c} {
		if got := ids(taskStack(v, tk)); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
			t.Fatal(tk.meta.ID, got)
		}
	}
	if taskStack(v, lone) != nil {
		t.Fatal("a task alone is no stack")
	}

	// The request of b goes to a's branch while a's is open or not made.
	if got := stackBase(v, b); got != "feat/a" {
		t.Fatal(got)
	}
	if got := stackBase(v, a); got != "" {
		t.Fatal(got)
	}
	if _, ok := restackTarget(v, b); ok {
		t.Fatal("a is not merged")
	}
	a.pr.pr = &forge.PR{State: "open", Base: "main"}
	if got := stackBase(v, b); got != "feat/a" {
		t.Fatal(got)
	}
	// Once a is merged, b goes back to where a went.
	a.pr.pr.State = "merged"
	if got := stackBase(v, b); got != "" {
		t.Fatal(got)
	}
	if base, ok := restackTarget(v, b); !ok || base != "main" {
		t.Fatal(base, ok)
	}
	// With a gone, b goes back to the default branch.
	delete(v.tasks, "a")
	if under, gone := stackUnder(v, b); under != nil || !gone {
		t.Fatal(under, gone)
	}
	if base, ok := restackTarget(v, b); !ok || base != "" {
		t.Fatal(base, ok)
	}
	if got := ids(taskStack(v, c)); len(got) != 2 || got[0] != "b" {
		t.Fatal(got)
	}

	// A loop stops.
	v.tasks["a"] = a
	a.meta.Worktree.Stack = &worktree.Stack{Task: "c", Branch: "feat/c"}
	if got := taskStack(v, b); len(got) != 3 {
		t.Fatal(ids(got))
	}
}

func TestStackable(t *testing.T) {
	v := &wsView{tasks: map[string]*taskView{}}
	stackTask(v, "old", "feat/old", "", 1)
	stackTask(v, "new", "feat/new", "", 2)
	v.tasks["plain"] = &taskView{meta: tasks.Task{ID: "plain"}}
	handed := stackTask(v, "handed", "feat/h", "", 3)
	handed.meta.HandedTo = "x"
	got := stackable(v)
	if len(got) != 2 || got[0].meta.ID != "new" || got[1].meta.ID != "old" {
		t.Fatal(got)
	}
}

// TestStackOnTaskPage: a stacked task's overview shows the stack with each
// layer's pull request, and once the one under it is merged offers to go
// back to the branch that one went to.
func TestStackOnTaskPage(t *testing.T) {
	lowerDir, upperDir := t.TempDir(), t.TempDir()
	old := app.LookupPR
	app.LookupPR = func(ctx context.Context, dir, known string, o forge.Options) (*forge.PR, error) {
		switch dir {
		case lowerDir:
			return &forge.PR{Forge: "gitea", URL: "https://gitea.test/a/b/pulls/3", Number: 3, Title: "下层", State: "merged", Branch: "feat/lower", Base: "main"}, nil
		case upperDir:
			return &forge.PR{Forge: "gitea", URL: "https://gitea.test/a/b/pulls/4", Number: 4, Title: "上层", State: "open", Branch: "feat/upper", Base: "feat/lower"}, nil
		}
		return nil, nil
	}
	t.Cleanup(func() { app.LookupPR = old })

	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	for _, m := range []tasks.Task{
		{ID: "lower", Title: "打地基", Worktree: &worktree.Info{Name: "lower", Path: lowerDir, Branch: "feat/lower"}},
		{ID: "upper", Title: "盖二楼", Worktree: &worktree.Info{Name: "upper", Path: upperDir, Branch: "feat/upper", Stack: &worktree.Stack{Task: "lower", Branch: "feat/lower"}}},
	} {
		if err := s.App.Tasks.Put(v.ws.ID, m); err != nil {
			s.mu.Unlock()
			t.Fatal(err)
		}
	}
	s.mu.Unlock()
	openPage(s, v, "lower", "upper")
	s.mu.Lock()
	for _, m := range []string{"lower", "upper"} {
		tk := v.tasks[m]
		tk.meta, _ = s.App.Tasks.Get(v.ws.ID, m)
	}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("显示任务概览"); err != nil {
		t.Fatalf("cannot open task overview: %v; texts: %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		lo, up := v.tasks["lower"], v.tasks["upper"]
		return lo.pr.pr != nil && up.pr.pr != nil && !lo.pr.busy && !up.pr.busy
	})
	tt.Frame()
	// Titles are not checked: the page's runtime may rename the tasks.
	for _, want := range []string{"堆叠", "feat/upper", "#4", "feat/lower", "#3", "下层 PR #3 已合并到 main。", "目标分支改成 main 并合并"} {
		if !tt.HasText(want) {
			t.Errorf("%q is not on the page; texts: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("目标分支改成 main 并合并"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("先把 PR #4 的目标分支改成 main，再把远端的 main 合并进这个任务的分支（合并提交，不变基、不强推）。合并后推送到 PR 的分支。") {
		t.Fatalf("no confirmation; texts: %v", tt.Texts())
	}
}

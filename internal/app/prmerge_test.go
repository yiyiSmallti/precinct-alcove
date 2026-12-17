package app

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

const mergeLink = "https://bitbucket.org/team/app/pull-requests/8"

type mergeBench struct {
	t      *testing.T
	a      *App
	now    time.Time
	pr     forge.PR
	fails  error // of reading
	refuse error // of merging
	merges int
	dir    string
	q      forge.Request
}

// restart is the same data read by an Alcove that has just started.
func (b *mergeBench) restart() {
	data := b.a.cfg.DataDir
	b.a = &App{cfg: Config{DataDir: data, Secrets: b.a.cfg.Secrets, Clock: func() time.Time { return b.now }}, Tasks: &tasks.Store{Path: filepath.Join(data, "tasks.json")}}
}

func newMergeBench(t *testing.T) *mergeBench {
	b := &mergeBench{t: t, now: time.Now(), dir: t.TempDir()}
	b.a = &App{cfg: Config{DataDir: t.TempDir(), Secrets: &credentials.MemorySecrets{}}}
	b.restart()
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", "git@bitbucket.org:team/app.git"}} {
		if err := exec.Command("git", append([]string{"-C", b.dir}, args...)...).Run(); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.a.Tasks.Put("ws", tasks.Task{ID: "task"}); err != nil {
		t.Fatal(err)
	}
	b.pr = forge.PR{Forge: "bitbucket", URL: mergeLink, Number: 8, State: "open", Head: "abc", Base: "main", Branch: "b", Checks: []forge.Check{{Name: "unit", State: "pending"}}}
	oldLookup, oldMerge := LookupPR, runPRMerge
	t.Cleanup(func() { LookupPR, runPRMerge = oldLookup, oldMerge })
	LookupPR = func(_ context.Context, _, known string, _ forge.Options) (*forge.PR, error) {
		if known != mergeLink {
			t.Error("read", known)
		}
		p := b.pr
		return &p, b.fails
	}
	runPRMerge = func(_ *App, _ context.Context, m PRMerge, p *forge.PR) error {
		if b.merges++; p.Head != "abc" || m.Method != "squash" {
			t.Error("merged", p.Head, m.Method)
		}
		if b.refuse == nil {
			b.pr.State = "merged"
		}
		return b.refuse
	}
	repo, err := b.a.PRRepository(t.Context(), b.dir)
	if err != nil {
		t.Fatal(err)
	}
	p := b.pr
	b.q = forge.Request{Repo: repo, PR: &p, Action: "auto", Method: "squash"}
	return b
}

func (b *mergeBench) set(approval bool) error {
	return b.a.SetPRMerge(b.t.Context(), "ws", "task", b.dir, 2, approval, b.q)
}

func (b *mergeBench) arm(approval bool) {
	b.t.Helper()
	if err := b.a.SavePRAccess(b.t.Context(), b.dir, b.q.Repo.Web, forge.Access{Provider: "bitbucket", Token: "fixture"}); err != nil {
		b.t.Fatal(err)
	}
	if err := b.set(approval); err != nil {
		b.t.Fatal(err)
	}
}

func (b *mergeBench) poll() { b.a.pollPRMerges(b.t.Context()) }

func (b *mergeBench) armed() (string, bool) {
	p, err := b.a.SessionPullRequest(b.t.Context(), "ws", b.dir, mergeLink)
	if err != nil {
		b.t.Fatal(err)
	}
	return p.AutoWait, p.Auto
}

func (b *mergeBench) told() string {
	w, err := b.a.UpdatePRWatch("ws", "task", nil, 0, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	var out []string
	for _, n := range w.Notices {
		out = append(out, n.Text)
	}
	return strings.Join(out, "|")
}

// It waits for the checks and the approval, outlives a restart, and merges
// once.
func TestPRMergeWhenReady(t *testing.T) {
	b := newMergeBench(t)
	if b.poll(); b.merges != 0 {
		t.Fatal("merged without being asked")
	}
	if err := b.set(true); err == nil {
		t.Fatal("took a request it has no token for")
	}
	b.arm(true)
	b.poll()
	if why, on := b.armed(); !on || why != "还没有人批准" || b.merges != 0 {
		t.Fatal(why, on, b.merges)
	}
	b.restart()
	b.pr.Review = "approved"
	b.poll()
	if why, on := b.armed(); !on || why != "检查还在进行" {
		t.Fatal(why, on)
	}
	b.pr.Checks[0].State, b.fails = "success", errors.New("offline")
	if b.poll(); b.merges != 0 {
		t.Fatal("merged what it could not read")
	}
	b.fails = nil
	b.poll()
	if b.poll(); b.merges != 1 || !strings.Contains(b.told(), "PR #8 · 已由 Alcove 自动合并") {
		t.Fatal(b.merges, b.told())
	}
	if list, err := b.a.prMerges(); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestPRMergeEnds(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*mergeBench)
		told   string
	}{
		"new commit": {func(b *mergeBench) { b.pr.Head = "def" }, "有了新提交"},
		"new target": {func(b *mergeBench) { b.pr.Base = "release" }, "目标分支变了"},
		"closed":     {func(b *mergeBench) { b.pr.State = "closed" }, "请求已关闭"},
		"merged":     {func(b *mergeBench) { b.pr.State = "merged" }, ""},
		"cancelled": {func(b *mergeBench) {
			b.q.Action = "cancelAuto"
			if err := b.set(false); err != nil {
				b.t.Fatal(err)
			}
			if b.set(false) == nil {
				b.t.Fatal("cancelled twice")
			}
		}, ""},
		"session deleted": {func(b *mergeBench) {
			if err := b.a.Tasks.Remove("ws", "task"); err != nil {
				b.t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMergeBench(t)
			b.arm(false)
			b.pr.Checks = []forge.Check{{State: "success"}}
			tc.change(b)
			b.poll()
			b.pr.Head, b.pr.Base, b.pr.State = "abc", "main", "open" // back as it was: still over
			b.poll()
			list, err := b.a.prMerges()
			if told := b.told(); b.merges != 0 || err != nil || len(list) != 0 || !strings.Contains(told, tc.told) || tc.told == "" && told != "" {
				t.Fatal(b.merges, list, told, err)
			}
		})
	}
	// Changed between the page and the click.
	b := newMergeBench(t)
	b.arm(false)
	b.pr.Head = "def"
	if b.set(false) == nil {
		t.Fatal("took a commit the user did not see")
	}
}

func TestPRMergeRefusedAndQuiet(t *testing.T) {
	b := newMergeBench(t)
	b.arm(false)
	b.pr.Checks = nil
	if b.poll(); b.merges != 0 {
		t.Fatal("did not wait for checks to show")
	}
	b.now = b.now.Add(prMergeQuiet)
	b.refuse = errors.New("needs 2 approvals")
	b.poll()
	if why, on := b.armed(); b.merges != 1 || !on || !strings.Contains(why, "needs 2 approvals") {
		t.Fatal(b.merges, why, on)
	}
	b.restart()
	if b.poll(); b.merges != 1 {
		t.Fatal("asked again at once")
	}
	b.now, b.refuse = b.now.Add(prMergeAgain), nil
	if b.poll(); b.merges != 2 {
		t.Fatal("did not ask again")
	}
}

// A poll that had read the request before the user cancelled does not merge.
func TestPRMergeCancelledMeanwhile(t *testing.T) {
	b := newMergeBench(t)
	b.arm(false)
	list, _ := b.a.prMerges()
	b.q.Action = "cancelAuto"
	if err := b.set(false); err != nil {
		t.Fatal(err)
	}
	p := b.pr
	b.a.mergePR(t.Context(), list[mergeLink], &p)
	b.a.prMergeWaits(t.Context(), list[mergeLink], "x")
	if left, _ := b.a.prMerges(); b.merges != 0 || len(left) != 0 {
		t.Fatal(b.merges, left)
	}
}

func TestPRMergeHostSessions(t *testing.T) {
	b := newMergeBench(t)
	if err := b.a.Tasks.Remove("ws", "task"); err != nil {
		t.Fatal(err)
	}
	b.arm(false)
	b.a.KeepPRWatchesUnreadable(nil, map[string]bool{"ws": true})
	b.a.KeepPRWatches(map[string]bool{"ws\x00task": true})
	if list, _ := b.a.prMerges(); len(list) != 1 {
		t.Fatal("dropped a session that is there")
	}
	b.a.KeepPRWatches(nil)
	if list, _ := b.a.prMerges(); len(list) != 0 {
		t.Fatal(list)
	}
}

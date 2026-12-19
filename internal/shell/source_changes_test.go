package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/gitops"
)

// mergeConflict opens the source panel on a repository stopped in a merge.
func mergeConflict(t *testing.T, s *Shell, tt *ui.Tester) (*wsView, string) {
	t.Helper()
	dir, run := gitTestRepo(t)
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("switch", "-c", "theirs")
	write("theirs\n")
	run("commit", "-am", "theirs")
	run("switch", "main")
	write("ours\n")
	run("commit", "-am", "ours")
	// A name of its own: without one, a computer with no git identity refuses
	// the merge before it conflicts.
	out, err := exec.Command("git", "-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "merge", "theirs").CombinedOutput()
	if err == nil {
		t.Fatal("the merge did not conflict")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD")); err != nil {
		t.Fatalf("the merge did not start: %s", out)
	}
	v := openWorkspace(s, "rt-source")
	s.mu.Lock()
	v.ws.Dir = dir
	s.openKind(v, nil, tabSource)
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		st := s.sideOf(v)
		return st != nil && st.source != nil && st.source.repo != nil && st.source.busy == ""
	})
	tt.Frame()
	return v, dir
}

// Aborting a merge throws away what was resolved: the panel says so first,
// and 取消 leaves the merge where it was.
func TestSourceAbortAsks(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v, dir := mergeConflict(t, s, tt)
	merging := func() bool {
		_, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD"))
		return err == nil
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v; texts: %v", err, tt.Texts())
		}
		tt.Frame()
	}
	click("中止")
	if !tt.HasText("已解决的冲突和合并期间的修改都会丢失") {
		t.Fatalf("did not say what is lost; texts: %v", tt.Texts())
	}
	click("取消")
	if !merging() {
		t.Fatal("cancelling aborted the merge")
	}
	click("中止")
	click("确认中止")
	until(t, tt, s, func() bool {
		p := s.sideOf(v).source
		return p.busy == "" && p.repo != nil && p.repo.Operation == ""
	})
	if merging() {
		t.Fatal("still merging")
	}
}

// A click that comes while the panel reads the repository waits for the read:
// the last one runs, once, unless what it was about changed meanwhile.
func TestSourceClickDuringRead(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir, run := gitTestRepo(t)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a", "a\n")
	write("b", "b\n")
	v := openWorkspace(s, "rt-source")
	s.mu.Lock()
	v.ws.Dir = dir
	s.openKind(v, nil, tabSource)
	s.mu.Unlock()
	ready := func() {
		t.Helper()
		until(t, tt, s, func() bool {
			st := s.sideOf(v)
			return st != nil && st.source != nil && st.source.repo != nil && st.source.busy == ""
		})
	}
	ready()
	// The lock holds the read's answer back until every click is in.
	during := func(clicks ...gitops.Request) {
		t.Helper()
		s.mu.Lock()
		p := s.sideOf(v).source
		p.failure = ""
		p.refresh(nil)
		for _, q := range clicks {
			p.request(q)
		}
		s.mu.Unlock()
		ready()
	}
	stage := func(name string) gitops.Request {
		return gitops.Request{Action: gitops.Stage, Paths: []string{name}}
	}

	during(stage("a"), stage("b"))
	if got := run("diff", "--cached", "--name-only"); got != "b" {
		t.Fatalf("staged %q, not the last click alone", got)
	}
	run("reset", "-q")
	during()
	if got := run("diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("the click ran a second time: %q", got)
	}

	write("a", "changed under the click\n")
	during(stage("a"))
	s.mu.Lock()
	failure := s.sideOf(v).source.failure
	s.mu.Unlock()
	if got := run("diff", "--cached", "--name-only"); got != "" || failure == "" {
		t.Fatalf("staged %q though the file changed; said %q", got, failure)
	}

	// What asks still asks, after the read.
	during(gitops.Request{Action: gitops.Discard, Paths: []string{"b"}})
	s.mu.Lock()
	pending := s.sideOf(v).source.pending
	s.mu.Unlock()
	if pending == nil || pending.Action != gitops.Discard {
		t.Fatalf("pending %+v", pending)
	}
	if _, err := os.Stat(filepath.Join(dir, "b")); err != nil {
		t.Fatal("discarded without asking:", err)
	}
}

func TestStillFits(t *testing.T) {
	was := gitops.Snapshot{
		Head: "1", Branch: "main", Branches: []string{"main", "topic"},
		Changes: []gitops.Change{{Path: "a", Index: '.', Work: 'M'}},
		Stashes: []gitops.Stash{{Ref: "stash@{0}", OID: "x"}},
	}
	for name, c := range map[string]struct {
		q      gitops.Request
		change func(*gitops.Snapshot)
		want   bool
	}{
		"same":           {gitops.Request{Action: gitops.Commit}, func(*gitops.Snapshot) {}, true},
		"new commit":     {gitops.Request{Action: gitops.Amend}, func(n *gitops.Snapshot) { n.Head = "2" }, false},
		"other branch":   {gitops.Request{Action: gitops.Push}, func(n *gitops.Snapshot) { n.Branch = "topic" }, false},
		"other file":     {gitops.Request{Action: gitops.Stage, Paths: []string{"a"}}, func(n *gitops.Snapshot) { n.Changes = append(n.Changes[:1:1], gitops.Change{Path: "b"}) }, true},
		"commit changed": {gitops.Request{Action: gitops.Commit}, func(n *gitops.Snapshot) { n.Changes = nil }, false},
		"stash moved":    {gitops.Request{Action: gitops.DropStash, Name: "stash@{0}"}, func(n *gitops.Snapshot) { n.Stashes = []gitops.Stash{{Ref: "stash@{0}", OID: "y"}} }, false},
		"branch gone":    {gitops.Request{Action: gitops.Delete, Name: "topic"}, func(n *gitops.Snapshot) { n.Branches = []string{"main"} }, false},
		"merge over":     {gitops.Request{Action: gitops.Abort}, func(n *gitops.Snapshot) { n.Operation = "merge" }, false},
	} {
		now := was
		c.change(&now)
		if got := stillFits(c.q, &was, &now); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

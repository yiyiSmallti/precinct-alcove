package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func TestSourceControlPanel(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
	s, tt := newShell(t)
	tt.SetSize(1480, 960)
	v, dir := editWS(t, s, tt, map[string]string{"folder/a": "first", "folder/b": "second", "outside": "keep"})
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-b", "main")
	ready := func() {
		t.Helper()
		until(t, tt, s, func() bool {
			p := s.sideOf(v).source
			return p != nil && p.busy == ""
		})
		p := sideNow(t, s, v).source
		if p.failure != "" || p.repo == nil {
			t.Fatalf("panel: %s", p.failure)
		}
		tt.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	railOpen(t, tt, "源代码管理")
	ready()
	click("暂存 folder/")
	ready()
	if got := git("diff", "--cached", "--name-only"); got != "folder/a\nfolder/b" {
		t.Fatalf("directory selection: %q", got)
	}
	click("取消暂存 folder/b")
	ready()
	click("提交说明")
	tt.Type("首次提交")
	tt.Frame()
	click("提交暂存改动")
	ready()
	if got := git("ls-tree", "-r", "--name-only", "HEAD"); got != "folder/a" {
		t.Fatalf("commit: %q", got)
	}
	click("丢弃 outside")
	click("取消")
	if _, err := os.Stat(filepath.Join(dir, "outside")); err != nil {
		t.Fatal(err)
	}
	click("丢弃 outside")
	click("确认丢弃")
	ready()
	if _, err := os.Stat(filepath.Join(dir, "outside")); !os.IsNotExist(err) {
		t.Fatal("discard did not run")
	}
	click("分支")
	click("分支名称")
	tt.Type("topic")
	tt.Frame()
	click("新建并切换")
	ready()
	if got := git("branch", "--show-current"); got != "topic" {
		t.Fatalf("branch: %q", got)
	}
	// A task in a linked worktree must not borrow the home's repo or index.
	wt := filepath.Join(t.TempDir(), "linked")
	git("worktree", "add", wt, "main")
	if err := os.WriteFile(filepath.Join(wt, "task"), []byte("task"), 0600); err != nil {
		t.Fatal(err)
	}
	r := &ev{sid: "source-task"}
	r.status(s, "running")
	r.user(s, "改动")
	r.status(s, "idle")
	openPage(s, v, "source-task")
	s.mu.Lock()
	v.tasks["source-task"].meta.Runtime = "index"
	v.tasks["source-task"].meta.Worktree = &worktree.Info{Path: wt, Branch: "main"}
	s.mu.Unlock()
	railOpen(t, tt, "源代码管理")
	ready()
	click("暂存 全部")
	ready()
	if got := git("-C", wt, "diff", "--cached", "--name-only"); got != "task" || git("diff", "--cached", "--name-only") != "" {
		t.Fatalf("task index: %q", got)
	}
}

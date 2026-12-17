package shell

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func TestCopyComposerImportAndTrust(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(b))
		}
		return strings.TrimSpace(string(b))
	}
	run("init", "-q")
	run("-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-qm", "start")
	sha := run("rev-parse", "HEAD")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The task page's pull request panel asks on its own whether this
		// host is Gitea (/api/v1/version), at a time the test does not set.
		if r.URL.Path != "/api/v1/repos/a/b/pulls/1" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"title":"修复标题","body":"修复说明","head":{"sha":%q}}`, sha)
	}))
	defer srv.Close()
	run("remote", "add", "origin", srv.URL+"/a/b.git")
	if err := os.WriteFile(filepath.Join(dir, "alcove.yaml"), []byte("scripts:\n  setup: echo ok\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := workspace.Workspace{ID: "copy", Dir: dir, Name: "测试仓库", Profile: "ws-copy"}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, w)
	v := s.view(w.ID)
	s.focus(w.ID)
	v.draft = srv.URL + "/a/b/pulls/1"
	s.mu.Unlock()
	click := func(label string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("从 PR 或 Issue 导入")
	until(t, tt, s, func() bool { return s.copyForm != nil && !s.copyForm.busy })
	click("读取链接")
	until(t, tt, s, func() bool { return s.copyForm == nil || !s.copyForm.busy })
	s.mu.Lock()
	f := s.copyForm
	if f == nil || f.draft.Base != sha {
		s.mu.Unlock()
		t.Fatalf("missing PR head: %+v", f)
	}
	f.draft.Branch = "review/1"
	s.mu.Unlock()
	click("应用")
	until(t, tt, s, func() bool { return s.copyForm == nil || !s.copyForm.busy })
	s.mu.Lock()
	if !strings.Contains(v.draft, "修复说明") || !strings.HasPrefix(v.draft, "修复标题") {
		s.mu.Unlock()
		t.Fatal(v.draft)
	}
	s.send(v, nil, v.draft)
	tk := v.tasks[v.current]
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.copyReviews) > 0 || !tk.starting })
	click("信任并继续")
	until(t, tt, s, func() bool { return !tk.starting })
	s.mu.Lock()
	defer s.mu.Unlock()
	if wt := tk.meta.Worktree; wt == nil || wt.Base != sha || wt.Branch != "review/1" {
		t.Fatalf("checkout: %+v %s", wt, tk.err)
	}
	if v.wtOptions.draft.Branch != "" {
		t.Fatal("one-off branch retained")
	}
}

func TestCopyComposerDisableAndReopen(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	w := workspace.Workspace{ID: "opt", Dir: t.TempDir(), Name: "仓库选项", Profile: "ws-opt"}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-qm", "start"}} {
		if b, err := exec.Command("git", append([]string{"-C", w.Dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, w)
	v := s.view(w.ID)
	s.focus(w.ID)
	s.mu.Unlock()
	tt.Frame()
	runSetting(t, tt, "独立副本")
	until(t, tt, s, func() bool { return s.copyForm != nil && !s.copyForm.busy })
	if err := tt.Click("自动创建独立副本"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("应用"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.copyForm == nil || !s.copyForm.busy })
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.newTaskWorktree(v) || s.newTaskWorktree(&wsView{ws: w}) {
		t.Fatal("disabled setting not retained")
	}
	v.wtOptions.draft.Once = true
	if !s.newTaskWorktree(v) {
		t.Fatal("one-off copy not enabled")
	}
	v.wtOptions.take()
	if s.newTaskWorktree(v) {
		t.Fatal("one-off option persisted")
	}
}

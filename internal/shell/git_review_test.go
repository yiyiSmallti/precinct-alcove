package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func gitTestRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) string {
		t.Helper()
		b, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("base\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "f")
	run("commit", "-m", "base")
	return dir, run
}

func TestGitConflictReview(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 960)
	dir, run := gitTestRepo(t)
	ws, err := s.App.Workspaces.Create("冲突测试", dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := worktree.Create(dir, t.TempDir(), "test", "alcove/test")
	if err != nil {
		t.Fatal(err)
	}
	for path, value := range map[string]string{dir: "mine\n", wt.Path: "theirs\n"} {
		if err := os.WriteFile(filepath.Join(path, "f"), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	run("commit", "-am", "mine")
	s.mu.Lock()
	s.workspaces = append(s.workspaces, *ws)
	v := s.view(ws.ID)
	tk := s.addTask(v, tasks.Task{ID: "chat-git", Title: "测试", Runtime: "index", Worktree: wt})
	s.openTask(v, tk.meta.ID)
	s.mergeTask(v, tk)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !tk.merging && (s.gitReview == nil || !s.gitReview.busy) })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v: %s %v", err, tk.err, tt.Texts())
		}
		tt.Frame()
	}
	click("中止合并")
	if !tt.HasText("确认中止并丢弃解决结果") {
		t.Fatal(tt.Texts())
	}
	click("都要")
	tt.Frame()
	click("保存并暂存")
	until(t, tt, s, func() bool { return !s.gitReview.busy })
	if got := run("show", ":f"); got != "mine\ntheirs" {
		t.Fatalf("staged %q: %v", got, tt.Texts())
	}
	click("继续合并")
	until(t, tt, s, func() bool { return !s.gitReview.busy })
	if run("status", "--porcelain") != "" || !tt.HasText("没有待处理的 Git 冲突") {
		t.Fatal(tt.Texts())
	}
	if got := run("show", "HEAD:f"); got != "mine\ntheirs" {
		t.Fatal(got)
	}
}

func TestGitActionEvidence(t *testing.T) {
	tk := &taskView{session: events.NewSession("s")}
	tk.session.Entries = []*events.Entry{{Kind: events.User, Text: "修复测试"}, {Kind: events.Assistant, Text: "检查中"}}
	tk.pr.pr = &forge.PR{Number: 17, Checks: []forge.Check{{Name: "bad", State: "failure"}, {Name: "green", State: "success"}}, Comments: []forge.Comment{{Path: "lib.go:17", Body: "处理错误"}}}
	if got := gitInput(tk, "fixChecks"); !strings.Contains(got.Details, "bad") || strings.Contains(got.Details, "green") || got.FirstPrompt != "修复测试" || got.AssistantMessage != "检查中" {
		t.Fatalf("%+v", got)
	}
	if got := gitInput(tk, "resolveComments"); !strings.Contains(got.Details, "lib.go:17") || !strings.Contains(got.Details, "处理错误") {
		t.Fatalf("%+v", got)
	}
}

func TestGitActionSettingsSave(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 2000)
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.gitPrefs != nil && !s.gitPrefs.busy })
	if err := tt.Click("Git 动作提示词"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Type("use {basePrompt}")
	tt.Frame()
	if err := tt.Click("保存 Git 动作"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.gitPrefs.saved || s.gitPrefs.err != "" })
	r, err := s.App.GitRecipe("commitMessage")
	if err != nil || r.Prompt != "use {basePrompt}" {
		t.Fatalf("got %+v %v, UI: %s", r, err, s.gitPrefs.err)
	}
}

package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func gitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	b, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func saveGit(t *testing.T, a *App, g GitOptions) {
	t.Helper()
	s, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	s.Git = g
	if err := a.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
}

// A chosen folder takes the next copies, per project when asked; the ones
// already made stay put, and both kinds can still be listed and cleaned.
func TestGitSettingsWorktreeDir(t *testing.T) {
	a := invApp(t)
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	gitAt(t, root, "init", "-q", "-b", "main")
	gitAt(t, root, "commit", "--allow-empty", "-qm", "initial")
	w, err := a.CreateWorkspace(context.Background(), "repo", root)
	if err != nil {
		t.Fatal(err)
	}
	add := func(id string) *worktree.Info {
		t.Helper()
		info, err := a.PrepareDesktopWorktree(w, id, WorktreeDraft{SkipSetup: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Tasks.Put(w.ID, tasks.Task{ID: id, Title: id, Worktree: info}); err != nil {
			t.Fatal(err)
		}
		return info
	}
	old := add("chat-old")
	if filepath.Dir(old.Path) != a.Layout.Worktrees() || old.Placed {
		t.Fatal(old)
	}

	if _, err := a.CheckWorktreeDir(filepath.Join(root, "copies")); err == nil {
		t.Fatal("inside a project")
	}
	if _, err := a.CheckWorktreeDir("copies"); err == nil {
		t.Fatal("relative")
	}
	if _, err := a.CheckWorktreeDir(filepath.Join(old.Path, ".git")); err == nil {
		t.Fatal("a file")
	}
	dir, err := a.CheckWorktreeDir(filepath.Join(t.TempDir(), "copies"))
	if err != nil {
		t.Fatal(err)
	}
	saveGit(t, a, GitOptions{WorktreeDir: dir, ByProject: true})
	moved := add("chat-new")
	if got, want := filepath.Dir(moved.Path), resolvedPath(filepath.Join(dir, "repo")); resolvedPath(got) != want || !moved.Placed {
		t.Fatal(got, want)
	}
	if _, err := os.Stat(old.Path); err != nil {
		t.Fatal("the old copy moved:", err)
	}
	if _, task := a.place(moved.Path); task == nil || task.ID != "chat-new" {
		t.Fatal("not recognized", task)
	}
	rows, err := a.WorkspaceSpace(context.Background())
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		if r.Block != "" || r.Problem != "" {
			t.Fatalf("%+v", r)
		}
		if _, err := a.CleanSpace(r, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{old.Path, moved.Path} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(p, err)
		}
	}
}

func TestGitSettingsUpdateMain(t *testing.T) {
	a := invApp(t)
	root := invGitRepo(t)
	other := filepath.Join(t.TempDir(), "other")
	gitAt(t, root, "clone", "-q", gitAt(t, root, "remote", "get-url", "origin"), other)
	gitAt(t, other, "commit", "--allow-empty", "-qm", "newer")
	gitAt(t, other, "push", "-q")
	newest := gitAt(t, other, "rev-parse", "HEAD")
	w, err := a.CreateWorkspace(context.Background(), "repo", root)
	if err != nil {
		t.Fatal(err)
	}
	head := func(id string) string {
		t.Helper()
		info, err := a.PrepareDesktopWorktree(w, id, WorktreeDraft{SkipSetup: true})
		if err != nil {
			t.Fatal(err)
		}
		return gitAt(t, info.Path, "rev-parse", "HEAD")
	}
	if head("chat-a") == newest {
		t.Fatal("updated without being asked")
	}
	saveGit(t, a, GitOptions{UpdateMain: true})
	if got := head("chat-b"); got != newest {
		t.Fatal(got, newest)
	}

	// Work not committed stays as it is, and the task still starts.
	gitAt(t, other, "commit", "--allow-empty", "-qm", "newest")
	gitAt(t, other, "push", "-q")
	if err := os.WriteFile(filepath.Join(root, "mine"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := head("chat-c"); got != newest {
		t.Fatal(got, newest)
	}
	// So does one that cannot reach origin.
	gitAt(t, root, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	if got := head("chat-d"); got != newest {
		t.Fatal(got, newest)
	}
}

// invGitRepo is a repository on main with an origin that has what it has.
func invGitRepo(t *testing.T) string {
	t.Helper()
	root, origin := filepath.Join(t.TempDir(), "repo"), filepath.Join(t.TempDir(), "origin.git")
	for _, d := range []string{root, origin} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	gitAt(t, origin, "init", "-q", "--bare", "-b", "main")
	gitAt(t, root, "init", "-q", "-b", "main")
	for _, name := range []string{"docs/a", "src/b"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitAt(t, root, "add", ".")
	gitAt(t, root, "commit", "-qm", "initial")
	gitAt(t, root, "remote", "add", "origin", origin)
	gitAt(t, root, "push", "-qu", "origin", "main")
	return root
}

func TestGitSettingsDefaults(t *testing.T) {
	a := invApp(t)
	root := invGitRepo(t)
	gitAt(t, root, "branch", "dev")
	w, err := a.CreateWorkspace(context.Background(), "repo", root)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := a.WorktreeDefaults(root); err != nil || d != (WorktreeDefaults{Auto: true, Prefix: "alcove/"}) {
		t.Fatal(d, err)
	}
	saveGit(t, a, GitOptions{NoAutoCopy: true, Base: "dev", PrefixBy: PrefixCustom, Prefix: "team/", Sparse: "docs，missing"})
	d, err := a.WorktreeDefaults(root)
	if err != nil || d != (WorktreeDefaults{Prefix: "team/", Base: "dev"}) {
		t.Fatal(d, err)
	}
	info, err := a.PrepareDesktopWorktree(w, "chat-a", WorktreeDraft{SkipSetup: true})
	if err != nil || info.Branch != "team/chat-a" {
		t.Fatal(info, err)
	}
	_, docs := os.Stat(filepath.Join(info.Path, "docs/a"))
	_, src := os.Stat(filepath.Join(info.Path, "src/b"))
	if docs != nil || !os.IsNotExist(src) {
		t.Fatal(docs, src)
	}
	whole, err := a.PrepareDesktopWorktree(w, "chat-b", WorktreeDraft{SkipSetup: true, Sparse: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(whole.Path, "src/b")); err != nil {
		t.Fatal(err)
	}

	// A project's own choice wins, and only what it chose stops following.
	d.Auto = true
	if err := a.SaveWorktreeDefaults(root, d, WorktreeDraft{}); err != nil {
		t.Fatal(err)
	}
	saveGit(t, a, GitOptions{NoAutoCopy: true, Base: "not-here", PrefixBy: PrefixNone})
	if d, err := a.WorktreeDefaults(root); err != nil || d != (WorktreeDefaults{Auto: true}) {
		t.Fatal(d, err)
	}
}

func TestGitSettingsBranchNames(t *testing.T) {
	a := invApp(t)
	root := invGitRepo(t)
	w, err := a.CreateWorkspace(context.Background(), "repo", root)
	if err != nil {
		t.Fatal(err)
	}
	jira := "请处理以下 Jira Issue：PROJ-12 Fix login timeout\n- 链接：x"
	for i, c := range []struct {
		g           GitOptions
		topic, want string
	}{
		{GitOptions{}, jira, "alcove/chat-0"},
		{GitOptions{NameBranches: true}, jira, "alcove/proj-12-fix-login-timeout"},
		{GitOptions{NameBranches: true, JiraUpper: true}, "请处理以下 Jira Issue：PROJ-13 Fix login", "alcove/PROJ-13-fix-login"},
		{GitOptions{NameBranches: true, JiraUpper: true}, "请处理以下 Linear Issue：ENG-3 Add tabs", "alcove/eng-3-add-tabs"},
		{GitOptions{NameBranches: true}, "请处理以下 GitHub Issue：#7 Add tabs", "alcove/7-add-tabs"},
		{GitOptions{NameBranches: true}, "修复 登录~超时^:..\n第二行", "alcove/修复-登录-超时"},
		{GitOptions{NameBranches: true}, "?!", "alcove/chat-6"},
	} {
		saveGit(t, a, c.g)
		info, err := a.PrepareDesktopWorktree(w, "chat-"+string(rune('0'+i)), WorktreeDraft{SkipSetup: true, Topic: c.topic})
		if err != nil || info.Branch != c.want {
			t.Errorf("%d: %v %v, want %s", i, info, err, c.want)
		}
	}
	// A name somebody typed is theirs, and a taken one does not fail the task.
	saveGit(t, a, GitOptions{NameBranches: true})
	if info, err := a.PrepareDesktopWorktree(w, "chat-typed", WorktreeDraft{SkipSetup: true, Topic: jira, Branch: "mine"}); err != nil || info.Branch != "mine" {
		t.Fatal(info, err)
	}
	if info, err := a.PrepareDesktopWorktree(w, "chat-again", WorktreeDraft{SkipSetup: true, Topic: jira}); err != nil || info.Branch == "alcove/proj-12-fix-login-timeout" {
		t.Fatal(info, err)
	}
}

func TestGitSettingsPRRefresh(t *testing.T) {
	a := invApp(t)
	now := time.Now()
	for _, c := range []struct {
		mode  string
		after time.Duration
		want  bool
	}{
		{PRRefreshDefault, prWatchEvery, true},
		{PRRefreshLess, prWatchEvery, false},
		{PRRefreshLess, 5 * prWatchEvery, true},
		{PRRefreshOff, 100 * prWatchEvery, false},
	} {
		saveGit(t, a, GitOptions{PRRefresh: c.mode})
		if got := a.prWatchDue(now.Add(-c.after), now); got != c.want {
			t.Errorf("%q after %v: %v", c.mode, c.after, got)
		}
	}
}

// The folder going away is said, not worked around in another place.
func TestGitSettingsDirUnusable(t *testing.T) {
	a := invApp(t)
	root := invGitRepo(t)
	w, err := a.CreateWorkspace(context.Background(), "repo", root)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	saveGit(t, a, GitOptions{WorktreeDir: file})
	_, err = a.PrepareDesktopWorktree(w, "chat-a", WorktreeDraft{SkipSetup: true})
	var review *WorktreeReview
	if err == nil || errors.As(err, &review) || !strings.Contains(err.Error(), "存放位置") {
		t.Fatal(err)
	}
}

// With a background model the branch gets its short name, unless the answer
// is not one.
func TestGitSettingsBranchModel(t *testing.T) {
	a := invApp(t)
	answer, asked := "fix-login", ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = string(b)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}}}})
	}))
	defer srv.Close()
	cred, err := a.Creds.Add("服务", "deepseek-official", srv.URL, "sk-test", "m")
	if err != nil {
		t.Fatal(err)
	}
	s := Settings{ToolModel: ToolModel{Credential: cred.ID, Model: "small"}}
	if got := a.branchFor(context.Background(), "修复登录超时", s); got != "fix-login" || !strings.Contains(asked, "修复登录超时") || !strings.Contains(asked, "small") {
		t.Fatal(got, asked)
	}
	answer = "Sure! Here is; rm -rf"
	if got := a.branchFor(context.Background(), "修复登录超时", s); got != "修复登录超时" {
		t.Fatal(got)
	}
}

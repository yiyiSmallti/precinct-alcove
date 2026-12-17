package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// gitPage opens the 工作区与 Git page in a window tall enough for all of it.
func gitPage(t *testing.T, s *Shell, tt *ui.Tester) {
	t.Helper()
	tt.SetSize(1280, 3200)
	s.mu.Lock()
	s.page = PageSettings
	s.prefs.tab = tabGitPage
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
}

func TestGitSettingsPageSaves(t *testing.T) {
	s, tt := newShell(t)
	gitPage(t, s, tt)
	// The row's label comes first by that name: its switch is level with it,
	// in the column the other controls start at.
	col, _ := tt.Find("alcove/")
	for _, label := range []string{"按项目分文件夹", "新建前更新主分支", "新任务自动创建副本", "按工作内容给分支取名", "默认创建为草稿", "填入仓库的说明模板"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatal(label)
		}
		tt.ClickAt(col.X+12, r.Y+r.H/2)
		tt.Frame()
	}
	for _, label := range []string{"Git 用户名", "PROJ-123", "未暂存在前", "列表", "上游分支", "较少"} {
		gitClick(t, tt, label)
	}
	dir := filepath.Join(t.TempDir(), "copies")
	s.mu.Lock()
	s.prefs.git.fields["存放位置"].text = dir
	s.prefs.git.fields["默认基线"].text = " origin/main "
	s.mu.Unlock()
	tt.Frame()
	gitClick(t, tt, "保存 默认基线")
	gitClick(t, tt, "保存 存放位置")
	want := app.GitOptions{WorktreeDir: dir, ByProject: true, UpdateMain: true, NoAutoCopy: true, Base: "origin/main", PrefixBy: app.PrefixUser,
		NameBranches: true, JiraUpper: true, WorkFirst: true, FlatFiles: true, CompareUpstream: true, PRRefresh: app.PRRefreshLess, PRDraft: true, PRTemplate: true}
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Git == want
	})

	// A window opened later shows and follows the same.
	s.mu.Lock()
	s.settings = app.Settings{}
	s.mu.Unlock()
	s.Load()
	until(t, tt, s, func() bool { return s.settings.Git == want })
	gitPage(t, s, tt)
	if f := s.prefs.git.fields["存放位置"]; f.text != dir {
		t.Fatal(f.text)
	}

	// A path that cannot be one is said, and not saved.
	s.mu.Lock()
	s.prefs.git.fields["存放位置"].text = "copies"
	s.mu.Unlock()
	tt.Frame()
	gitClick(t, tt, "保存 存放位置")
	until(t, tt, s, func() bool { return s.prefs.git.fields["存放位置"].err != "" })
	if s.settings.Git.WorktreeDir != dir {
		t.Fatal(s.settings.Git.WorktreeDir)
	}
	gitClick(t, tt, "恢复默认位置")
	if s.settings.Git.WorktreeDir != "" || s.prefs.git.fields["存放位置"].text != "" {
		t.Fatal("not restored")
	}
}

func gitClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%s: %v %v", label, err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
}

// The page cannot turn the cleanup on by itself: its rules and the consent
// are the space dialog's. Off needs neither.
func TestGitSettingsCleanupAsks(t *testing.T) {
	s, tt := newShell(t)
	gitPage(t, s, tt)
	gitClick(t, tt, "设置规则…")
	tt.SetSize(1280, 860)
	tt.Frame()
	gitClick(t, tt, "已合并且有新增提交")
	gitClick(t, tt, "保存规则")
	if o, err := s.App.SpaceOptions(); err != nil || o.Enabled() {
		t.Fatal("enabled before consent", err)
	}
	gitClick(t, tt, "确认授权自动清理")
	until(t, tt, s, func() bool { return s.space.options.Enabled() && !s.space.saving })
	t.Cleanup(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.space.timer != nil {
			s.space.timer.Stop()
		}
	})
	s.mu.Lock()
	s.space.sheet.open = false
	s.mu.Unlock()
	gitPage(t, s, tt)
	gitClick(t, tt, "停用自动清理")
	until(t, tt, s, func() bool { return !s.space.saving })
	if o, err := s.App.SpaceOptions(); err != nil || o.Enabled() || len(o.Columns) == 0 {
		t.Fatal(o, err)
	}
}

func TestGitSettingsIssueSources(t *testing.T) {
	s, tt := newShell(t)
	if _, err := s.App.SaveIssueSource(issues.SourceConfig{Provider: issues.ProviderGitea, AuthMode: issues.AuthToken, Label: "内部", BaseURL: "https://git.example.invalid", Target: "a/b"}, "x"); err != nil {
		t.Fatal(err)
	}
	gitPage(t, s, tt)
	until(t, tt, s, func() bool { return len(s.issues.sources) == 1 })
	tt.Frame()
	gitClick(t, tt, "移除 内部")
	if list, _ := s.App.IssueSources(); len(list) != 1 {
		t.Fatal("removed without asking")
	}
	gitClick(t, tt, "确认移除 内部")
	until(t, tt, s, func() bool {
		list, err := s.App.IssueSources()
		return err == nil && len(list) == 0
	})
	gitClick(t, tt, "添加…")
	if s.issues.form == nil {
		t.Fatal("no form")
	}
}

func TestGitSettingsSearch(t *testing.T) {
	checkSettingsSearch(t, func(s *Shell) {
		s.settings.Git.NameBranches = true
		s.settings.Git.PrefixBy = app.PrefixCustom
	})
}

func gitSettingsRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		b, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	run("init", "-q", "-b", "main")
	return dir, run
}

func TestGitSettingsSourceLayout(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1480, 960)
	v, dir := editWS(t, s, tt, map[string]string{"folder/a": "a", "folder/b": "b"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "folder/a"}} {
		if b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	railOpen(t, tt, "源代码管理")
	until(t, tt, s, func() bool { p := s.sideOf(v).source; return p != nil && p.busy == "" && p.repo != nil })
	tt.Frame()
	// The staged group comes first, and files are under their folder.
	if _, ok := tt.Find("暂存 folder/"); !ok {
		t.Fatal(tt.Texts())
	}
	on, _ := tt.Find("取消暂存 全部")
	off, _ := tt.Find("暂存 全部")
	if on.Y >= off.Y {
		t.Fatal("staged first", on, off)
	}
	s.mu.Lock()
	s.settings.Git.WorkFirst, s.settings.Git.FlatFiles = true, true
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find("暂存 folder/"); ok {
		t.Fatal("still a tree")
	}
	if _, ok := tt.Find("暂存 folder/b"); !ok {
		t.Fatal(tt.Texts())
	}
	on, _ = tt.Find("取消暂存 全部")
	off, _ = tt.Find("暂存 全部")
	if off.Y >= on.Y {
		t.Fatal("unstaged first", on, off)
	}
}

func TestGitSettingsCompareUpstream(t *testing.T) {
	s, tt := newShell(t)
	dir, run := gitSettingsRepo(t)
	run("commit", "--allow-empty", "-qm", "start")
	origin := t.TempDir()
	if err := exec.Command("git", "-C", origin, "init", "-q", "--bare").Run(); err != nil {
		t.Fatal(err)
	}
	run("remote", "add", "origin", origin)
	w, err := s.App.CreateWorkspace(context.Background(), "repo", dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := worktree.Create(dir, s.App.Layout.Worktrees(), "chat-up", "alcove/chat-up")
	if err != nil {
		t.Fatal(err)
	}
	commit := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(info.Path, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		run("-C", info.Path, "add", name)
		run("-C", info.Path, "commit", "-qm", name)
	}
	commit("pushed")
	run("-C", info.Path, "push", "-q", "origin", "alcove/chat-up")
	commit("local")
	s.reload()
	files := func(up bool) (names []string, since string) {
		t.Helper()
		d := &diffState{ws: w.ID, info: *info, taskID: "chat-up"}
		s.mu.Lock()
		s.settings.Git.CompareUpstream = up
		s.diff = d
		s.reloadDiff()
		s.mu.Unlock()
		until(t, tt, s, func() bool { return d.res != nil || d.err != "" })
		if d.err != "" {
			t.Fatal(d.err)
		}
		for _, f := range d.res.Files {
			names = append(names, f.Path)
		}
		slices.Sort(names)
		return names, d.since
	}
	if got, since := files(false); !slices.Equal(got, []string{"local", "pushed"}) || since != "" {
		t.Fatal(got, since)
	}
	if got, since := files(true); !slices.Equal(got, []string{"local"}) || since != "origin/alcove/chat-up" {
		t.Fatal(got, since)
	}
}

// A new request starts as the settings say, from the repository's template.
func TestGitSettingsPRDefaults(t *testing.T) {
	dir, run := gitSettingsRepo(t)
	run("remote", "add", "origin", "https://github.com/a/b.git")
	if err := os.WriteFile(filepath.Join(dir, "pull_request_template.md"), []byte("## 改了什么\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := app.LookupPR
	t.Cleanup(func() { app.LookupPR = old })
	app.LookupPR = func(context.Context, string, string, forge.Options) (*forge.PR, error) { return nil, nil }
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	s.settings.Git.PRDraft, s.settings.Git.PRTemplate = true, true
	v := taskPage(t, s, dir)
	r := &ev{sid: "test-pr"}
	r.status(s, "running")
	r.user(s, "看看这个分支")
	openPage(s, v, "test-pr")
	tk := v.tasks["test-pr"]
	tt.Frame()
	gitClick(t, tt, "显示任务概览")
	until(t, tt, s, func() bool { return !tk.overview.git.busy })
	gitClick(t, tt, "PR 工作台")
	until(t, tt, s, func() bool { return tk.pr.desk != nil && !tk.pr.desk.busy })
	if d := tk.pr.desk; !d.draft || d.description != "## 改了什么" {
		t.Fatalf("%v %q %q", d.draft, d.description, d.err)
	}
}

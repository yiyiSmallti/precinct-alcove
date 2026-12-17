package shell

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// projectShell is a window with two projects: the first a Git repository.
func projectShell(t *testing.T) (s *Shell, tt *ui.Tester, one, two workspace.Workspace) {
	t.Helper()
	s, tt = newShell(t)
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-qm", "initial"}} {
		if b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	a, err := s.App.CreateWorkspace(t.Context(), "甲项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.App.CreateWorkspace(t.Context(), "乙项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	until(t, tt, s, func() bool { return s.find(a.ID) != nil && s.find(b.ID) != nil })
	tt.SetSize(1100, 3600)
	return s, tt, *a, *b
}

func showProject(t *testing.T, s *Shell, tt *ui.Tester, id string) {
	t.Helper()
	s.mu.Lock()
	for _, key := range []string{"tasks", "copies", "commits", "tools", "mcp", "secrets"} {
		s.setSectionOpen("project:"+key, true)
	}
	s.openProjectSettings(id)
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		return s.project.shown == id && s.project.loadedFor == id && !s.project.busy && (s.project.known || s.projectRoot(*s.find(id)) == "")
	})
}

// clickProject clicks a labelled control of the page.
func clickProject(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	tt.Frame()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
}

func TestProjectSettingsSearch(t *testing.T) {
	settle := func(s *Shell) {
		dir := t.TempDir()
		if err := exec.Command("git", "-C", dir, "init", "-q").Run(); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("git", "-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-qm", "x").Run(); err != nil {
			t.Fatal(err)
		}
		w, err := s.App.CreateWorkspace(t.Context(), "仓库", dir)
		if err != nil {
			t.Fatal(err)
		}
		s.reload()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.agents.report = &agents.Report{}
		s.workspaces = []workspace.Workspace{*w}
		s.factory = func(string, *sleepingPage) (*mygo.WebView, error) { return nil, errors.New("test") }
		s.project.id = w.ID
		s.page, s.prefs.tab, s.prefs.open = PageSettings, 0, map[string]bool{}
	}
	assertDrawnRowsIndexed(t, settle)
	assertIndexTargetsHighlight(t, settle)
}

// What is chosen for one project is what that project starts with, in this
// window and in the next one, and no other project is touched.
func TestProjectSettingsApply(t *testing.T) {
	s, tt, one, two := projectShell(t)
	showProject(t, s, tt, one.ID)

	clickProject(t, tt, "代码")
	clickProject(t, tt, "竹绿")
	flip := func(label string, on func(app.ProjectOptions) bool) {
		t.Helper()
		tt.Frame()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatal(label, tt.Texts())
		}
		// The switch is somewhere right of the label, which has its name too.
		for x := r.X + r.W; x < 1080; x += 12 {
			tt.ClickAt(x, r.Y+r.H/2)
			tt.Frame()
			s.mu.Lock()
			done := on(s.settings.Project(one.ID))
			s.mu.Unlock()
			if done {
				return
			}
		}
		t.Fatal("no switch beside", label)
	}
	flip("运行 Git 钩子", func(o app.ProjectOptions) bool { return o.SkipHooks })
	flip("不自动清理副本", func(o app.ProjectOptions) bool { return o.KeepCopies })
	clickProject(t, tt, "保存时格式化 格式化")
	s.mu.Lock()
	s.editProject(one.ID, func(o *app.ProjectOptions) { o.Runtime, o.Permission = "codex", permission.ReadOnly })
	s.mu.Unlock()
	s.saves.pending.Wait()

	want := app.ProjectOptions{Icon: "code", Color: "#3F7D3A", SkipHooks: true, KeepCopies: true, FormatOnSave: "on", Runtime: "codex", Permission: permission.ReadOnly}
	next := New(s.App)
	next.Load()
	t.Cleanup(next.saves.pending.Wait)
	check := func(w *Shell) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if got := w.settings.Project(one.ID); got != want {
			t.Fatalf("%+v", got)
		}
		v1, v2 := w.view(one.ID), w.view(two.ID)
		if w.wsIcon(one) != icCode || w.wsIcon(two) != icFolder {
			t.Fatal("icon")
		}
		if w.taskPermission(v1, nil) != permission.ReadOnly || w.taskPermission(v2, nil) != permission.Workspace {
			t.Fatal(w.taskPermission(v1, nil), w.taskPermission(v2, nil))
		}
		if w.indexTask(v1, nil) || !w.indexTask(v2, nil) {
			t.Fatal("executor")
		}
		if !w.ownSettings().ProjectEditor(one.ID).FormatOnSave || w.ownSettings().ProjectEditor(two.ID).FormatOnSave {
			t.Fatal("format on save")
		}
	}
	check(s)
	check(next)
}

func TestProjectSettingsFields(t *testing.T) {
	s, tt, one, two := projectShell(t)
	showProject(t, s, tt, one.ID)
	fill := func(label, text, save string) {
		t.Helper()
		clickProject(t, tt, label)
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type(text)
		tt.Frame()
		clickProject(t, tt, save)
		until(t, tt, s, func() bool { return !s.project.busy && s.project.loadedFor == one.ID })
		s.saves.pending.Wait()
	}
	fill("项目的显示名称", "新名字", "保存")
	if w, err := s.App.Workspaces.Find(one.ID); err != nil || w.Name != "新名字" || s.find(one.ID).Name != "新名字" {
		t.Fatal(w, err)
	}
	root := s.view(one.ID).wtOptions.root
	fill("这个项目的分支前缀", "team/", "保存")
	fill("这个项目的创建脚本", "echo setup", "保存")
	if d, err := s.App.WorktreeDefaults(root); err != nil || d.Prefix != "team/" || d.Setup != "echo setup" || d.Base != "" {
		t.Fatalf("%+v %v", d, err)
	}

	// The script waits for the same approval a project's own does.
	until(t, tt, s, func() bool { return s.project.trust.Review != nil })
	clickProject(t, tt, "查看并信任")
	until(t, tt, s, func() bool { return len(s.copyReviews) == 1 })
	s.mu.Lock()
	ask := s.copyReviews[0]
	s.mu.Unlock()
	if !strings.Contains(ask.review.Preview, "echo setup") {
		t.Fatal(ask.review.Preview)
	}
	ask.answer <- true
	until(t, tt, s, func() bool { return !s.project.busy && s.project.known && s.project.trust.Review == nil })
	tt.Frame()
	clickProject(t, tt, "撤销信任")
	until(t, tt, s, func() bool { return !s.project.busy && s.project.known && s.project.trust.Review != nil })

	// A wrong base is refused and said so; nothing typed goes to another project.
	clickProject(t, tt, "这个项目的默认基线")
	tt.Type("no-such-ref")
	tt.Frame()
	clickProject(t, tt, "保存")
	until(t, tt, s, func() bool { return !s.project.busy && s.project.err != "" })
	showProject(t, s, tt, two.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.project.err != "" || len(s.project.drafts) > 0 && s.project.drafts["base"] != nil {
		t.Fatal("carried over to another project")
	}
}

func TestProjectRemoval(t *testing.T) {
	s, tt, one, _ := projectShell(t)
	s.mu.Lock()
	s.editProject(one.ID, func(o *app.ProjectOptions) { o.Icon = "code" })
	s.mu.Unlock()
	s.saves.pending.Wait()
	showProject(t, s, tt, one.ID)
	clickProject(t, tt, "移除项目…")
	if s.find(one.ID) == nil {
		t.Fatal("removed without asking")
	}
	clickProject(t, tt, "确认移除这个项目")
	until(t, tt, s, func() bool { return s.find(one.ID) == nil })
	if err := s.App.RemoveWorkspace(t.Context(), one.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.App.Settings(); len(st.Projects) != 0 {
		t.Fatal(st.Projects)
	}
	if _, err := os.Stat(one.Dir); err != nil {
		t.Fatal("the folder is gone")
	}
}

func TestProjectSettingsMenu(t *testing.T) {
	s, tt, _, two := projectShell(t)
	s.mu.Lock()
	s.page = pageWS + two.ID
	s.view(two.ID).current = ""
	s.mu.Unlock()
	tt.Frame()
	if err := tt.RightClick("乙项目"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tt.Menu(), "项目设置") {
		t.Fatal(tt.Menu())
	}
	if err := tt.ChooseMenuItem("项目设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if w, ok := s.settingProject(); s.page != PageSettings || s.prefs.tab != tabGitPage || !ok || w.ID != two.ID {
		t.Fatal(s.page, s.prefs.tab, w.ID)
	}
}

// A page the user opens is in the project's profile; agents' pages are not.
func TestProjectBrowserProfile(t *testing.T) {
	s, _, one, _ := projectShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.profileFor("").AddProfile("设计"); err != nil {
		t.Fatal(err)
	}
	s.factory = func(string, *sleepingPage) (*mygo.WebView, error) { return nil, errors.New("test") }
	if got := s.newWebScope(one.ID); got != "" {
		t.Fatal(got)
	}
	for _, global := range []string{"", app.BrowserTabsIsolated} {
		s.setBrowserOpts(func(o *app.BrowserOptions) { o.NewTabs = global })
		follow := map[string]string{"": "", app.BrowserTabsIsolated: "workspace:" + one.ID}[global]
		for page, scope := range map[string]string{"": follow, projectSharedPage: "", "workspace": "workspace:" + one.ID, "profile:设计": "named:设计", "profile:没有": follow} {
			s.settings.SetProject(one.ID, app.ProjectOptions{BrowserPage: page})
			if got := browserScope(one.ID, s.freeWebID(s.view(one.ID))); got != scope {
				t.Errorf("%q under %q: %q, want %q", page, global, got, scope)
			}
		}
	}
	if browserScope(one.ID, "web") != "" || browserScope(one.ID, tabIDBrowser("agent-00000001")) != "" {
		t.Fatal("an agent's page left the shared profile")
	}
	s.settings.SetProject(one.ID, app.ProjectOptions{BrowserPage: "workspace"})
	v := s.view(one.ID)
	s.newBrowserTab(v)
	s.newBrowserTab(v)
	for _, tab := range s.sideOf(v).tabs {
		if got := browserScope(one.ID, tab.id); got != "workspace:"+one.ID {
			t.Fatal(tab.id, got)
		}
	}
	if n := len(s.sideOf(v).tabs); n != 2 {
		t.Fatal(n)
	}
}

func TestProjectIssues(t *testing.T) {
	s, _, one, two := projectShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	src := issues.SourceConfig{ID: "src", Provider: issues.ProviderJira}
	if got := s.issueWorkspace(src, "ALC"); got != "" {
		t.Fatal(got)
	}
	s.settings.SetProject(one.ID, app.ProjectOptions{IssueSource: "src"})
	s.settings.SetProject(two.ID, app.ProjectOptions{IssueSource: "src", IssueTarget: "ALC"})
	if got := s.issueWorkspace(src, "alc"); got != two.ID {
		t.Fatal(got)
	}
	if got := s.issueWorkspace(src, "OTHER"); got != one.ID {
		t.Fatal(got)
	}
	if got := s.issueWorkspace(issues.SourceConfig{ID: "another"}, "ALC"); got != "" {
		t.Fatal(got)
	}
	s.settings.SetProject(one.ID, app.ProjectOptions{IssueSource: "src", IssueTarget: "ALC"})
	if got := s.issueWorkspace(src, "ALC"); got != "" {
		t.Fatal("two projects have it, the user picks", got)
	}
}

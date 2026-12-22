package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/gitops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func projectRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-qm", "initial")
	return root
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatal(args, err, string(b))
	}
	return strings.TrimSpace(string(b))
}

// A project's own choices win over the device's in that project only, also
// once the settings are read from disk again.
func TestProjectOptionsPersistAndApply(t *testing.T) {
	a := invApp(t)
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.DefaultPermission = permission.AcceptEdits
	before := st
	st.SetProject("one", ProjectOptions{Runtime: "codex", Permission: permission.ReadOnly, FormatOnSave: "on", FormatCommand: "fmt"})
	if len(before.Projects) != 0 {
		t.Fatal("a snapshot being saved was changed")
	}
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if a.DefaultRuntimeIn("one") != "codex" || a.DefaultRuntimeIn("two") != alrt.KindIndex {
		t.Fatal(a.DefaultRuntimeIn("one"), a.DefaultRuntimeIn("two"))
	}
	if a.DefaultPermissionIn("one") != permission.ReadOnly || a.DefaultPermissionIn("two") != permission.AcceptEdits {
		t.Fatal(a.DefaultPermissionIn("one"), a.DefaultPermissionIn("two"))
	}
	// What plugins and agents start is narrowed, never widened.
	if got := a.projectTier("one", permission.AcceptEdits); got != permission.ReadOnly {
		t.Fatal(got)
	}
	st, _ = a.Settings()
	if e := st.ProjectEditor("one"); !e.FormatOnSave || e.FormatCommand != "fmt" {
		t.Fatalf("%+v", e)
	}
	if e := st.ProjectEditor("two"); e.FormatOnSave || e.FormatCommand != "" {
		t.Fatalf("%+v", e)
	}
	st.SetProject("one", ProjectOptions{Permission: permission.Full})
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if got := a.projectTier("one", permission.Ask); got != permission.Ask {
		t.Fatal("widened to", got)
	}
}

// A device that does not know the field sends settings without it: the
// projects' choices stay. One that does may clear them.
func TestProjectOptionsFromOlderDevice(t *testing.T) {
	a := invApp(t)
	st, _ := a.Settings()
	st.SetProject("one", ProjectOptions{Icon: "code"})
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	send := func(st Settings, want int) {
		t.Helper()
		if err := a.local(context.Background(), mesh.MethodSettingsSave, st, nil); err != nil {
			t.Fatal(err)
		}
		if got, _ := a.Settings(); len(got.Projects) != want {
			t.Fatalf("%d projects, want %d", len(got.Projects), want)
		}
	}
	older := st
	older.Projects = nil
	send(older, 1)
	st.SetProject("one", ProjectOptions{})
	if b, _ := json.Marshal(st); !strings.Contains(string(b), `"projects":{}`) {
		t.Fatal("cleared projects are left out")
	}
	send(st, 0)
}

// The user's own scripts replace the project's and wait for the same approval.
func TestProjectScriptsNeedTrust(t *testing.T) {
	a := invApp(t)
	root := projectRepo(t)
	w, err := a.CreateWorkspace(context.Background(), "p", root)
	if err != nil {
		t.Fatal(err)
	}
	env := func(s string) string {
		if runtime.GOOS == "windows" {
			return "%" + s + "%"
		}
		return "$" + s
	}
	set := func(edit func(*WorktreeDefaults)) {
		t.Helper()
		if err := a.EditWorktreeDefaults(root, edit); err != nil {
			t.Fatal(err)
		}
	}
	ran := func(name string) bool { _, err := os.Stat(filepath.Join(root, name)); return err == nil }
	if tr, err := a.ProjectTrust(root); err != nil || !tr.None {
		t.Fatal(tr, err)
	}
	set(func(d *WorktreeDefaults) {
		d.Setup = `echo yes > "` + env("ALCOVE_ROOT_PATH") + `/set-up"`
		d.Archive = `echo yes > "` + env("ALCOVE_ROOT_PATH") + `/archived"`
	})
	var review *WorktreeReview
	if _, err := a.PrepareDesktopWorktree(w, "chat-1", WorktreeDraft{}); !errors.As(err, &review) || !strings.Contains(review.Preview, "set-up") || ran("set-up") {
		t.Fatal("not reviewed first", err)
	}
	tr, err := a.ProjectTrust(root)
	if err != nil || tr.Review == nil {
		t.Fatal(tr, err)
	}
	if err := a.TrustWorktree(tr.Review); err != nil {
		t.Fatal(err)
	}
	info, err := a.PrepareDesktopWorktree(w, "chat-1", WorktreeDraft{})
	if err != nil || !ran("set-up") {
		t.Fatal(err)
	}
	// Changed, it is asked about again; taken back, too.
	set(func(d *WorktreeDefaults) { d.Setup += " " })
	if tr, _ = a.ProjectTrust(root); tr.Review == nil {
		t.Fatal("a changed script is still trusted")
	}
	if err := a.TrustWorktree(tr.Review); err != nil {
		t.Fatal(err)
	}
	if tr, _ = a.ProjectTrust(root); tr.Review != nil || tr.None {
		t.Fatal("not trusted")
	}
	if err := a.DistrustProject(root); err != nil {
		t.Fatal(err)
	}
	if tr, _ = a.ProjectTrust(root); tr.Review == nil {
		t.Fatal("still trusted")
	}
	// Left out altogether.
	set(func(d *WorktreeDefaults) { d.SkipSetup = true })
	if _, err := a.PrepareDesktopWorktree(w, "chat-2", WorktreeDraft{}); err != nil {
		t.Fatal(err)
	}
	// The archive script has its own approval, before the copy goes.
	task := &tasks.Task{ID: info.Name, Worktree: info}
	if err := a.Tasks.Put(w.ID, *task); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteTask(w, task, false); !errors.As(err, &review) || !review.Archive || ran("archived") {
		t.Fatal(err)
	}
	if err := a.TrustWorktree(review); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteTask(w, task, false); err != nil || !ran("archived") {
		t.Fatal(err)
	}
}

func TestProjectBaseAndPrefix(t *testing.T) {
	a := invApp(t)
	root := projectRepo(t)
	w, err := a.CreateWorkspace(context.Background(), "p", root)
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "branch", "stable")
	if err := a.EditWorktreeDefaults(root, func(d *WorktreeDefaults) { d.Base = "missing" }); err == nil {
		t.Fatal("a base that does not exist was saved")
	}
	if err := a.EditWorktreeDefaults(root, func(d *WorktreeDefaults) { d.Base, d.Prefix = "stable", "team/" }); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-qm", "later")
	info, err := a.PrepareDesktopWorktree(w, "chat-1", WorktreeDraft{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(info.Branch, "team/") || gitIn(t, info.Path, "rev-parse", "HEAD") != gitIn(t, root, "rev-parse", "stable") {
		t.Fatalf("%+v", info)
	}
}

// Alcove's own commits have the project's author and leave its hooks out, and
// nothing is written to the repository's configuration.
func TestProjectCommitAuthorAndHooks(t *testing.T) {
	a := invApp(t)
	root := projectRepo(t)
	ctx := context.Background()
	w, err := a.CreateWorkspace(ctx, "p", root)
	if err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{"pre-commit", "pre-merge-commit"} {
		if err := os.WriteFile(filepath.Join(root, ".git", "hooks", hook), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	config := gitIn(t, root, "config", "--local", "--list")
	o := ProjectOptions{AuthorName: "项目 作者", AuthorEmail: "project@example.invalid"}
	commit := func(file string) error {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		gitIn(t, root, "add", file)
		snap, err := gitops.Load(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		snap.Config = o.GitConfig()
		return snap.Execute(ctx, gitops.Request{Action: gitops.Commit, Message: file})
	}
	if commit("a") == nil {
		t.Fatal("the hook did not run")
	}
	o.SkipHooks = true
	if err := commit("b"); err != nil {
		t.Fatal(err)
	}
	const want = "项目 作者 <project@example.invalid> 项目 作者 <project@example.invalid>"
	if got := gitIn(t, root, "log", "-1", "--format=%an <%ae> %cn <%ce>"); got != want {
		t.Fatal(got)
	}

	// Merging a task's copy goes by the saved settings.
	st, _ := a.Settings()
	st.SetProject(w.ID, o)
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	info, err := a.PrepareDesktopWorktree(w, "chat-1", WorktreeDraft{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info.Path, "c"), []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := worktree.Merge(info, root, "c", a.projectOptions(w.ID).GitConfig()...); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, root, "log", "-1", "--format=%an <%ae> %cn <%ce>"); got != want {
		t.Fatal(got)
	}
	if got := gitIn(t, root, "config", "--local", "--list"); got != config {
		t.Fatal("the repository's configuration changed", got)
	}

	// Tasks and terminals commit as the author too.
	env, tuning, err := a.projectSecretLaunch(ctx, w.ID)
	if err != nil || !slices.Contains(env, "GIT_AUTHOR_NAME=项目 作者") || !slices.Contains(env, "GIT_COMMITTER_EMAIL=project@example.invalid") || tuning == "" {
		t.Fatal(env, tuning, err)
	}
	if env, tuning, err := a.projectSecretLaunch(ctx, "other"); err != nil || len(env) != 0 || tuning != "" {
		t.Fatal(env, tuning, err)
	}
}

func TestCheckCommitAuthor(t *testing.T) {
	for _, x := range []struct {
		name, email string
		ok          bool
	}{{"", "", true}, {"a", "a@b", true}, {"a", "", false}, {"", "a@b", false}, {"a<", "a@b", false}, {"a\nb", "a@b", false}, {"a", "a b@c", false}, {"a", "ab", false}} {
		if err := CheckCommitAuthor(x.name, x.email); (err == nil) != x.ok {
			t.Errorf("%q %q: %v", x.name, x.email, err)
		}
	}
}

func TestProjectKeepsCopies(t *testing.T) {
	r := SpaceRow{Active: time.Now().Add(-24 * time.Hour), Git: worktree.Space{Head: "commit", Merged: true}}
	rules := SpaceRules{Merged: true}
	if !r.Automatic(rules, time.Now()) {
		t.Fatal("not cleaned")
	}
	if r.Keep = true; r.Automatic(rules, time.Now()) {
		t.Fatal("cleaned although kept")
	}

	a := invApp(t)
	w, err := a.CreateWorkspace(context.Background(), "p", projectRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	info, err := a.PrepareDesktopWorktree(w, "chat-1", WorktreeDraft{})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "chat-1", Worktree: info}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.SetProject(w.ID, ProjectOptions{KeepCopies: true})
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	rows, err := a.WorkspaceSpace(context.Background())
	if err != nil || len(rows) != 1 || !rows[0].Keep {
		t.Fatalf("%+v %v", rows, err)
	}
}

// Nothing of a removed project is left, and nothing of another is lost.
func TestRemovedProjectLeavesNothing(t *testing.T) {
	a := invApp(t)
	ctx := context.Background()
	root := projectRepo(t)
	one, err := a.CreateWorkspace(ctx, "one", root)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	two, err := a.CreateWorkspace(ctx, "two", sub)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.SetProject(one.ID, ProjectOptions{Icon: "code"})
	st.SetProject(two.ID, ProjectOptions{Icon: "globe"})
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if err := a.AddMCPServer(MCPServer{Name: "srv", Type: MCPStdio, Command: "srv"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{one.ID, two.ID} {
		if err := a.SetMCPServerEnabled("", "srv", id, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, prefix := range []string{"x/", "y/"} { // the second leaves a .bak
		if err := a.EditWorktreeDefaults(root, func(d *WorktreeDefaults) { d.Prefix = prefix }); err != nil {
			t.Fatal(err)
		}
	}
	path := a.projectFile(root)
	gone := func(p string) bool { _, err := os.Stat(p); return os.IsNotExist(err) }

	if err := a.RemoveWorkspace(ctx, one.ID); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Settings()
	if len(st.Projects) != 1 || st.Project(two.ID).Icon != "globe" {
		t.Fatal(st.Projects)
	}
	f, err := a.readMCPFile()
	if err != nil || len(f.Servers) != 1 || !slices.Equal(f.Servers[0].Off, []string{two.ID}) {
		t.Fatalf("%+v %v", f.Servers, err)
	}
	if gone(path) {
		t.Fatal("the other workspace lost the repository's settings")
	}
	if err := a.RemoveWorkspace(ctx, two.ID); err != nil {
		t.Fatal(err)
	}
	if !gone(path) || !gone(path+".bak") {
		t.Fatal("the repository's settings are left")
	}
	if gone(sub) {
		t.Fatal("the folder was deleted")
	}
}

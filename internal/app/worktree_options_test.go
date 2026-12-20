package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func TestDesktopWorktreeTrustAndArchive(t *testing.T) {
	a := invApp(t)
	root := t.TempDir()
	w := &workspace.Workspace{ID: "local", Dir: root}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-qm", "initial"}} {
		if b, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "orca.yaml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	yaml := "scripts:\n  setup: echo yes > \"$ORCA_ROOT_PATH/set-up\"\n  archive: echo yes > \"$ALCOVE_ROOT_PATH/archived\"\n"
	if runtime.GOOS == "windows" {
		yaml = strings.NewReplacer("$ORCA_ROOT_PATH", "%ORCA_ROOT_PATH%", "$ALCOVE_ROOT_PATH", "%ALCOVE_ROOT_PATH%").Replace(yaml)
	}
	write(yaml)
	var review *WorktreeReview
	_, err := a.PrepareDesktopWorktree(w, "chat-1", WorktreeDraft{})
	if !errors.As(err, &review) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "set-up")); !os.IsNotExist(err) {
		t.Fatal("executed before review")
	}
	write(yaml + "# changed\n")
	if a.TrustWorktree(review) == nil {
		t.Fatal("trusted stale content")
	}
	_, err = a.PrepareDesktopWorktree(w, "chat-1", WorktreeDraft{})
	if !errors.As(err, &review) {
		t.Fatal(err)
	}
	if err := a.TrustWorktree(review); err != nil {
		t.Fatal(err)
	}
	info, err := a.PrepareDesktopWorktree(w, "chat-1", WorktreeDraft{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "set-up")); err != nil {
		t.Fatal(err)
	}
	task := &tasks.Task{ID: info.Name, Worktree: info}
	if err := a.Tasks.Put(w.ID, *task); err != nil {
		t.Fatal(err)
	}
	write(yaml + "# changed again\n")
	if err := a.DeleteTask(w, task, false); !errors.As(err, &review) || !review.Archive {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "archived")); !os.IsNotExist(err) {
		t.Fatal("archive ran early")
	}
	if err := a.TrustWorktree(review); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteTask(w, task, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "archived")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
		t.Fatal("not removed")
	}
}

func TestDesktopWorktreeDefaults(t *testing.T) {
	a := invApp(t)
	root := t.TempDir()
	path := a.projectFile(root)
	if err := fsutil.WriteFile(path, []byte(`{"future":42,"trusted":"previous"}`), 0600); err != nil {
		t.Fatal(err)
	}
	defaults := WorktreeDefaults{Auto: false, Prefix: "team/", Base: "main"}
	if err := a.SaveWorktreeDefaults(root, defaults, WorktreeDraft{}); err != nil {
		t.Fatal(err)
	}
	if d, err := a.WorktreeDefaults(root); err != nil || d != defaults {
		t.Fatal(d, err)
	}
	for _, name := range []string{path, path + ".bak"} {
		var data struct {
			Future  int
			Trusted string
		}
		if err := fsutil.ReadJSON(name, &data); err != nil || data.Future != 42 || data.Trusted != "previous" {
			t.Fatal(data, err)
		}
	}
}

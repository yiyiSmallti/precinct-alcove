package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func reviewGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatal(args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func reviewWrite(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopWorktreeCommitTrust(t *testing.T) {
	a := invApp(t)
	w, err := a.Workspaces.Create("trust", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := w.Dir
	reviewGit(t, root, "init", "-q")
	script, command, marker := "setup.sh", "bash setup.sh", "echo BAD > \"$ALCOVE_ROOT_PATH/ran\""
	if runtime.GOOS == "windows" {
		script, command, marker = "setup.cmd", "call setup.cmd", "echo BAD > \"%ALCOVE_ROOT_PATH%/ran\""
	}
	reviewWrite(t, root, "alcove.yaml", "scripts:\n  setup: "+command+"\n")
	reviewWrite(t, root, script, "echo ok\n")
	reviewGit(t, root, "add", ".")
	reviewGit(t, root, "commit", "-qm", "trusted")
	base := reviewGit(t, root, "rev-parse", "HEAD")
	var r *WorktreeReview
	if _, err := a.PrepareDesktopWorktree(w, "trusted", WorktreeDraft{}); !errors.As(err, &r) {
		t.Fatal(err)
	}
	if err := a.TrustWorktree(r); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PrepareDesktopWorktree(w, "trusted", WorktreeDraft{}); err != nil {
		t.Fatal(err)
	}
	reviewWrite(t, root, script, marker+"\n")
	reviewGit(t, root, "commit", "-qam", "PR changes script only")
	pr := reviewGit(t, root, "rev-parse", "HEAD")
	for i, ref := range []string{"HEAD", pr} {
		if i == 1 {
			reviewGit(t, root, "checkout", "-q", "--detach", base)
		}
		if info, err := a.PrepareDesktopWorktree(w, "pr", WorktreeDraft{Base: ref}); info != nil || !errors.As(err, &r) || !strings.Contains(r.Base, pr) {
			t.Fatal(info, err, r)
		}
		if _, err := os.Stat(filepath.Join(root, "ran")); !os.IsNotExist(err) {
			t.Fatal("unreviewed PR ran")
		}
	}
}

func TestDesktopWorkspaceRemovalReviewAllBeforeDelete(t *testing.T) {
	a := invApp(t)
	w, err := a.Workspaces.Create("remove", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reviewGit(t, w.Dir, "init", "-q")
	reviewGit(t, w.Dir, "commit", "-qm", "initial", "--allow-empty")
	var copies []*worktree.Info
	for _, id := range []string{"one", "two"} {
		info, err := a.PrepareDesktopWorktree(w, id, WorktreeDraft{})
		if err != nil {
			t.Fatal(err)
		}
		copies = append(copies, info)
		if err := a.Tasks.Put(w.ID, tasks.Task{ID: id, Worktree: info}); err != nil {
			t.Fatal(err)
		}
	}
	shared, err := a.PrepareDesktopWorktree(w, "three", WorktreeDraft{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"three", "shared"} {
		if err := a.Tasks.Put(w.ID, tasks.Task{ID: id, Worktree: shared}); err != nil {
			t.Fatal(err)
		}
	}
	cmd := "echo yes >> \"$ALCOVE_ROOT_PATH/archived\""
	if runtime.GOOS == "windows" {
		cmd = "echo yes >> \"%ALCOVE_ROOT_PATH%/archived\""
	}
	reviewWrite(t, w.Dir, "alcove.yaml", "scripts:\n  archive: "+cmd+"\n")
	ctx := context.Background()
	rows, err := a.WorkspaceSpaceFor(ctx, w.ID)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	for range copies {
		var review *WorktreeReview
		if err := a.RemoveWorkspaceReviewed(ctx, w.ID, rows); !errors.As(err, &review) || !review.Archive {
			t.Fatal(err)
		}
		if _, err := a.Workspaces.Find(w.ID); err != nil {
			t.Fatal(err)
		}
		if list, err := a.Tasks.List(w.ID); err != nil || len(list) != 4 {
			t.Fatal(list, err)
		}
		if _, err := os.Stat(filepath.Join(w.Dir, "archived")); !os.IsNotExist(err) {
			t.Fatal("premature archive")
		}
		for _, info := range copies {
			if _, err := os.Stat(info.Path); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.TrustWorktree(review); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.RemoveWorkspaceReviewed(ctx, w.ID, rows); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(w.Dir, "archived"))
	if err != nil || strings.Count(string(b), "yes") != 2 {
		t.Fatal(string(b), err)
	}
	for _, info := range copies {
		if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if name := reviewGit(t, w.Dir, "branch", "--list", info.Branch); name != "" {
			t.Fatal(name)
		}
	}
	if _, err := os.Stat(shared.Path); err != nil {
		t.Fatal("shared checkout not kept:", err)
	}
}

// Disk cleanup goes through the archive review too, and never unattended.
// A branch named by the user does not exclude a checkout from it.
func TestDesktopSpaceCleanupArchives(t *testing.T) {
	a, w := reviewApp(t)
	info, err := a.PrepareDesktopWorktree(w, "chat-one", WorktreeDraft{Branch: "feature/custom"})
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-72 * time.Hour)
	for _, p := range []string{filepath.Join(info.Path, ".git"), info.Path} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "chat-one", Worktree: info, CreatedAt: past, UpdatedAt: past}); err != nil {
		t.Fatal(err)
	}
	opts := DefaultSpaceOptions()
	opts.InactiveDays = 1
	if err := a.SaveSpaceOptions(opts); err != nil {
		t.Fatal(err)
	}
	scan := func() SpaceRow {
		t.Helper()
		rows, err := a.WorkspaceSpace(context.Background())
		if err != nil || len(rows) != 1 || rows[0].Block != "" || rows[0].Problem != "" {
			t.Fatal(rows, err)
		}
		return rows[0]
	}
	plain := scan()
	if plain.Archive || !plain.Automatic(opts.SpaceRules, time.Now()) {
		t.Fatalf("%+v", plain)
	}
	cmd := "echo yes >> \"$ALCOVE_ROOT_PATH/archived\""
	if runtime.GOOS == "windows" {
		cmd = "echo yes >> \"%ALCOVE_ROOT_PATH%/archived\""
	}
	reviewWrite(t, w.Dir, "alcove.yaml", "scripts:\n  archive: "+cmd+"\n")
	row := scan()
	if !row.Archive || row.Automatic(opts.SpaceRules, time.Now()) {
		t.Fatalf("%+v", row)
	}
	// The script appeared after the automatic scan.
	if _, err := a.cleanSpace(plain, true); err == nil || !strings.Contains(err.Error(), "归档脚本") {
		t.Fatal(err)
	}
	var review *WorktreeReview
	if _, err := a.CleanSpace(row, false); !errors.As(err, &review) || !review.Archive {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "archived")); !os.IsNotExist(err) {
		t.Fatal("premature archive")
	}
	if err := a.TrustWorktree(review); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CleanSpace(row, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "archived")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
		t.Fatal("not removed", err)
	}
}

func TestDesktopPendingCopyBlocksSharedRuntime(t *testing.T) {
	a := invApp(t)
	m := tasks.Task{ID: "chat-1", PendingWorktree: &worktree.Draft{Base: "pr", Branch: "test", Sparse: "one", Once: true}}
	if err := a.Tasks.Put("w", m); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.Put("w", tasks.Task{ID: m.ID}); err != nil {
		t.Fatal(err)
	}
	got, ok := a.Tasks.Get("w", m.ID)
	if !ok || got.PendingWorktree == nil || *got.PendingWorktree != *m.PendingWorktree {
		t.Fatal(got)
	}
	if _, err := a.OpenSessionRuntime(context.Background(), "w", m.ID, "index"); !errors.Is(err, errPendingCopy) {
		t.Fatal(err)
	}
	if _, err := a.OpenTaskRuntime(context.Background(), "w", &got); !errors.Is(err, errPendingCopy) {
		t.Fatal(err)
	}
}

// Merged commits with the approved commands are not asked about again; a
// commit only a pull request has still is.
func TestDesktopWorktreeTrustFollowsDefaultBranch(t *testing.T) {
	a := invApp(t)
	w, err := a.Workspaces.Create("merged", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := w.Dir
	reviewGit(t, root, "init", "-q")
	commit := func(name, data string) string {
		t.Helper()
		reviewWrite(t, root, name, data)
		reviewGit(t, root, "add", ".")
		reviewGit(t, root, "commit", "-qm", name)
		return reviewGit(t, root, "rev-parse", "HEAD")
	}
	commit("alcove.yaml", "scripts:\n  setup: echo ok\n")
	var r *WorktreeReview
	if _, err := a.PrepareDesktopWorktree(w, "first", WorktreeDraft{}); !errors.As(err, &r) {
		t.Fatal(err)
	}
	if err := a.TrustWorktree(r); err != nil {
		t.Fatal(err)
	}
	merged := commit("code", "merged")
	reviewGit(t, root, "update-ref", "refs/remotes/origin/main", merged)
	reviewGit(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if _, err := a.PrepareDesktopWorktree(w, "merged", WorktreeDraft{}); err != nil {
		t.Fatal("asked again about a merged commit:", err)
	}
	pr := commit("code", "pull request")
	if _, err := a.PrepareDesktopWorktree(w, "pr", WorktreeDraft{Base: pr}); !errors.As(err, &r) {
		t.Fatal("unmerged commit not reviewed:", err)
	}
	config := commit("alcove.yaml", "scripts:\n  setup: echo changed\n")
	reviewGit(t, root, "update-ref", "refs/remotes/origin/main", config)
	if _, err := a.PrepareDesktopWorktree(w, "config", WorktreeDraft{}); !errors.As(err, &r) {
		t.Fatal("changed commands not reviewed:", err)
	}
}

// A running archive script must not hold the lock other repositories' tasks
// need, and a task that takes the checkout meanwhile keeps it.
func TestDesktopArchiveReleasesWorktreeLock(t *testing.T) {
	a := invApp(t)
	w, err := a.Workspaces.Create("archive", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := w.Dir
	reviewGit(t, root, "init", "-q")
	reviewGit(t, root, "commit", "-qm", "initial", "--allow-empty")
	info, err := a.PrepareDesktopWorktree(w, "one", WorktreeDraft{})
	if err != nil {
		t.Fatal(err)
	}
	task := tasks.Task{ID: "one", Worktree: info}
	if err := a.Tasks.Put(w.ID, task); err != nil {
		t.Fatal(err)
	}
	cmd := `touch "$ALCOVE_ROOT_PATH/started"; while [ ! -e "$ALCOVE_ROOT_PATH/release" ]; do sleep 0.1; done`
	if runtime.GOOS == "windows" {
		cmd = "echo x> \"%ALCOVE_ROOT_PATH%\\started\"\n    :wait\n    ping -n 2 127.0.0.1 >nul\n    if not exist \"%ALCOVE_ROOT_PATH%\\release\" goto wait"
	}
	reviewWrite(t, root, "alcove.yaml", "scripts:\n  archive: |\n    "+cmd+"\n")
	var r *WorktreeReview
	if err := a.DeleteTask(w, &task, false); !errors.As(err, &r) {
		t.Fatal(err)
	}
	if err := a.TrustWorktree(r); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.DeleteTask(w, &task, false) }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(root, "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("archive did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	locked := a.wtMu.TryLock()
	if locked {
		err = a.Tasks.Put(w.ID, tasks.Task{ID: "two", Worktree: info})
		a.wtMu.Unlock()
	}
	reviewWrite(t, root, "release", "")
	if derr := <-done; derr != nil || err != nil {
		t.Fatal(derr, err)
	}
	if !locked {
		t.Fatal("archive held the worktree lock")
	}
	if _, err := os.Stat(info.Path); err != nil {
		t.Fatal("removed a checkout another task uses:", err)
	}
	if _, ok := a.Tasks.Get(w.ID, "one"); ok {
		t.Fatal("task not removed")
	}
}

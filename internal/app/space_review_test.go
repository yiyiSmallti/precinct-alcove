package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func reviewApp(t *testing.T) (*App, *workspace.Workspace) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := worktree.CreateProject(context.Background(), t.TempDir(), "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(context.Background(), "项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	return a, w
}

func reviewTask(t *testing.T, a *App, w *workspace.Workspace, id string, parent tasks.Ref) tasks.Task {
	t.Helper()
	wt, err := a.PrepareWorktree(w, id)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-72 * time.Hour)
	for _, path := range []string{filepath.Join(wt.Path, ".git"), wt.Path} {
		if err = os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
	task := tasks.Task{ID: id, Worktree: wt, CreatedAt: past, UpdatedAt: past, Placement: tasks.Placement{Parent: parent}}
	if err = a.Tasks.Put(w.ID, task); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestSpaceAttachmentUsesStricterPermission(t *testing.T) {
	a, w := reviewApp(t)
	parent, err := a.CreateWorkspace(context.Background(), "parent", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct{ def, parent, want string }{
		{permission.Ask, permission.Full, permission.Ask},
		{permission.ReadOnly, "", permission.ReadOnly},
		{permission.Workspace, permission.ReadOnly, permission.ReadOnly},
		{permission.Full, "", permission.Workspace},
	} {
		st := Settings{DefaultPermission: tc.def}
		if err = a.SaveSettings(st); err != nil {
			t.Fatal(err)
		}
		ref := tasks.Ref{Workspace: parent.ID, ID: fmt.Sprintf("chat-parent%d", i)}
		if err = a.Tasks.Put(parent.ID, tasks.Task{ID: ref.ID, Permission: tc.parent}); err != nil {
			t.Fatal(err)
		}
		child, err := a.AttachRepository(ref, w.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := a.Tasks.Get(w.ID, child.ID)
		if !ok || got.Permission != tc.want || child.Permission != tc.want {
			t.Fatalf("got %q want %q", got.Permission, tc.want)
		}
	}
}

func TestSpaceBatchRemovesEitherEndFirst(t *testing.T) {
	for _, first := range []string{"chat-parent", "chat-child"} {
		t.Run(first, func(t *testing.T) {
			a, w := reviewApp(t)
			p := reviewTask(t, a, w, "chat-parent", tasks.Ref{})
			reviewTask(t, a, w, "chat-child", tasks.Ref{Workspace: w.ID, ID: p.ID})
			rows, err := a.WorkspaceSpace(context.Background())
			if err != nil || len(rows) != 2 {
				t.Fatal(rows, err)
			}
			if rows[0].Ref.ID != first {
				rows[0], rows[1] = rows[1], rows[0]
			}
			for _, row := range rows {
				if _, err = a.CleanSpace(row, false); err != nil {
					t.Fatal(err)
				}
			}
			if list, err := a.Tasks.List(w.ID); err != nil || len(list) != 0 {
				t.Fatal(list, err)
			}
		})
	}
}

func TestSpaceWorkspaceRemovalRequiresMatchingReview(t *testing.T) {
	a, w := reviewApp(t)
	clean := reviewTask(t, a, w, "chat-clean", tasks.Ref{})
	changed := reviewTask(t, a, w, "chat-changed", tasks.Ref{})
	if err := os.WriteFile(filepath.Join(w.Dir, ".git", "info", "exclude"), []byte("personal\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := a.WorkspaceSpaceFor(context.Background(), w.ID)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	late := reviewTask(t, a, w, "chat-late", tasks.Ref{})
	path := filepath.Join(changed.Worktree.Path, "personal")
	if err = os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = a.RemoveWorkspaceReviewed(context.Background(), w.ID, rows); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(clean.Worktree.Path); !os.IsNotExist(err) {
		t.Fatalf("clean checkout remains: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal(err)
	}
	if _, err = os.Stat(late.Worktree.Path); err != nil {
		t.Fatal(err)
	}
}

func TestSpaceAutoProtectOpenPR(t *testing.T) {
	a, w := reviewApp(t)
	task := reviewTask(t, a, w, "chat-pr", tasks.Ref{})
	var state atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/version":
			fmt.Fprint(w, `{"version":"1.0"}`)
		case "/api/v1/repos/org/repo/pulls":
			if r.URL.Query().Get("state") != "open" {
				t.Errorf("query %s", r.URL)
			}
			switch state.Load() {
			case 0:
				fmt.Fprintf(w, `[{"number":1,"state":"open","head":{"ref":%q}}]`, task.Worktree.Branch)
			case 1:
				w.WriteHeader(503)
			default:
				fmt.Fprint(w, "[]")
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	if out, err := exec.Command("git", "-C", w.Dir, "remote", "add", "origin", srv.URL+"/org/repo.git").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	opts := DefaultSpaceOptions()
	opts.InactiveDays = 1
	if err := a.SaveSpaceOptions(opts); err != nil {
		t.Fatal(err)
	}
	rows, err := a.WorkspaceSpace(context.Background())
	if err != nil || len(rows) != 1 || !rows[0].Automatic(opts.SpaceRules, time.Now()) {
		t.Fatal(rows, err)
	}
	for i, msg := range []string{"开放", "无法核实"} {
		state.Store(int32(i))
		if _, err = a.CleanSpace(rows[0], true); err == nil || !strings.Contains(err.Error(), msg) {
			t.Fatal(i, err)
		}
		if _, err = os.Stat(task.Worktree.Path); err != nil {
			t.Fatal(err)
		}
	}
	state.Store(2)
	if _, err = a.CleanSpace(rows[0], true); err != nil {
		t.Fatal(err)
	}
}

func TestSpaceBatchRejectsChangedParent(t *testing.T) {
	a, w := reviewApp(t)
	for _, id := range []string{"old", "new"} {
		if err := a.Tasks.Put(w.ID, tasks.Task{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	reviewTask(t, a, w, "chat-child", tasks.Ref{Workspace: w.ID, ID: "old"})
	rows, err := a.WorkspaceSpace(context.Background())
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	next := tasks.Placement{Parent: tasks.Ref{Workspace: w.ID, ID: "new"}}
	if err = a.Tasks.Place(rows[0].Ref, next); err != nil {
		t.Fatal(err)
	}
	if _, err = a.CleanSpace(rows[0], false); err == nil {
		t.Fatal("new relationship accepted")
	}
}

func TestSpaceWorkspaceNoReviewKeepsCheckout(t *testing.T) {
	a, w := reviewApp(t)
	task := reviewTask(t, a, w, "chat-unreviewed", tasks.Ref{})
	if err := a.RemoveWorkspace(context.Background(), w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(task.Worktree.Path); err != nil {
		t.Fatal(err)
	}
}

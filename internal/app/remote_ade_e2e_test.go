//go:build e2e && !windows

package app

// ADR 0019 验收 1、3 and ADR 0018 验收 4 over the remote methods another
// device calls: the snapshot carries the panel's plugin rows; diff.get
// returns the worktree task's diff as the viewer reads it; review.send
// keeps two comments on two files and sends them to the task's runtime as
// one prompt, marking them sent; a sent comment whose lines changed reads
// as possibly handled; task.permission.set changes the task's tier; a
// read-only device may read diffs and comments but not send or press.
//
// Failure modes: panel rows missing from the snapshot; diff.get not the
// viewer's diff; comments sent one per prompt, or none; sent ones sent
// again; a read-only device able to change anything.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestRemotePanelDiffReview(t *testing.T) {
	work := t.TempDir()
	bin := filepath.Join(work, "fakeruntime")
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fakeruntime: %v\n%s", err, out)
	}
	log := filepath.Join(work, "runtime.log")
	a, err := New(Config{DataDir: filepath.Join(work, "data"), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", "")
	a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "fake", Title: "假", Plugin: "@precinct/e2e", Command: bin, Env: []string{"FAKE_RUNTIME_LOG=" + log}})
	repo := filepath.Join(work, "repo")
	os.MkdirAll(repo, 0o755)
	git := func(dir string, args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("one\ntwo\nthree\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "b.go"), []byte("x\n"), 0o644)
	git(repo, "init", "-q")
	git(repo, "add", ".")
	git(repo, "commit", "-qm", "init")
	w, err := a.Workspaces.Create("仓库", repo)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := a.PrepareWorktree(w, "chat-1")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	a.Tasks.Put(w.ID, tasks.Task{ID: "chat-1", Title: "改两处", Runtime: "fake", Worktree: wt, CreatedAt: now, UpdatedAt: now})
	os.WriteFile(filepath.Join(wt.Path, "a.go"), []byte("one\nTWO\nthree\n"), 0o644)
	os.WriteFile(filepath.Join(wt.Path, "b.go"), []byte("x\ny\n"), 0o644)
	a.upsertTask("@precinct/daily", sidecar.PanelTask{ID: "tk1", Title: "派单", State: "awaiting_start", Origin: "daily",
		Actions: []sidecar.PanelAction{{ID: "start", Label: "开工", Style: "primary"}}})

	full := mesh.TrustedPeer{DeviceID: "phone", DeviceName: "iPhone", Role: mesh.RoleFull}
	call := func(peer mesh.TrustedPeer, method string, params any) (any, error) {
		if peer.Role == mesh.RoleReadOnly && !mesh.IsReadOnlyMethod(method) {
			return nil, os.ErrPermission // what the mesh does before HandleRemoteRequest
		}
		b, _ := json.Marshal(params)
		return a.HandleRemoteRequest(context.Background(), peer, method, b)
	}
	snap, err := a.BuildSnapshot(mesh.RoleFull)
	if err != nil || len(snap.PanelTasks) != 1 || snap.PanelTasks[0].Plugin != "@precinct/daily" || snap.PanelTasks[0].Actions[0].ID != "start" {
		t.Fatalf("snapshot panel %v %+v", err, snap.PanelTasks)
	}
	// No sidecar runs here: the press reaches the plugin path and says so.
	if _, err := call(full, mesh.MethodTaskAction, mesh.TaskActionRequest{Plugin: "@precinct/daily", ID: "tk1", Action: "start"}); err == nil {
		t.Fatal("a press with no plugin running succeeded")
	}
	req := mesh.DiffRequest{WorkspaceID: w.ID, TaskID: "chat-1"}
	out, err := call(full, mesh.MethodDiffGet, req)
	if err != nil {
		t.Fatal(err)
	}
	diff := out.(*worktree.Diff)
	if len(diff.Files) != 2 {
		t.Fatalf("diff files %+v", diff.Files)
	}
	add := []review.Comment{{File: "a.go", From: 2, To: 2, Lines: []string{"+TWO"}, Text: "别全大写"}, {File: "b.go", From: 2, To: 2, Lines: []string{"+y"}, Text: "删掉"}}
	res, err := call(full, mesh.MethodReviewSend, mesh.ReviewSendRequest{DiffRequest: req, Add: add})
	if err != nil {
		t.Fatal(err)
	}
	cs := res.(map[string]any)["comments"].([]review.Comment)
	if len(cs) != 2 || !cs[0].Sent() || !cs[1].Sent() {
		t.Fatalf("comments %+v", cs)
	}
	b, _ := os.ReadFile(log)
	if n := strings.Count(string(b), "prompt chat-1"); n != 1 {
		t.Fatalf("%d prompts for two comments:\n%s", n, b)
	}
	// Sending again sends nothing: both went.
	call(full, mesh.MethodReviewSend, mesh.ReviewSendRequest{DiffRequest: req})
	if b, _ := os.ReadFile(log); strings.Count(string(b), "prompt chat-1") != 1 {
		t.Fatal("sent comments sent again")
	}
	os.WriteFile(filepath.Join(wt.Path, "a.go"), []byte("one\nTwo\nthree\n"), 0o644)
	listed, err := a.reviewList(context.Background(), req)
	if err != nil || !listed[0].Resolved || listed[1].Resolved {
		t.Fatalf("可能已处理 %v %+v", err, listed)
	}
	ro := mesh.TrustedPeer{DeviceID: "ipad", Role: mesh.RoleReadOnly}
	if _, err := call(ro, mesh.MethodReviewList, req); err != nil {
		t.Fatal("a read-only device cannot list comments:", err)
	}
	for _, m := range []string{mesh.MethodReviewSend, mesh.MethodTaskAction, mesh.MethodTaskPermissionSet} {
		if _, err := call(ro, m, req); err == nil {
			t.Fatalf("a read-only device called %s", m)
		}
	}
	if _, err := call(full, mesh.MethodTaskPermissionSet, mesh.TaskPermissionRequest{WorkspaceID: w.ID, TaskID: "chat-1", Permission: permission.Ask}); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Tasks.Get(w.ID, "chat-1"); got.Permission != permission.Ask {
		t.Fatalf("tier %q", got.Permission)
	}
}

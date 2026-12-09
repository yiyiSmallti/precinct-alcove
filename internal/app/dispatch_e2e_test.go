//go:build e2e && !windows

package app

// ADR 0019 验收 6: two paired Alcoves; A hands a plugin's task to B. B
// refuses while 接受别的设备派来的任务 is off; once on, B runs it in its own
// workspace of the same repository (matched by git remote), A's follow-up
// goes to B, and A hears each turn's end with B's reply. A device without
// the repository refuses.
//
// Failure modes: B runs it while the switch is off; it runs in A's
// workspace, or a workspace of another repository; the follow-up runs on A;
// the turn's end never comes back.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestDispatchToAnotherDevice(t *testing.T) {
	work := t.TempDir()
	bin := filepath.Join(work, "fakeruntime")
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo := func(dir, remote string) string {
		os.MkdirAll(dir, 0o755)
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", remote}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"}} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		return dir
	}
	ctx := context.Background()
	var wsA string
	open := func(name string, confirm bool) *App {
		cfg := Config{DataDir: filepath.Join(work, name), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "127.0.0.1:0"}
		if confirm {
			cfg.ConfirmTask = func(context.Context, string, sidecar.TaskRequest) (string, bool) { return wsA, true }
		}
		a, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		a.Mesh.Configure(ctx, true, "")
		return a
	}
	A, B := open("a", true), open("b", false)
	w, err := A.Workspaces.Create("应用", repo(filepath.Join(work, "a-app"), "git@github.com:acme/app.git"))
	if err != nil {
		t.Fatal(err)
	}
	wsA = w.ID
	B.Workspaces.Create("别的", repo(filepath.Join(work, "b-other"), "https://github.com/acme/other"))
	wb, _ := B.Workspaces.Create("应用", repo(filepath.Join(work, "b-app"), "https://github.com/acme/app"))
	log := filepath.Join(work, "b-runtime.log")
	B.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", "")
	B.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "fake", Title: "假", Plugin: "@precinct/e2e", Command: bin,
		Env: []string{"FAKE_RUNTIME_LOG=" + log, "FAKE_RUNTIME_BUSY_MS=200"}})
	code, _, err := B.Mesh.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, err = A.Mesh.PairWithCode(pctx, code)
	cancel()
	if err != nil {
		t.Fatal("pair:", err)
	}
	req := sidecar.TaskRequest{ID: "t1", Title: "修登录页", Prompt: "修一下", Executor: "fake", Device: B.Identity.ID}
	if res, err := A.startTask(ctx, "@precinct/daily", req); err != nil || res.Accepted || !strings.Contains(res.Reason, "没有打开") {
		t.Fatalf("switch off: %+v %v", res, err)
	}
	st, _ := B.Settings()
	st.AcceptRemoteTasks = true
	B.SaveSettings(st)
	res, err := A.startTask(ctx, "@precinct/daily", req)
	if err != nil || !res.Accepted || res.WorkspaceID != wsA {
		t.Fatalf("dispatch: %+v %v", res, err)
	}
	sid := res.SessionID
	A.dispatch.mu.Lock()
	remote := A.dispatch.out[sid].remoteSID
	A.dispatch.mu.Unlock()
	if remote == sid || !strings.Contains(remote, dispatchTag(A.Identity.ID)) {
		t.Fatalf("the task's id on B is not namespaced by A: %q", remote)
	}
	if _, ok := B.Tasks.Get(wb.ID, remote); !ok {
		t.Fatal("B has no task in its workspace of the same repository")
	}
	if _, ok := A.Tasks.Get(wsA, sid); ok {
		t.Fatal("A recorded the task as its own")
	}
	got, err := B.waitDispatched(ctx, mesh.DispatchWaitRequest{WorkspaceID: wb.ID, SessionID: remote})
	if err != nil || got.Error != "" {
		t.Fatalf("wait on B: %+v %v", got, err)
	}
	// A follow-up from the plugin on A runs on B.
	if _, err := A.promptForPlugin(ctx, "@precinct/daily", wsA, sid, "再改改"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		b, _ := os.ReadFile(log)
		if strings.Count(string(b), "prompt "+remote) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow-up never reached B:\n%s", b)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Another plugin cannot reach the handed-over task.
	if _, err := A.promptForPlugin(ctx, "@precinct/other", wsA, sid, "hi"); err == nil {
		t.Fatal("another plugin prompted the handed-over task")
	}
	// A plugin naming a personal workspace still has the user pick it.
	if res, _ := A.startTask(ctx, "@precinct/daily", sidecar.TaskRequest{ID: "t3", Title: "x", Prompt: "x", Executor: "fake", Device: B.Identity.ID, WorkspaceID: "no-such"}); !res.Accepted || res.WorkspaceID != wsA {
		t.Fatalf("named workspace: %+v", res)
	}
	if normRemote("git@Host:/srv/git/Project.git") == normRemote("git@host:/srv/git/project.git") || normRemote("git@GitHub.com:a/b.git") != normRemote("https://github.com/a/b") {
		t.Fatal("remote normalization")
	}
	// A device without the repository refuses.
	req2 := sidecar.TaskRequest{ID: "t2", Title: "x", Prompt: "x", Executor: "fake", Device: B.Identity.ID}
	os.RemoveAll(filepath.Join(work, "b-app", ".git"))
	if res, _ := A.startTask(ctx, "@precinct/daily", req2); res.Accepted || !strings.Contains(res.Reason, "没有这个仓库") {
		t.Fatalf("no repository on B: %+v", res)
	}
}

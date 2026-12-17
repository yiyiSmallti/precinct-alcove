//go:build e2e

// End-to-end checks for ADE worktree tasks (Charter ADR 0008, SPEC 3.1
// 「ADE 增量·进程键与 worktree」, M6 block 1): on-demand git worktrees for
// tasks, the (profile, cwd, kind, worktree) runtime key, dependency links
// and .env copies, host-side merge/discard, and the executor git-writable
// environment. Same environment as runtime_test.go. Writes
// e2e/report/worktree.md.
//
// Ways this can fail, each checked below:
//  1. Two worktree tasks of one workspace share one process or one
//     directory, so their writes mix or one never runs concurrently;
//  2. node_modules is copied instead of linked (or the link is followed on
//     removal, deleting the real dependency directory), .env is missing or
//     linked rather than copied, or the symlinks dirty git status;
//  3. A merge conflict loses MERGE_HEAD before review, omits the path,
//     or an explicit abort fails to restore the workspace;
//  4. Deleting a merged task leaves the worktree or its branch behind, or
//     deleting an unmerged one succeeds without discard;
//  5. A non-git workspace silently gets a worktree task;
//  6. An app restart loses the task's worktree, resuming in the workspace;
//  7. A plugin-runtime process in a worktree misses
//     ALCOVE_WORKTREE_GIT_WRITABLE, or one without a worktree gets it.
package e2e

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func gitOut(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOut(t, dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v (%s)", strings.Join(args, " "), err, out)
	}
	return out
}

func TestWorktree(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	if real, err := filepath.EvalSymlinks(work); err == nil {
		work = real
	}
	r := &report{t: t, title: "ADE worktree 任务 e2e（ADR 0008 · M6 block 1）", file: "worktree.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	// The workspace is a git repository with an ignored dependency
	// directory and an ignored .env.
	wsDir := filepath.Join(work, "repo")
	os.MkdirAll(filepath.Join(wsDir, "node_modules", "pkg"), 0o755)
	os.WriteFile(filepath.Join(wsDir, "node_modules", "pkg", "index.js"), []byte("module.exports=1\n"), 0o644)
	os.MkdirAll(filepath.Join(wsDir, "pkg", "node_modules", "pkg2"), 0o755)
	os.WriteFile(filepath.Join(wsDir, "pkg", "node_modules", "pkg2", "index.js"), []byte("module.exports=2\n"), 0o644)
	os.WriteFile(filepath.Join(wsDir, "pkg", "keep.txt"), []byte("tracked\n"), 0o644)
	os.WriteFile(filepath.Join(wsDir, ".env"), []byte("SECRET=x\n"), 0o600)
	os.WriteFile(filepath.Join(wsDir, "file.txt"), []byte("base\n"), 0o644)
	os.WriteFile(filepath.Join(wsDir, ".gitignore"), []byte("node_modules/\n.env\n"), 0o644)
	mustGit(t, wsDir, "init")
	mustGit(t, wsDir, "-c", "user.email=t@t", "-c", "user.name=t", "add", ".gitignore", "file.txt", "pkg/keep.txt")
	mustGit(t, wsDir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-m", "init")

	secrets := &memSecrets{m: map[string][]byte{}}
	newApp := func() (*app.App, error) {
		pub, _, _ := ed25519.GenerateKey(nil)
		a := testApp(t, work, app.Config{
			TrustedKeys: []ed25519.PublicKey{pub}, Secrets: secrets,
			Answerer: &scriptedAnswerer{outcome: "allowed-once"}, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}},
		})
		return a, a.Start(ctx)
	}
	a, err := newApp()
	r.step("首次启动", err, "")
	if err != nil {
		return
	}
	closeStartup := true
	defer func() {
		if closeStartup {
			a.Close()
		}
	}()

	model, err := fakemodel.Start(1)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	if _, err = a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-wt", ""); err != nil {
		t.Fatal(err)
	}

	w, err := a.CreateWorkspace(ctx, "仓库", wsDir)
	r.step("在 git 仓库上建工作区", err, "")
	if err != nil {
		return
	}

	// Two worktree tasks.
	mkTask := func(id string) (tasks.Task, error) {
		wt, err := a.PrepareWorktree(w, id)
		if err != nil {
			return tasks.Task{}, err
		}
		tk := tasks.Task{ID: id, Runtime: alrt.KindIndex, Title: "任务 " + id, Worktree: wt, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
		return tk, a.Tasks.Put(w.ID, tk)
	}
	run := fmt.Sprint(time.Now().UnixNano())
	id1, id2 := "chat-wt1-"+run, "chat-wt2-"+run
	tk1, err1 := mkTask(id1)
	// tk1 linked both dependency directories. Removing one from the
	// repository before tk2 is created makes their link sets differ; the
	// managed exclude block must union, not replace, or tk1's status
	// stops being clean.
	os.RemoveAll(filepath.Join(wsDir, "pkg", "node_modules"))
	tk2, err2 := mkTask(id2)
	err = err1
	if err == nil {
		err = err2
	}
	r.step("两个任务各自建 worktree（分支 alcove/<task id>）", err, "")
	if err != nil {
		return
	}

	// (b) Dependency layout right after creation, before any task writes.
	err = nil
	if lerr := linksTo(filepath.Join(tk1.Worktree.Path, "node_modules"), filepath.Join(wsDir, "node_modules")); lerr != nil {
		err = fmt.Errorf("node_modules is not a link to the real one: %v", lerr)
	}
	if err == nil {
		var st os.FileInfo
		st, err = os.Stat(filepath.Join(tk1.Worktree.Path, "node_modules", "pkg", "index.js"))
		if err == nil && st.IsDir() {
			err = errors.New("node_modules content missing")
		}
	}
	if err == nil {
		b, e := os.ReadFile(filepath.Join(tk1.Worktree.Path, ".env"))
		if e != nil || string(b) != "SECRET=x\n" {
			err = fmt.Errorf(".env not copied: %v %q", e, b)
		} else if li, _ := os.Lstat(filepath.Join(tk1.Worktree.Path, ".env")); li.Mode()&os.ModeSymlink != 0 {
			err = errors.New(".env must be copied, not linked")
		}
	}
	if err == nil {
		out, e := gitOut(t, tk1.Worktree.Path, "status", "--porcelain")
		if e != nil || out != "" {
			err = fmt.Errorf("worktree not clean: %q %v", out, e)
		}
	}
	r.step("node_modules 是指向真目录的链接、.env 是拷贝、git status 干净", err, "")
	if err != nil {
		return
	}
	err = nil
	for _, tk := range []tasks.Task{tk1, tk2} {
		out, e := gitOut(t, tk.Worktree.Path, "status", "--porcelain")
		if e != nil || out != "" {
			err = fmt.Errorf("%s not clean: %q %v", tk.ID, out, e)
		}
	}
	r.step("链接集合不同的两个 worktree 都保持 git status 干净（exclude 取并集）", err, "")
	if err != nil {
		return
	}

	// (a) Both runtimes launch and run concurrently in their own worktree.
	p1, err1 := a.OpenTaskRuntime(ctx, w.ID, &tk1)
	p2, err2 := a.OpenTaskRuntime(ctx, w.ID, &tk2)
	err = err1
	if err == nil {
		err = err2
	}
	if err == nil && p1.ID == p2.ID {
		err = errors.New("both tasks share one runtime process")
	}
	if err == nil {
		names := map[string]bool{}
		for _, inf := range a.Runtimes.List() {
			if inf.Worktree != "" {
				names[inf.Worktree] = true
			}
		}
		if !names[tk1.Worktree.Name] || !names[tk2.Worktree.Name] {
			err = fmt.Errorf("runtime list misses worktrees: %v", names)
		}
	}
	if err == nil && !strings.HasPrefix(p1.Spec.Dir, tk1.Worktree.Path) {
		err = fmt.Errorf("process dir %s not in worktree %s", p1.Spec.Dir, tk1.Worktree.Path)
	}
	r.step("两个 worktree 任务各起一个进程（并发），进程目录在各自 worktree", err, "")
	if err != nil {
		return
	}

	err1, err2 = turn(ctx, p1, id1), turn(ctx, p2, id2)
	err = err1
	if err == nil {
		err = err2
	}
	if err == nil {
		if _, e := os.Stat(filepath.Join(tk1.Worktree.Path, "hello.txt")); e != nil {
			err = fmt.Errorf("task 1 did not write in its worktree: %v", e)
		}
	}
	if err == nil {
		if _, e := os.Stat(filepath.Join(tk2.Worktree.Path, "hello.txt")); e != nil {
			err = fmt.Errorf("task 2 did not write in its worktree: %v", e)
		}
	}
	if err == nil {
		if _, e := os.Stat(filepath.Join(wsDir, "hello.txt")); e == nil {
			err = errors.New("workspace folder got hello.txt")
		} else {
			err = nil
		}
	}
	r.step("两个任务各自在自己的 worktree 写文件，工作区目录不变", err, "")

	// A plain task shares the workspace runtime: deleting it must not
	// stop the process another plain task is using.
	plain1 := tasks.Task{ID: "chat-plain1-" + run, Runtime: alrt.KindIndex, Title: "plain1", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	plain2 := tasks.Task{ID: "chat-plain2-" + run, Runtime: alrt.KindIndex, Title: "plain2", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	err = a.Tasks.Put(w.ID, plain1)
	if err == nil {
		err = a.Tasks.Put(w.ID, plain2)
	}
	var shared *alrt.Process
	if err == nil {
		shared, err = a.OpenWorkspaceRuntime(ctx, w.ID, alrt.KindIndex)
	}
	if err == nil {
		err = a.DeleteTask(w, &plain1, false)
	}
	if err == nil {
		cur := a.Runtimes.Get(alrt.Key{Profile: w.Profile, Cwd: w.Dir, Kind: alrt.KindIndex})
		if cur == nil {
			err = errors.New("shared runtime stopped by a plain task's delete")
		} else if cur.ID != shared.ID {
			err = errors.New("shared runtime restarted by a plain task's delete")
		}
	}
	if err == nil {
		err = a.DeleteTask(w, &plain2, false)
	}
	r.step("删除普通任务不动工作区共享运行时（同一进程）", err, "")
	if err != nil {
		return
	}

	// (f) Restart: the task keeps its worktree and resumes in that dir.
	a.Close()
	closeStartup = false
	a2, err := newApp()
	if err == nil {
		defer a2.Close()
	}
	a = a2
	r.step("重启应用", err, "")
	if err != nil {
		return
	}
	got, ok := a.Tasks.Get(w.ID, id1)
	err = nil
	if !ok || got.Worktree == nil {
		err = errors.New("task lost its worktree record")
	}
	if err == nil {
		p1x, e := a.OpenTaskRuntime(ctx, w.ID, &got)
		if e != nil {
			err = e
		} else if !strings.HasPrefix(p1x.Spec.Dir, got.Worktree.Path) {
			err = fmt.Errorf("resumed in %s, not the worktree", p1x.Spec.Dir)
		}
	}
	r.step("重启后任务保留 worktree，运行时在该目录恢复", err, "")

	// (c) Merge task 1: its file and the merge commit reach the workspace.
	err = a.MergeTask(w, &got)
	if err == nil {
		if _, e := os.Stat(filepath.Join(wsDir, "hello.txt")); e != nil {
			err = fmt.Errorf("hello.txt not merged: %v", e)
		}
	}
	if err == nil {
		log := mustGit(t, wsDir, "log", "--oneline", "--grep", "合并 Alcove 任务")
		if log == "" {
			err = errors.New("no merge commit")
		}
	}
	r.step("合并任务 1：文件与合并提交进入工作区", err, "")
	if err != nil {
		return
	}

	// Conflicting edits on file.txt: workspace commits one side, task 2's
	// worktree has the other uncommitted (the merge commits it first).
	os.WriteFile(filepath.Join(wsDir, "file.txt"), []byte("base\nworkspace\n"), 0o644)
	mustGit(t, wsDir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-am", "workspace edit")
	os.WriteFile(filepath.Join(tk2.Worktree.Path, "file.txt"), []byte("base\ntask2\n"), 0o644)
	got2, _ := a.Tasks.Get(w.ID, id2)
	err = a.MergeTask(w, &got2)
	if err == nil {
		err = errors.New("conflicting merge was not refused")
	} else if !strings.Contains(err.Error(), "file.txt") {
		err = fmt.Errorf("refusal does not name file.txt: %v", err)
	} else {
		err = nil
	}
	if err == nil {
		state, e := worktree.InspectConflicts(wsDir, nil)
		switch {
		case e != nil:
			err = e
		case state.Operation != "merge" || len(state.Files) != 1 || state.Files[0].Path != "file.txt":
			err = fmt.Errorf("missing paused merge: %+v", state)
		default:
			err = state.Finish(true)
		}
	}
	if err == nil {
		out, _ := gitOut(t, wsDir, "status", "--porcelain")
		if out != "" {
			err = fmt.Errorf("workspace not clean after abort: %q", out)
		}
	}
	r.step("任务 2 冲突：列出 file.txt 并保留合并现场，手动中止后工作区干净", err, "")
	if err != nil {
		return
	}

	// (d) Delete the merged task: worktree and branch go, the real
	// node_modules stays.
	err = a.DeleteTask(w, &got, false)
	if err == nil {
		if _, e := os.Stat(got.Worktree.Path); !os.IsNotExist(e) {
			err = errors.New("worktree directory still there")
		}
	}
	if err == nil {
		if out := mustGit(t, wsDir, "branch", "--list", "alcove/"+id1); out != "" {
			err = errors.New("branch still there")
		}
	}
	if err == nil {
		if _, e := os.Stat(filepath.Join(wsDir, "node_modules", "pkg", "index.js")); e != nil {
			err = fmt.Errorf("real node_modules damaged: %v", e)
		}
	}
	r.step("删除已合并任务：worktree 与分支移除，真 node_modules 完好", err, "")

	// The unmerged one is refused; discard removes it.
	err = a.DeleteTask(w, &got2, false)
	if err == nil {
		err = errors.New("unmerged task deleted without discard")
	} else if !strings.Contains(err.Error(), "没合并") {
		err = fmt.Errorf("wrong refusal: %v", err)
	} else {
		err = nil
	}
	if err == nil {
		err = a.DeleteTask(w, &got2, true)
	}
	if err == nil {
		if _, e := os.Stat(got2.Worktree.Path); !os.IsNotExist(e) {
			err = errors.New("discarded worktree still there")
		}
	}
	r.step("未合并任务删除被拒（未合并），丢弃改动后删除成功", err, "")

	// (e) A non-git workspace cannot grow a worktree task.
	plain := filepath.Join(work, "plain")
	os.MkdirAll(plain, 0o755)
	w2, err := a.CreateWorkspace(ctx, "非git", plain)
	if err == nil {
		_, err = a.PrepareWorktree(w2, "chat-plain-"+run)
		if err == nil {
			err = errors.New("worktree created outside a repository")
		} else {
			err = nil
		}
	}
	r.step("非 git 工作区：worktree 任务创建报错", err, "")

	// (g) A plugin runtime in a worktree gets ALCOVE_WORKTREE_GIT_WRITABLE
	// with the five git paths; one without a worktree does not.
	fakeBin := filepath.Join(work, "fakeruntime")
	if runtime.GOOS == "windows" {
		fakeBin += ".exe"
	}
	build := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime")
	build.Dir = "."
	out, berr := build.CombinedOutput()
	err = berr
	if err != nil {
		err = fmt.Errorf("%v: %s", err, out)
	}
	if err == nil {
		err = a.Runtimes.RegisterProvider(alrt.ProviderSpec{
			Kind: "fake", Title: "假运行时", Plugin: "@precinct/e2e",
			Command: fakeBin,
			Env:     []string{"FAKE_RUNTIME_ENV_DUMP=" + filepath.Join(work, "fakeenv.txt")},
		})
	}
	var tk3 tasks.Task
	if err == nil {
		wt3, e := a.PrepareWorktree(w, "chat-fake-"+run)
		if e != nil {
			err = e
		} else {
			tk3 = tasks.Task{ID: "chat-fake-" + run, Title: "fake", Runtime: "fake", Worktree: wt3, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
			err = a.Tasks.Put(w.ID, tk3)
		}
	}
	if err == nil {
		var p3 *alrt.Process
		p3, err = a.OpenTaskRuntime(ctx, w.ID, &tk3)
		if err == nil {
			joined := ""
			for _, kv := range p3.Spec.Env {
				if strings.HasPrefix(kv, "ALCOVE_WORKTREE_GIT_WRITABLE=") {
					joined = strings.TrimPrefix(kv, "ALCOVE_WORKTREE_GIT_WRITABLE=")
				}
			}
			parts := strings.Split(joined, string(os.PathListSeparator))
			if len(parts) != 5 {
				err = fmt.Errorf("want 5 writable paths, got %d (%q)", len(parts), joined)
			} else {
				for _, want := range []string{"objects", filepath.Join("refs", "heads", "alcove"), filepath.Join("logs", "refs", "heads", "alcove"), "worktrees", "packed-refs.lock"} {
					found := false
					for _, pt := range parts {
						if strings.Contains(pt, want) {
							found = true
						}
					}
					if !found {
						err = fmt.Errorf("missing writable path *%s in %v", want, parts)
					}
				}
			}
		}
	}
	if err == nil {
		tk4 := tasks.Task{ID: "chat-fakeplain-" + run, Title: "fake4", Runtime: "fake", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
		if e := a.Tasks.Put(w.ID, tk4); e != nil {
			err = e
		} else {
			var p4 *alrt.Process
			p4, err = a.OpenTaskRuntime(ctx, w.ID, &tk4)
			if err == nil {
				for _, kv := range p4.Spec.Env {
					if strings.HasPrefix(kv, "ALCOVE_WORKTREE_GIT_WRITABLE=") {
						err = errors.New("non-worktree runtime got ALCOVE_WORKTREE_GIT_WRITABLE")
					}
				}
			}
		}
	}
	r.step("插件运行时：worktree 进程拿到 5 条 git 可写路径，无 worktree 的没有", err, "")
}

// linksTo reports whether link is a directory link to target: a symlink, or
// on Windows the junction mklink /J makes, which Go reports as irregular.
func linksTo(link, target string) error {
	st, err := os.Lstat(link)
	if err != nil {
		return err
	}
	junction := runtime.GOOS == "windows" && st.Mode()&os.ModeIrregular != 0
	if st.Mode()&os.ModeSymlink == 0 && !junction {
		return fmt.Errorf("%s is not a link: %v", link, st.Mode())
	}
	dest, err := os.Readlink(link)
	if err != nil {
		return err
	}
	got, err := os.Stat(dest)
	if err != nil {
		return err
	}
	want, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !os.SameFile(got, want) {
		return fmt.Errorf("%s links to %s, want %s", link, dest, target)
	}
	return nil
}

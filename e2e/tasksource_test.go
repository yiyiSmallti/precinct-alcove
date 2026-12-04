//go:build e2e

// End-to-end checks for the task panel and task_source (SPEC 3.2/3.4, ADR
// 0008, M6 block 2): capability gating, upsert validation and ordering,
// onTaskEdit feedback, offline greying and restart re-push, task.start's
// executor/worktree/reuseOf, the FIFO queue, and the approval inbox labels.
// Writes e2e/report/tasksource.md.
//
// Ways this can fail:
//
//	A1  tasks.upsert without the task_source capability is not refused with
//	    -32030
//	A2  a parent and two children do not appear in the panel model in order
//	A3  invalid state, unknown parent or five actions are not refused -32602
//	A4  a panel button click does not reach the plugin as onTaskEdit{action}
//	A5  an executor change on an editable task does not reach the plugin as
//	    onTaskEdit{executor}
//	A6  an accepted edit without a following upsert is not flagged timed out
//	A7  a stopped sidecar's tasks are not greyed offline; a restarted one
//	    does not drop its tasks until re-pushed
//	A8  task.start with an unregistered executor is not refused without
//	    asking the user
//	A9  task.start on a registered runtime does not run the task on it
//	A10 reuseOf does not skip the confirmation
//	A11 two task.starts of one worktree name do not share the worktree, or
//	    the second prompt is not held until the first goes idle
//	A12 a non-git workspace does not run the tasks in the workspace dir,
//	    FIFO
//	A13 approvals of two runtimes do not both appear in 等你处理 labelled
//	    with the task title, executor and worktree branch
//	A14 two concurrent task.starts of one worktree name do not share one
//	    worktree, or one of them is refused
//	A15 a worktree whose grants were evicted is not reused by name
//	A16 a merge runs while another executor of the worktree is busy
//	A17 a deleted task's queued prompt still runs
//	A18 a queued task whose executor went away is never reported
//	A19 an edit confirmed by an upsert before its answer is flagged
//	    unconfirmed
//	A20 tasks re-pushed right after hello are dropped by the handshake
//	A21 closing Alcove starts a queued task
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

func TestTaskSource(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	if real, err := filepath.EvalSymlinks(work); err == nil {
		work = real
	}
	base := testCLI(t, work)
	ver, _ := base.Version(ctx)
	r := &report{t: t, title: "task_source 与任务面板 e2e（ADR 0008 · M6 block 2）", file: "tasksource.md"}
	defer r.write(fmt.Sprintf("dsh %s · %s/%s · %s", ver, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	bridgeTgz, err := packDir(filepath.Join("..", "bridge"), work)
	if err != nil {
		t.Fatal(err)
	}

	// A git workspace and a non-git one.
	repoDir := filepath.Join(work, "repo")
	os.MkdirAll(repoDir, 0o755)
	os.WriteFile(filepath.Join(repoDir, "file.txt"), []byte("base\n"), 0o644)
	mustGit(t, repoDir, "init")
	mustGit(t, repoDir, "-c", "user.email=t@t", "-c", "user.name=t", "add", ".")
	mustGit(t, repoDir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-m", "init")
	plainDir := filepath.Join(work, "plain")
	os.MkdirAll(plainDir, 0o755)

	cmdDir := filepath.Join(work, "cmds")
	os.MkdirAll(cmdDir, 0o755)
	editFile := filepath.Join(work, "edit.json")
	os.WriteFile(editFile, []byte(`{"accepted":true}`), 0o644)

	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	sh := shell.New(nil)
	pub, priv, _ := ed25519.GenerateKey(nil)

	var wsRepo, wsPlain, wsSecondRepo string
	var confirmMu sync.Mutex
	confirms := 0
	a, err := app.New(app.Config{
		DataDir: filepath.Join(work, "data"), AlcoveVersion: "0.1.0",
		Node: base.Node, DSHBin: base.Bin, ToolDirs: base.ToolDirs, BridgeTgz: bridgeTgz,
		TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		Answerer: sh, SidecarUI: rec,
		TaskEditTimeout: 1500 * time.Millisecond,
		TaskGrants:      4, // later starts outlive their grants (A15)
		ConfirmTask: func(_ context.Context, _ string, req sidecar.TaskRequest) (string, bool) {
			if strings.Contains(req.Title, "并发") {
				time.Sleep(120 * time.Millisecond) // widen the overlap of the two starts
			}
			confirmMu.Lock()
			confirms++
			confirmMu.Unlock()
			if req.Title == "second repo" {
				return wsSecondRepo, true
			}
			if strings.Contains(req.Title, "nongit") {
				return wsPlain, true
			}
			return wsRepo, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sh.App = a
	a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Backoff = 100 * time.Millisecond
	a.Sidecars.Env = []string{
		"ALCOVE_NODE=" + base.Node,
		"FAKE_PLUGIN_CMDDIR=" + cmdDir,
		"FAKE_PLUGIN_EDIT_FILE=" + editFile,
	}
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	model, err := fakemodel.Start(2)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	if _, err = a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-ts", ""); err != nil {
		t.Fatal(err)
	}

	wr, err := a.CreateWorkspace(ctx, "仓库", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	wsRepo = wr.ID
	wp, err := a.CreateWorkspace(ctx, "非git", plainDir)
	if err != nil {
		t.Fatal(err)
	}
	wsPlain = wp.ID

	// The fakeruntime binary, registered as a runtime provider.
	fakeBin := filepath.Join(work, "fakeruntime")
	if runtime.GOOS == "windows" {
		fakeBin += ".exe"
	}
	build := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime")
	build.Dir = "."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	fakeLog := filepath.Join(work, "fakeruntime.log")
	if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{
		Kind: "fake", Title: "假运行时", Plugin: "@precinct/e2e",
		Command: fakeBin,
		Env:     []string{"FAKE_RUNTIME_LOG=" + fakeLog, "FAKE_RUNTIME_BUSY_MS=1200"},
	}); err != nil {
		t.Fatal(err)
	}
	// A second executor of the same binary: tasks of one worktree may use
	// different executors (A16, A18).
	if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{
		Kind: "fakeq", Title: "假运行时二", Plugin: "@precinct/e2e",
		Command: fakeBin,
		Env:     []string{"FAKE_RUNTIME_LOG=" + fakeLog, "FAKE_RUNTIME_BUSY_MS=1200", "FAKE_RUNTIME_STATUS=1"},
	}); err != nil {
		t.Fatal(err)
	}

	fakePluginBin := buildFakePlugin(t, work)
	sign := func(tgz string) {
		sg, err := sig.Sign(tgz, priv)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(tgz+".sig", []byte(sg), 0o644)
	}
	install := func(version string, caps []any) error {
		tgz := pack(t, work, version, fakePluginBin, func(pj map[string]any) {
			al := pj["alcove"].(map[string]any)
			al["capabilities"] = caps
			al["ui"] = []any{}
			al["sidecar"] = map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"}
		})
		sign(tgz)
		plan, err := a.Plugins.Prepare(ctx, tgz)
		if err != nil {
			return err
		}
		if !plan.OK() {
			return fmt.Errorf("problems: %v", plan.Problems)
		}
		_, err = a.InstallPlugin(ctx, plan)
		return err
	}

	// waitLog waits for a plugin log line with the prefix.
	waitLog := func(prefix string, d time.Duration) error {
		for deadline := time.Now().Add(d); ; time.Sleep(30 * time.Millisecond) {
			if l, ok := rec.has(prefix); ok {
				_ = l
				return nil
			}
			if time.Now().After(deadline) {
				rec.mu.Lock()
				all := strings.Join(rec.logs, "\n")
				rec.mu.Unlock()
				return fmt.Errorf("no log %q in %s; logs:\n%s", prefix, d, all)
			}
		}
	}
	getLog := func(prefix string) (string, bool) { return rec.has(prefix) }

	// cmd drops one command file for the plugin.
	cmdN := 0
	cmd := func(method string, params any) string {
		cmdN++
		b, _ := json.Marshal(params)
		body, _ := json.Marshal(map[string]any{"method": method, "params": json.RawMessage(b)})
		name := fmt.Sprintf("%02d", cmdN)
		os.WriteFile(filepath.Join(cmdDir, name+".json"), body, 0o644)
		return name
	}

	// v1 without task_source.
	err = install("1.0.0", []any{"workspace_task"})
	r.step("安装不带 task_source 的插件", err, "")
	if err != nil {
		return
	}
	if err = waitLog("calls done", 15*time.Second); err != nil {
		r.step("边车就绪", err, "")
		return
	}
	n1 := cmd("tasks.upsert", map[string]any{"id": "x1", "title": "不应该成功", "state": "proposed", "origin": "e2e"})
	err = waitLog("cmd "+n1+" ", 10*time.Second)
	if err == nil {
		l, _ := getLog("cmd " + n1 + " ")
		if !strings.Contains(l, "err -32030") {
			err = fmt.Errorf("want -32030, got %q", l)
		}
	}
	r.step("无 task_source 的 tasks.upsert 回 -32030（A1）", err, "")
	if err != nil {
		return
	}

	// Reinstall with the capability.
	if err = a.UninstallPlugin(ctx, e2ePlugin); err != nil {
		r.step("卸载 v1", err, "")
		return
	}
	err = install("1.0.1", []any{"workspace_task", "task_source"})
	if err == nil {
		err = waitLog("calls done", 15*time.Second)
	}
	r.step("改装带 task_source 的插件并就绪", err, "")
	if err != nil {
		return
	}

	// (A2) A parent and two children, the children in reverse order.
	cmd("tasks.upsert", map[string]any{"id": "p", "title": "父任务", "state": "planning", "origin": "e2e", "editable": true})
	cmd("tasks.upsert", map[string]any{"id": "c2", "parentId": "p", "title": "子二", "state": "proposed", "origin": "e2e", "order": 2})
	cmd("tasks.upsert", map[string]any{"id": "c1", "parentId": "p", "title": "子一", "state": "proposed", "origin": "e2e", "order": 1, "editable": true})
	err = waitLog("cmd "+fmt.Sprintf("%02d", cmdN)+" ok", 10*time.Second)
	if err == nil {
		err = waitLog("cmd 0"+strconv.Itoa(cmdN-2)+" ok", 5*time.Second) // all flushed in order anyway
	}
	if err == nil {
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(30 * time.Millisecond) {
			ts := a.PanelTasks()
			if len(ts) == 3 {
				if ts[0].ID == "p" && ts[1].ID == "c1" && ts[2].ID == "c2" {
					break
				}
				err = fmt.Errorf("order %q %q %q", ts[0].ID, ts[1].ID, ts[2].ID)
				break
			}
			if time.Now().After(deadline) {
				err = fmt.Errorf("panel holds %d tasks, want 3", len(ts))
				break
			}
		}
	}
	r.step("父任务与两个子任务按 order 出现在面板模型（A2）", err, "")
	if err != nil {
		return
	}

	// (A3) Validation.
	bad1 := cmd("tasks.upsert", map[string]any{"id": "badstate", "title": "x", "state": "bogus", "origin": "e2e"})
	bad2 := cmd("tasks.upsert", map[string]any{"id": "orphan", "parentId": "nothere", "title": "x", "state": "proposed", "origin": "e2e"})
	bad3 := cmd("tasks.upsert", map[string]any{"id": "manyact", "title": "x", "state": "proposed", "origin": "e2e", "actions": []any{
		map[string]any{"id": "a1", "label": "1"}, map[string]any{"id": "a2", "label": "2"}, map[string]any{"id": "a3", "label": "3"}, map[string]any{"id": "a4", "label": "4"}, map[string]any{"id": "a5", "label": "5"},
	}})
	err = waitLog("cmd "+bad3+" ", 10*time.Second)
	if err == nil {
		for _, n := range []string{bad1, bad2, bad3} {
			l, ok := getLog("cmd " + n + " ")
			if !ok || !strings.Contains(l, "err -32602") {
				err = fmt.Errorf("cmd %s: want -32602, got %q", n, l)
			}
		}
	}
	r.step("非法 state、未知父任务、五个按钮都回 -32602（A3）", err, "")

	// (A4/A5) Give the parent a button, then click it and change the child's
	// executor through the shell model, as the panel does.
	cmd("tasks.upsert", map[string]any{"id": "p", "title": "父任务", "state": "planning", "origin": "e2e", "editable": true,
		"actions": []any{map[string]any{"id": "go", "label": "开工", "style": "primary"}}})
	err = waitLog("cmd "+fmt.Sprintf("%02d", cmdN)+" ok", 10*time.Second)
	if err == nil {
		sh.PanelActionClick(e2ePlugin, "p", "go")
		err = waitLog("taskEdit ", 10*time.Second)
	}
	if err == nil {
		found := false
		rec.mu.Lock()
		for _, l := range rec.logs {
			if strings.HasPrefix(l, "taskEdit ") && strings.Contains(l, `"action":"go"`) {
				found = true
			}
		}
		rec.mu.Unlock()
		if !found {
			err = fmt.Errorf("no taskEdit with action go; logs: %s", func() string { rec.mu.Lock(); defer rec.mu.Unlock(); return strings.Join(rec.logs, " | ") }())
		}
	}
	r.step("点按钮：onTaskEdit{action} 到达插件（A4）", err, "")

	if err == nil {
		err = nil
		sh.PanelExecutorChange(e2ePlugin, "c1", "fake")
		err2 := waitLog("taskEdit ", 10*time.Second)
		_ = err2
		found := false
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(30 * time.Millisecond) {
			rec.mu.Lock()
			for _, l := range rec.logs {
				if strings.HasPrefix(l, "taskEdit ") && strings.Contains(l, `"executor":"fake"`) {
					found = true
				}
			}
			rec.mu.Unlock()
			if found || time.Now().After(deadline) {
				break
			}
		}
		if !found {
			err = fmt.Errorf("no taskEdit with executor fake")
		}
	}
	r.step("改执行者：onTaskEdit{executor} 到达插件（A5）", err, "")

	// (A6) The edits were accepted but no upsert follows: after the timeout
	// the tasks are flagged 引擎尚未确认.
	err = nil
	for deadline := time.Now().Add(6 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		timedOut := 0
		for _, pt := range a.PanelTasks() {
			if pt.EditTimedOut {
				timedOut++
			}
		}
		if timedOut >= 2 {
			break
		}
		if time.Now().After(deadline) {
			err = fmt.Errorf("%d tasks timed out, want >=2", timedOut)
			break
		}
	}
	r.step("已提交而无 upsert：超时后标「引擎尚未确认这项改动」（A6）", err, "")

	// (A7) Stop the sidecar: tasks grey offline. Restart: tasks dropped,
	// visible again only after re-push.
	err = a.Sidecars.Stop(ctx, e2ePlugin)
	if err == nil {
		time.Sleep(300 * time.Millisecond)
		ts := a.PanelTasks()
		if len(ts) == 0 {
			err = fmt.Errorf("no panel tasks while stopped")
		} else {
			for _, pt := range ts {
				if !pt.Offline {
					err = fmt.Errorf("task %s not offline", pt.ID)
				}
			}
		}
	}
	r.step("边车停止：任务置灰「来源离线」（A7 前半）", err, "")
	err = a.RestartPlugin(ctx, e2ePlugin)
	if err == nil {
		err = waitLog("calls done", 15*time.Second)
	}
	if err == nil {
		if n := len(a.PanelTasks()); n != 0 {
			err = fmt.Errorf("panel holds %d tasks after handshake, want 0", n)
		}
	}
	r.step("边车重启：握手后旧任务被丢弃（A7 后半）", err, "")
	if err == nil {
		cmd("tasks.upsert", map[string]any{"id": "p", "title": "父任务", "state": "planning", "origin": "e2e"})
		err = waitLog("cmd "+fmt.Sprintf("%02d", cmdN)+" ok", 10*time.Second)
		if err == nil {
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(30 * time.Millisecond) {
				if len(a.PanelTasks()) == 1 {
					break
				}
				if time.Now().After(deadline) {
					err = fmt.Errorf("re-pushed task not on panel")
					break
				}
			}
		}
		r.step("重推后任务回到面板（A7 后半）", err, "")
	}

	// (A8) Unregistered executor: refused without asking.
	confirmMu.Lock()
	before := confirms
	confirmMu.Unlock()
	nu := cmd("task.start", map[string]any{"id": "t-unreg", "title": "未登记执行者", "prompt": "hi", "executor": "nosuch"})
	err = waitLog("cmd "+nu+" ok ", 10*time.Second)
	if err == nil {
		l, _ := getLog("cmd " + nu + " ok ")
		if !strings.Contains(l, "未登记") {
			err = fmt.Errorf("no 未登记 in %q", l)
		}
		if strings.Contains(l, `"accepted":true`) {
			err = fmt.Errorf("unregistered executor accepted: %q", l)
		}
		confirmMu.Lock()
		if confirms != before {
			err = fmt.Errorf("the user was asked")
		}
		confirmMu.Unlock()
	}
	r.step("未登记执行者：accepted:false 且不问用户（A8）", err, "")

	// (A9/A10) Registered executor runs the task; reuseOf skips the card.
	confirmMu.Lock()
	before = confirms
	confirmMu.Unlock()
	ns1 := cmd("task.start", map[string]any{"id": "t1", "title": "在 fake 上跑", "prompt": "first-prompt", "executor": "fake"})
	err = waitLog("cmd "+ns1+" ok ", 15*time.Second)
	if err == nil {
		l, _ := getLog("cmd " + ns1 + " ok ")
		if !strings.Contains(l, `"accepted":true`) {
			err = fmt.Errorf("not accepted: %q", l)
		}
		confirmMu.Lock()
		if confirms != before+1 {
			err = fmt.Errorf("confirmations %d -> %d, want exactly one", before, confirms)
		}
		confirmMu.Unlock()
	}
	if err == nil {
		err = nil
		for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			b, _ := os.ReadFile(fakeLog)
			if strings.Contains(string(b), "first-prompt") {
				break
			}
			if time.Now().After(deadline) {
				err = fmt.Errorf("fakeruntime never got the prompt; log %q", b)
				break
			}
		}
	}
	r.step("已登记执行者：任务在 fake 运行时上跑起来（A9）", err, "")

	if err == nil {
		err = nil
		confirmMu.Lock()
		before = confirms
		confirmMu.Unlock()
		ns2 := cmd("task.start", map[string]any{"id": "t2", "title": "复用确认", "prompt": "second-prompt", "executor": "fake", "reuseOf": "t1"})
		err = waitLog("cmd "+ns2+" ok ", 15*time.Second)
		if err == nil {
			l, _ := getLog("cmd " + ns2 + " ok ")
			if !strings.Contains(l, `"accepted":true`) {
				err = fmt.Errorf("not accepted: %q", l)
			}
			confirmMu.Lock()
			if confirms != before {
				err = fmt.Errorf("reuseOf still asked the user")
			}
			confirmMu.Unlock()
		}
		r.step("reuseOf 跳过确认卡（A10）", err, "")
	}

	// (A11) Two tasks of one worktree name share the worktree; the second
	// prompt waits for the first to go idle.
	os.Remove(fakeLog)
	nw1 := cmd("task.start", map[string]any{"id": "w1", "title": "worktree 一", "prompt": "wt-one", "executor": "fake", "worktree": "feat-x"})
	err = waitLog("cmd "+nw1+" ok ", 15*time.Second)
	if err == nil {
		nw2 := cmd("task.start", map[string]any{"id": "w2", "title": "worktree 二", "prompt": "wt-two", "executor": "fake", "worktree": "feat-x"})
		err = waitLog("cmd "+nw2+" ok ", 15*time.Second)
		if err == nil {
			l1, _ := getLog("cmd " + nw1 + " ok ")
			l2, _ := getLog("cmd " + nw2 + " ok ")
			path1, path2 := jsonField(l1, "worktreePath"), jsonField(l2, "worktreePath")
			if path1 == "" || path1 != path2 {
				err = fmt.Errorf("worktree paths %q vs %q", path1, path2)
			}
			if !strings.Contains(l1, `"branch":"alcove/precinct-alcove-e2e--feat-x"`) {
				err = fmt.Errorf("no branch in %q", l1)
			}
		}
	}
	if err == nil {
		err = nil
		t1s, t2s := int64(0), int64(0)
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			b, _ := os.ReadFile(fakeLog)
			for _, line := range strings.Split(string(b), "\n") {
				f := strings.Fields(line)
				if len(f) >= 3 && f[0] == "prompt" {
					ns, _ := strconv.ParseInt(f[2], 10, 64)
					if strings.Contains(line, "wt-one") {
						t1s = ns
					}
					if strings.Contains(line, "wt-two") {
						t2s = ns
					}
				}
			}
			if t1s != 0 && t2s != 0 {
				break
			}
			if time.Now().After(deadline) {
				err = fmt.Errorf("prompts missing in fakeruntime log")
				break
			}
		}
		if err == nil && t2s-t1s < 1000*int64(time.Millisecond) {
			err = fmt.Errorf("second prompt started %d ms after the first, want >= 1000 (busy 1200)", (t2s-t1s)/int64(time.Millisecond))
		}
	}
	r.step("同名 worktree：同一路径、第二个提示等第一个空闲（A11）", err, "")
	if err != nil {
		return
	}

	// (A14) Two concurrent task.starts of one worktree name share the one
	// worktree, both accepted.
	nc := "00"
	cmdN++
	nc = fmt.Sprintf("%02d", cmdN)
	body, _ := json.Marshal(map[string]any{"parallel": []any{
		map[string]any{"method": "task.start", "params": map[string]any{"id": "cc1", "title": "并发一", "prompt": "cc-one", "executor": "fake", "worktree": "feat-c"}},
		map[string]any{"method": "task.start", "params": map[string]any{"id": "cc2", "title": "并发二", "prompt": "cc-two", "executor": "fake", "worktree": "feat-c"}},
	}})
	os.WriteFile(filepath.Join(cmdDir, nc+".json"), body, 0o644)
	err = waitLog("cmd "+nc+".0 ", 15*time.Second)
	if err == nil {
		err = waitLog("cmd "+nc+".1 ", 15*time.Second)
	}
	if err == nil {
		l0, _ := getLog("cmd " + nc + ".0 ")
		l1, _ := getLog("cmd " + nc + ".1 ")
		for i, l := range []string{l0, l1} {
			if !strings.Contains(l, `"accepted":true`) {
				err = fmt.Errorf("start %d not accepted: %q", i, l)
			}
		}
		if err == nil {
			p0, p1 := jsonField(l0, "worktreePath"), jsonField(l1, "worktreePath")
			if p0 == "" || p0 != p1 {
				err = fmt.Errorf("concurrent worktree paths %q vs %q", p0, p1)
			}
		}
	}
	r.step("并发的两个同名 task.start：都被接受、同一 worktree 路径（A14）", err, "")

	// (A12) Non-git workspace: no worktree, FIFO in the workspace dir.
	os.Remove(fakeLog)
	nn1 := cmd("task.start", map[string]any{"id": "n1", "title": "nongit 一", "prompt": "ng-one", "executor": "fake", "worktree": "whatever"})
	err = waitLog("cmd "+nn1+" ok ", 15*time.Second)
	if err == nil {
		l, _ := getLog("cmd " + nn1 + " ok ")
		if strings.Contains(l, "worktreePath") {
			err = fmt.Errorf("non-git task got a worktree: %q", l)
		}
		nn2 := cmd("task.start", map[string]any{"id": "n2", "title": "nongit 二", "prompt": "ng-two", "executor": "fake", "worktree": "whatever"})
		err = waitLog("cmd "+nn2+" ok ", 15*time.Second)
	}
	if err == nil {
		err = nil
		t1s, t2s := int64(0), int64(0)
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			b, _ := os.ReadFile(fakeLog)
			for _, line := range strings.Split(string(b), "\n") {
				f := strings.Fields(line)
				if len(f) >= 3 && f[0] == "prompt" {
					ns, _ := strconv.ParseInt(f[2], 10, 64)
					if strings.Contains(line, "ng-one") {
						t1s = ns
					}
					if strings.Contains(line, "ng-two") {
						t2s = ns
					}
				}
			}
			if t1s != 0 && t2s != 0 {
				break
			}
			if time.Now().After(deadline) {
				err = fmt.Errorf("non-git prompts missing in fakeruntime log: %v", func() string { b, _ := os.ReadFile(fakeLog); return string(b) }())
				break
			}
		}
		if err == nil && t2s-t1s < 1000*int64(time.Millisecond) {
			err = fmt.Errorf("non-git second prompt started %d ms after the first, want FIFO", (t2s-t1s)/int64(time.Millisecond))
		}
	}
	r.step("非 git 工作区：跑在工作区目录、FIFO 排队（A12）", err, "")
	if err != nil {
		return
	}

	// (A13) Pending approvals of two runtime processes (the worktree
	// task's own dsh process and the shared workspace one) both appear in
	// 等你处理, labelled with the task title and the worktree branch. The
	// bridge calls the answerer's Approve with exactly these arguments;
	// here the test calls that entry point directly, the answerer being
	// the real shell.
	// Personal workspaces default to Index now (ADR 0009); these two are dsh tasks on purpose.
	if st, serr := a.Settings(); serr == nil {
		st.DefaultRuntime = alrt.KindDSH
		if serr = a.SaveSettings(st); serr != nil {
			t.Fatal(serr)
		}
	} else {
		t.Fatal(serr)
	}
	nd1 := cmd("task.start", map[string]any{"id": "d1", "title": "dsh 带 worktree", "prompt": "write something", "worktree": "dshwt"})
	err = waitLog("cmd "+nd1+" ok ", 20*time.Second)
	nd2 := cmd("task.start", map[string]any{"id": "d2", "title": "dsh 不带 worktree", "prompt": "write more"})
	if err == nil {
		err = waitLog("cmd "+nd2+" ok ", 20*time.Second)
	}
	if err != nil {
		r.step("两个 dsh 任务启动", err, "")
		return
	}
	tt := ui.NewTester(sh.View, 1280, 1600)
	sh.Load()
	tt.Frame() // layout must exist before the tester can aim a click
	tt.Advance(time.Second)
	tt.Frame()
	see := func(cond func() bool, d time.Duration) error {
		for deadline := time.Now().Add(d); ; time.Sleep(20 * time.Millisecond) {
			tt.Frame()
			if cond() {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("not seen in %s; on screen: %s", d, strings.Join(tt.Texts(), " | "))
			}
		}
	}
	// Wait for both runtime processes of the repo workspace, then ask
	// through the shell as the bridge would.
	type rtTarget struct{ id, session string }
	targets := map[string]string{} // runtime id -> session
	sid1 := app.TaskSessionID(e2ePlugin, "d1")
	sid2 := app.TaskSessionID(e2ePlugin, "d2")
	err = nil
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		targets = map[string]string{}
		for _, info := range a.RunningRuntimes() {
			if info.Key.Cwd != repoDir {
				continue
			}
			if info.Key.Worktree != "" {
				targets[info.ID] = sid1
			} else {
				targets[info.ID] = sid2
			}
		}
		if len(targets) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			err = fmt.Errorf("want 2 runtime processes of the repo workspace, got %d", len(targets))
			break
		}
	}
	if err == nil {
		for rtID, sid := range targets {
			go func(rtID, sid string) {
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				sh.Approve(ctx, rtID, alrt.ApprovalRequest{RequestID: "r-" + rtID, SessionID: sid, ToolName: "bash", Reason: "run echo"})
			}(rtID, sid)
		}
	}
	if err == nil {
		err = tt.Click("等你处理")
		tt.Frame()
		tt.Frame()
	}
	if err == nil {
		// The click targets the row's label; if the first match misses the
		// row, click the badge count's row by its position instead.
		if !tt.HasText("没有要你处理的事") {
			tt.Frame()
		}
		err = see(func() bool {
			return tt.HasText("dsh 带 worktree") && tt.HasText("dsh 不带 worktree") && tt.HasText("alcove/precinct-alcove-e2e--dshwt")
		}, 20*time.Second)
		if err != nil {
			// Diagnose: did the page navigate at all?
			tt.Frame()
			err = fmt.Errorf("%v; navigated=%v", err, tt.HasText("打开任务") || tt.HasText("没有要你处理的事"))
		}
	}
	r.step("两个运行时进程的审批都在「等你处理」，标任务标题与 worktree 分支（A13）", err, "")

	sharedOK := t.Run("shared worktree lifecycle", func(t *testing.T) {
		task := func(id string) tasks.Task {
			t.Helper()
			meta, ok := a.Tasks.Get(wsRepo, app.TaskSessionID(e2ePlugin, id))
			if !ok || meta.Worktree == nil {
				t.Fatalf("missing worktree on %s", id)
			}
			return meta
		}
		start := func(id, title string) string {
			t.Helper()
			n := cmd("task.start", map[string]any{"id": id, "title": title, "executor": "fake", "worktree": "feat-x", "prompt": id})
			prefix := "cmd " + n + " ok "
			if err := waitLog(prefix, 15*time.Second); err != nil {
				t.Fatal(err)
			}
			line, _ := getLog(prefix)
			path := jsonField(line, "worktreePath")
			if path == "" {
				t.Fatal(line)
			}
			return path
		}
		first, second := task("w1"), task("w2")
		path := first.Worktree.Path
		if err := os.WriteFile(filepath.Join(path, "keep.txt"), []byte("shared"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := a.DeleteTask(wr, &first, true); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(path, "keep.txt")); err != nil || string(data) != "shared" {
			t.Fatalf("discard removed the second task's edits: %v", err)
		}

		dir := filepath.Join(work, "second-repo")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		mustGit(t, dir, "init")
		mustGit(t, dir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "--allow-empty", "-m", "base")
		w, err := a.CreateWorkspace(ctx, "第二个仓库", dir)
		if err != nil {
			t.Fatal(err)
		}
		confirmMu.Lock()
		wsSecondRepo = w.ID
		confirmMu.Unlock()
		if other := start("other-repo", "second repo"); other == path {
			t.Fatalf("workspaces share checkout %s", path)
		}

		if err := a.DeleteTask(wr, &second, true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("last discard left checkout: %v", err)
		}
		path = start("recreate", "重新建树")
		mustGit(t, path, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "--allow-empty", "-m", "preserved commit")
		head := mustGit(t, path, "rev-parse", "HEAD")
		// The folder goes while its task is idle: Windows cannot delete a
		// running process's working directory.
		for _, k := range a.Runtimes.Keys() {
			if k.Worktree == filepath.Base(path) {
				a.Runtimes.Stop(k)
			}
		}
		if err := removeAllRetry(path); err != nil {
			t.Fatal(err)
		}
		path = start("reattach", "恢复分支")
		if got := mustGit(t, path, "rev-parse", "HEAD"); got != head {
			t.Fatalf("restored %s, want %s", got, head)
		}
	})
	if !sharedOK {
		err = fmt.Errorf("shared worktree lifecycle failed")
	} else {
		err = nil
	}
	r.step("共享 worktree 保留改动、跨工作区隔离、丢弃后重建、目录丢失后恢复原提交", err, "")

	sid := func(id string) string { return app.TaskSessionID(e2ePlugin, id) }
	idle := func(id string, d time.Duration) (string, error) {
		for deadline := time.Now().Add(d); ; time.Sleep(30 * time.Millisecond) {
			rec.mu.Lock()
			for _, l := range rec.logs {
				if strings.HasPrefix(l, "sessionIdle ") && strings.Contains(l, `"sessionId":"`+sid(id)+`"`) {
					rec.mu.Unlock()
					return l, nil
				}
			}
			rec.mu.Unlock()
			if time.Now().After(deadline) {
				return "", fmt.Errorf("no sessionIdle for %s in %s", id, d)
			}
		}
	}
	prompted := func(text string) bool {
		b, _ := os.ReadFile(fakeLog)
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "prompt ") && strings.Contains(line, text) {
				return true
			}
		}
		return false
	}
	waitPrompted := func(text string) error {
		for deadline := time.Now().Add(10 * time.Second); !prompted(text); time.Sleep(30 * time.Millisecond) {
			if time.Now().After(deadline) {
				return fmt.Errorf("prompt %q never reached the runtime", text)
			}
		}
		return nil
	}
	startOK := func(params map[string]any) (string, error) {
		n := cmd("task.start", params)
		if err := waitLog("cmd "+n+" ", 15*time.Second); err != nil {
			return "", err
		}
		l, _ := getLog("cmd " + n + " ")
		if !strings.Contains(l, `"accepted":true`) {
			return l, fmt.Errorf("not accepted: %q", l)
		}
		return l, nil
	}
	panelTask := func(id string) (app.PanelTask, bool) {
		for _, pt := range a.PanelTasks() {
			if pt.ID == id {
				return pt, true
			}
		}
		return app.PanelTask{}, false
	}

	// (A19) The plugin confirms an edit with an upsert before answering it.
	cmd("tasks.upsert", map[string]any{"id": "e1", "title": "待确认", "state": "proposed", "origin": "e2e", "editable": true})
	err = waitLog("cmd "+fmt.Sprintf("%02d", cmdN)+" ok", 10*time.Second)
	if err == nil {
		os.WriteFile(editFile, []byte(`{"accepted":true,"upsert":{"id":"e1","title":"已确认","state":"proposed","origin":"e2e","editable":true}}`), 0o644)
		err = a.EditPanelTask(ctx, e2ePlugin, "e1", map[string]any{"title": "已确认"})
		os.WriteFile(editFile, []byte(`{"accepted":true}`), 0o644)
	}
	if err == nil {
		time.Sleep(2 * time.Second) // past TaskEditTimeout
		pt, ok := panelTask("e1")
		if !ok || pt.Title != "已确认" || pt.PendingEdit || pt.EditTimedOut {
			err = fmt.Errorf("e1 found=%v title=%q pending=%v timedOut=%v", ok, pt.Title, pt.PendingEdit, pt.EditTimedOut)
		}
	}
	r.step("插件先 upsert 确认再答应改动：不标「引擎尚未确认」（A19）", err, "")

	// (A20) Tasks re-pushed right after hello survive the handshake's
	// cleanup, however long it takes.
	onHandshake := a.Sidecars.OnHandshake
	a.Sidecars.OnHandshake = func(name string) {
		time.Sleep(300 * time.Millisecond)
		onHandshake(name)
	}
	calls, _ := json.Marshal([]any{map[string]any{"method": "tasks.upsert", "params": map[string]any{"id": "hs", "title": "握手后重推", "state": "proposed", "origin": "e2e"}}})
	a.Sidecars.Env = append(a.Sidecars.Env, "FAKE_PLUGIN_CALLS="+string(calls))
	err = a.Sidecars.Stop(ctx, e2ePlugin)
	if err == nil {
		err = a.RestartPlugin(ctx, e2ePlugin)
	}
	if err == nil {
		err = fmt.Errorf("re-pushed task not on the panel after the handshake")
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if _, ok := panelTask("hs"); ok {
				err = nil
				break
			}
		}
	}
	a.Sidecars.OnHandshake = onHandshake
	r.step("握手刚结束就重推的任务不被握手清理丢掉（A20）", err, "")

	// (A15) Grants are capped (4 here): a worktree whose grants are gone is
	// still found by its task record.
	err = nil
	cc, ok := a.Tasks.Get(wsRepo, sid("cc1"))
	if !ok || cc.Worktree == nil {
		err = fmt.Errorf("cc1 has no worktree record")
	}
	if err == nil {
		var l string
		if l, err = startOK(map[string]any{"id": "cc3", "title": "淘汰后复用", "prompt": "cc-three", "executor": "fake", "worktree": "feat-c"}); err == nil && jsonField(l, "worktreePath") != cc.Worktree.Path {
			err = fmt.Errorf("feat-c at %q, want %q", jsonField(l, "worktreePath"), cc.Worktree.Path)
		}
	}
	if err == nil {
		_, err = idle("cc3", 15*time.Second)
	}
	r.step("授权记录被淘汰后，同名 worktree 仍按任务记录复用（A15）", err, "")

	// (A16) A merge waits for every executor of the worktree.
	_, err = startOK(map[string]any{"id": "m1", "title": "合并一", "prompt": "m-one", "executor": "fake", "worktree": "feat-m"})
	if err == nil {
		_, err = idle("m1", 15*time.Second)
	}
	if err == nil {
		_, err = startOK(map[string]any{"id": "m2", "title": "合并二", "prompt": "m-two", "executor": "fakeq", "worktree": "feat-m"})
	}
	if err == nil {
		err = waitPrompted("m-two")
		time.Sleep(200 * time.Millisecond) // its session.status follows the log line
	}
	if err == nil {
		m1, _ := a.Tasks.Get(wsRepo, sid("m1"))
		if merr := a.MergeTask(wr, &m1); merr == nil || !strings.Contains(merr.Error(), "还在运行") {
			err = fmt.Errorf("merge while m2 runs on fakeq: %v", merr)
		}
	}
	if err == nil {
		_, err = idle("m2", 15*time.Second)
	}
	r.step("同一 worktree 的另一执行者还在跑：拒绝合并（A16）", err, "")

	// (A17) Deleting a queued task drops its prompt.
	_, err = startOK(map[string]any{"id": "q1", "title": "nongit 队首", "prompt": "q-one", "executor": "fake", "worktree": "q"})
	if err == nil {
		_, err = startOK(map[string]any{"id": "q2", "title": "nongit 排队", "prompt": "q-two", "executor": "fake", "worktree": "q"})
	}
	if err == nil {
		q2, ok := a.Tasks.Get(wsPlain, sid("q2"))
		switch {
		case !ok:
			err = fmt.Errorf("q2 not recorded")
		case !a.TaskQueued(wsPlain, q2.ID):
			err = fmt.Errorf("q2 not queued")
		default:
			err = a.DeleteTask(wp, &q2, true)
		}
	}
	if err == nil {
		_, err = idle("q1", 15*time.Second)
	}
	if err == nil {
		time.Sleep(1500 * time.Millisecond)
		if prompted("q-two") {
			err = fmt.Errorf("the deleted task still ran")
		}
	}
	r.step("删除排队中的任务：它的提示不再执行（A17）", err, "")

	// (A18) A queued task whose executor goes away tells the plugin.
	_, err = startOK(map[string]any{"id": "i1", "title": "nongit 先跑", "prompt": "i-one", "executor": "fake", "worktree": "q"})
	if err == nil {
		_, err = startOK(map[string]any{"id": "i2", "title": "nongit 后跑", "prompt": "i-two", "executor": "fakeq", "worktree": "q"})
	}
	if err == nil {
		err = a.Runtimes.UnregisterProvider("@precinct/e2e", "fakeq")
	}
	if err == nil {
		var l string
		if l, err = idle("i2", 15*time.Second); err == nil && !strings.Contains(l, "did not start") {
			err = fmt.Errorf("sessionIdle without the error: %q", l)
		}
	}
	r.step("排队任务的执行者被注销：插件收到带错误的 onSessionIdle（A18）", err, "")

	// (A21) Closing Alcove does not start the queued task.
	_, err = startOK(map[string]any{"id": "j1", "title": "nongit 关闭前", "prompt": "j-one", "executor": "fake", "worktree": "q"})
	if err == nil {
		_, err = startOK(map[string]any{"id": "j2", "title": "nongit 关闭后", "prompt": "j-two", "executor": "fake", "worktree": "q"})
	}
	if err == nil {
		a.Close()
		time.Sleep(2 * time.Second)
		if prompted("j-two") {
			err = fmt.Errorf("a queued task started during shutdown")
		}
	}
	r.step("关闭 Alcove：排队的任务不再派发（A21）", err, "")
}

// jsonField pulls one string field out of a JSON document embedded in a log
// line (the first {...}).
func jsonField(line, key string) string {
	i := strings.Index(line, "{")
	if i < 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal([]byte(line[i:]), &m) != nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

// removeAllRetry is os.RemoveAll, retried for a few seconds on Windows
// while a stopped process's handles close.
func removeAllRetry(path string) error {
	err := os.RemoveAll(path)
	for i := 0; err != nil && runtime.GOOS == "windows" && i < 25; i++ {
		time.Sleep(200 * time.Millisecond)
		err = os.RemoveAll(path)
	}
	return err
}

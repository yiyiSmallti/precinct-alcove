//go:build e2e

// End-to-end check of M6 block 4 (SPEC 3.1/3.4, ADR 0008 决定 7-8):
// executors in org workspaces and the two modes. Failure list:
//  1. A native runtime leaks SOUL, personal home, credentials, tuning or
//     hook env (PRECINCT_*, ORIEL_*) — it must only get the bridge, node
//     and read-only variables.
//  2. A managed runtime in an org workspace misses the custom-route
//     translation (ALCOVE_CUSTOM_* exact values) or falls back to the
//     personal credential.
//  3. Read-only period: a readOnly runtime misses ALCOVE_READ_ONLY=1, or
//     a non-readOnly runtime is launched instead of refused.
//  4. PRECINCT_ORG_BLOCKED or a failed hook still launches some executor.
//  5. Owner task.start into its attached workspace asks the user, or the
//     issue branch lands outside refs/heads/alcove, or the read-only
//     re-check at start is missing.
//
// Writes e2e/report/executors.md.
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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestExecutors(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "执行者与组织工作区 e2e：两种模式、只读与封锁、task.start 复核（SPEC 3.1/3.4）", file: "executors.md"}
	defer r.write(fmt.Sprintf("Alcove · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	pub, priv, _ := ed25519.GenerateKey(nil)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	var uiChanges atomic.Int32
	a := testApp(t, work, app.Config{
		TrustedKeys: []ed25519.PublicKey{pub},
		Answerer:    &scriptedAnswerer{outcome: "allowed-once"}, SidecarUI: rec,
		RuntimesChanged: func() { uiChanges.Add(1) },
		// No ConfirmTask: any confirmation card fails the owner start.
	})
	defer a.Close()
	err := a.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Services.Log = rec.log

	// Three fake runtimes: managed+readOnly, native+readOnly, managed without readOnly.
	fakeBin := filepath.Join(work, "fakeruntime")
	if runtime.GOOS == "windows" {
		fakeBin += ".exe"
	}
	build := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime")
	build.Dir = "."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	dump := func(name string) string { return filepath.Join(work, "env-"+name+".txt") }
	reg := func(kind, title, mode string, readOnly bool) {
		spec := alrt.ProviderSpec{
			Kind: kind, Title: title, Plugin: "@precinct/e2e",
			Command: fakeBin,
			Env:     []string{"FAKE_RUNTIME_ENV_DUMP=" + dump(kind), "FAKE_RUNTIME_BUSY_MS=10"},
			Mode:    mode, ReadOnly: readOnly,
		}
		if err := a.Runtimes.RegisterProvider(spec); err != nil {
			t.Fatal(err)
		}
	}
	reg("fake", "假托管", "managed", true)
	reg("fakenat", "假本机", "native", true)
	reg("fakewrite", "假读写", "managed", false)

	// The org workspace and its owner plugin with a launch hook.
	dir := filepath.Join(work, "org-ws")
	os.MkdirAll(dir, 0o755)
	w, err := a.CreateWorkspace(ctx, "组织", dir)
	if err != nil {
		t.Fatal(err)
	}
	credFile := filepath.Join(work, "gateway.credentials.yaml")
	os.WriteFile(credFile, []byte("refs:\n  PRECINCT_GATEWAY_TOKEN: \"tok-one\"\n"), 0o600)
	hookFile := filepath.Join(work, "hook.json")
	setHook := func(v any) { raw, _ := json.Marshal(v); os.WriteFile(hookFile, raw, 0o600) }
	orgHook := func(extra map[string]string) map[string]any {
		env := map[string]string{
			"PRECINCT_GATEWAY_URL":      "https://gw.example.com",
			"PRECINCT_GATEWAY_TOKEN":    "tok-one",
			"PRECINCT_CREDENTIALS_FILE": credFile,
			"PRECINCT_WORKSPACE_OWNER":  e2ePlugin,
		}
		for k, v := range extra {
			env[k] = v
		}
		return map[string]any{"env": env, "provider": map[string]string{"route": "precinct-gateway", "model": "auto"}}
	}
	setHook(orgHook(nil))
	calls, _ := json.Marshal([]map[string]any{
		{"method": "runtime.registerLaunchHook", "params": map[string]any{}},
		{"method": "workspace.attach", "params": map[string]any{"workspaceId": w.ID}},
	})
	cmdDir := filepath.Join(work, "plugincmds")
	os.MkdirAll(cmdDir, 0o755)
	a.Sidecars.Env = []string{"FAKE_PLUGIN_CALLS=" + string(calls), "FAKE_PLUGIN_HOOK_FILE=" + hookFile, "FAKE_PLUGIN_CMDDIR=" + cmdDir}
	fakePluginBin := buildFakePlugin(t, work)
	tgz := pack(t, work, "1.0.0", fakePluginBin, func(pj map[string]any) {
		al := pj["alcove"].(map[string]any)
		al["capabilities"] = []any{"runtime_launch_hook", "provider_endpoint", "workspace_session", "task_source", "workspace_task"}
		al["profiles"] = []any{"worker"}
		al["sidecar"] = map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"}
	})
	sg, _ := sig.Sign(tgz, priv)
	os.WriteFile(tgz+".sig", []byte(sg), 0o644)
	plan, err := a.Plugins.Prepare(ctx, tgz)
	if err == nil && !plan.OK() {
		err = fmt.Errorf("problems: %v", plan.Problems)
	}
	if err == nil {
		_, err = a.InstallPlugin(ctx, plan)
	}
	if err == nil {
		err = waitFor(func() bool { _, ok := rec.has("calls done"); return ok }, 30*time.Second)
	}
	if err == nil {
		err = owner(a, w.ID, e2ePlugin)
	}
	r.step("准备：组织工作区挂上 owner 插件，三个假执行者登记（托管/本机/非只读）", err, "")

	readDump := func(kind string) string {
		raw, _ := os.ReadFile(dump(kind))
		return string(raw)
	}
	stopKind := func(kind string) {
		a.Runtimes.Stop(alrt.Key{Profile: w.Profile, Cwd: w.Dir, Kind: kind})
	}
	openKind := func(kind string) error {
		p, err := a.OpenWorkspaceRuntime(ctx, w.ID, kind)
		if err != nil {
			return err
		}
		if p == nil {
			return fmt.Errorf("no process")
		}
		return nil
	}

	// 1. Managed executor in the org workspace: exact translation vars.
	err = openKind("fake")
	env := readDump("fake")
	for _, want := range []string{
		"ALCOVE_CUSTOM_BASE_URL=https://gw.example.com/v1",
		"ALCOVE_CUSTOM_API=openai-completions",
		"ALCOVE_CUSTOM_MODEL=auto",
		"ALCOVE_CUSTOM_API_KEY=tok-one",
		"ALCOVE_CUSTOM_API_KEY_FILE=" + credFile,
		"ALCOVE_CUSTOM_API_KEY_REF=PRECINCT_GATEWAY_TOKEN",
		"ALCOVE_CUSTOM_HEADERS={\"X-Gatehouse-Source\":\"alcove\"}",
		"PRECINCT_GATEWAY_TOKEN=tok-one",
	} {
		if err == nil && !strings.Contains(env, want) {
			err = fmt.Errorf("managed env missing %q", want)
		}
	}
	if err == nil && !strings.Contains(env, "ALCOVE_SOUL_FILE=") {
		err = fmt.Errorf("managed org runtime missing SOUL (org baseline)")
	}
	r.step("托管执行者：组织路由精确翻译成 ALCOVE_CUSTOM_*，钩子变量透传，SOUL 在", err, "")

	// 2. Native executor: bridge present, nothing else leaks.
	stopKind("fakenat")
	err = openKind("fakenat")
	env = readDump("fakenat")
	if err == nil && !strings.Contains(env, "ALCOVE_BRIDGE_HOST=") {
		err = fmt.Errorf("native missing bridge env")
	}
	// Native runtimes inherit the user's environment by design: only what
	// Alcove injected, not a variable the test process already has, leaks.
	inherited := map[string]bool{}
	for _, kv := range os.Environ() {
		inherited[kv] = true
	}
	for _, kv := range strings.Split(env, "\n") {
		if kv == "" || inherited[kv] {
			continue
		}
		for _, bad := range []string{"ALCOVE_SOUL_FILE", "ALCOVE_PERSONAL_HOME", "PRECINCT_", "ALCOVE_CUSTOM_", "ORIEL_", "ALCOVE_ORG_BASELINE"} {
			if err == nil && strings.HasPrefix(kv, bad) {
				err = fmt.Errorf("native env leaks %q", kv)
			}
		}
	}
	r.step("本机执行者：只有桥接等宿主变量，SOUL/凭据/钩子变量一律不注入", err, "")

	// 3. Reopen the live writable executors after the owner changes policy.
	setHook(orgHook(map[string]string{"PRECINCT_READ_ONLY": "1"}))
	err = openKind("fake")
	env = readDump("fake")
	if err == nil && !strings.Contains(env, "ALCOVE_READ_ONLY=1") {
		err = fmt.Errorf("readOnly runtime missing ALCOVE_READ_ONLY=1")
	}
	r.step("只读策略生效：已运行的托管执行者以只读环境重新启动", err, "")
	held := a.Runtimes.Get(alrt.Key{Profile: w.Profile, Cwd: w.Dir, Kind: "fakenat"})
	if held == nil {
		t.Fatal("writable native runtime exited before the policy check")
	}
	held.Hold(true)
	p, openErr := a.OpenWorkspaceRuntime(ctx, w.ID, "fakenat")
	held.Hold(false)
	if p != nil || openErr == nil || !strings.Contains(openErr.Error(), "只读策略") {
		t.Fatalf("expected policy refusal for held writable runtime, got %v", openErr)
	}
	err = openKind("fakenat")
	env = readDump("fakenat")
	if err == nil && !strings.Contains(env, "ALCOVE_READ_ONLY=1") {
		err = fmt.Errorf("native readOnly runtime missing ALCOVE_READ_ONLY=1")
	}
	r.step("只读策略生效：已运行的本机执行者以只读环境重新启动", err, "")

	_, err = a.OpenWorkspaceRuntime(ctx, w.ID, "fakewrite")
	msg := ""
	if err != nil {
		msg = err.Error()
		err = nil
	}
	if !strings.Contains(msg, "做不到只读") || !strings.Contains(msg, "假读写") {
		err = fmt.Errorf("refusal message wrong: %q", msg)
	}
	r.step("只读期间：没声明 readOnly 的执行者被拒绝「执行者 假读写 做不到只读…」", err, msg)

	// Terminal sessions (ADR 0014 验收 9) while read-only: the login shell
	// cannot be read-only; claude and codex wait for ADR 0015's session
	// layer.
	shellWhy, claudeWhy := a.TerminalCheck(ctx, w.ID, "shell"), a.TerminalCheck(ctx, w.ID, "claude")
	err = nil
	if !strings.Contains(shellWhy, "做不到只读") {
		err = fmt.Errorf("read-only shell terminal: %q", shellWhy)
	} else if claudeWhy == "" {
		err = fmt.Errorf("read-only claude terminal opened before ADR 0015")
	}
	r.step("只读期间：终端会话的登录 shell 被拒绝；Claude Code 等会话层（ADR 0015）上线", err, shellWhy+" / "+claudeWhy)

	// 4. Org blocked refuses everything, native included.
	setHook(func() map[string]any {
		h := orgHook(map[string]string{"PRECINCT_ORG_BLOCKED": "租约被收回"})
		return h
	}())
	for _, kind := range []string{"fake", "fakenat"} {
		stopKind(kind)
	}
	err = nil
	for _, kind := range []string{"fake", "fakenat"} {
		if _, oerr := a.OpenWorkspaceRuntime(ctx, w.ID, kind); oerr == nil {
			err = fmt.Errorf("%s launched despite PRECINCT_ORG_BLOCKED", kind)
		} else if !strings.Contains(oerr.Error(), "租约被收回") {
			err = fmt.Errorf("%s refusal missing reason: %v", kind, oerr)
		}
	}
	r.step("PRECINCT_ORG_BLOCKED：每个执行者（含本机）都带着原因被拒绝", err, "")
	err = nil
	for _, prog := range []string{"claude", "codex", "shell"} {
		if why := a.TerminalCheck(ctx, w.ID, prog); !strings.Contains(why, "租约被收回") {
			err = fmt.Errorf("%s terminal session with PRECINCT_ORG_BLOCKED: %q", prog, why)
		}
	}
	r.step("PRECINCT_ORG_BLOCKED：终端会话（Claude Code、Codex、终端）的入口带着原因不可用", err, a.TerminalCheck(ctx, w.ID, "claude"))

	// 5. Hook failure refuses everything, native included.
	os.Remove(hookFile)
	err = nil
	for _, kind := range []string{"fake", "fakenat"} {
		stopKind(kind)
		if _, oerr := a.OpenWorkspaceRuntime(ctx, w.ID, kind); oerr == nil {
			err = fmt.Errorf("%s launched despite hook failure", kind)
		}
	}
	r.step("钩子失败：每个执行者（含本机）都被拒绝", err, "")
	termWhy := a.TerminalCheck(ctx, w.ID, "claude")
	err = nil
	if termWhy == "" {
		err = fmt.Errorf("terminal session opened despite hook failure")
	}
	r.step("钩子失败：终端会话的入口不可用", err, termWhy)
	setHook(orgHook(nil))
	err = nil
	if why := a.TerminalCheck(ctx, w.ID, "claude"); why != "" {
		err = fmt.Errorf("allowed org workspace refused a terminal session: %q", why)
	}
	r.step("组织允许时：组织工作区里可以开终端会话", err, "")

	// 6. Owner task.start into its attached workspace: no card, issue branch.
	gitInit := exec.Command("git", "init")
	gitInit.Dir = dir
	out, gerr := gitInit.CombinedOutput()
	if gerr != nil {
		t.Fatalf("git init: %v: %s", gerr, out)
	}
	exec.Command("git", "-C", dir, "config", "user.email", "e@e").Run()
	exec.Command("git", "-C", dir, "config", "user.name", "e").Run()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644)
	exec.Command("git", "-C", dir, "add", ".").Run()
	if out, err := exec.Command("git", "-C", dir, "commit", "-m", "init").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
	res, err := a.Sidecars.Services.StartTask(ctx, e2ePlugin, sidecar.TaskRequest{
		ID: "t1", Title: "任务一", Prompt: "hi",
		WorkspaceID: w.ID, Executor: "fake", Worktree: "wt1", Branch: "issue-42",
	})
	if err == nil && !res.Accepted {
		err = fmt.Errorf("owner task.start refused: %s", res.Reason)
	}
	if err == nil && res.Branch != "alcove/issue-42" {
		err = fmt.Errorf("branch %q, want alcove/issue-42", res.Branch)
	}
	if err == nil && res.WorktreePath == "" {
		err = fmt.Errorf("no worktreePath")
	}
	r.step("owner task.start 进自己的组织工作区：免确认卡，分支 alcove/issue-42", err, res.Branch)

	// 7. Read-only re-check at start: fakewrite refused while read-only.
	setHook(orgHook(map[string]string{"PRECINCT_READ_ONLY": "1"}))
	res2, err := a.Sidecars.Services.StartTask(ctx, e2ePlugin, sidecar.TaskRequest{
		ID: "t2", Title: "任务二", Prompt: "hi",
		WorkspaceID: w.ID, Executor: "fakewrite", Worktree: "wt2",
	})
	if err == nil && res2.Accepted {
		err = fmt.Errorf("read-only start of non-readOnly executor accepted")
	}
	if err == nil && !strings.Contains(res2.Reason, "做不到只读") {
		err = fmt.Errorf("start refusal reason wrong: %q", res2.Reason)
	}
	setHook(orgHook(nil))
	r.step("启动时复核：只读期间非只读执行者的 task.start 回 accepted:false", err, res2.Reason)

	// 8. Non-owner personal flow still fine: reuseOf-less start in personal
	// workspace still needs confirmation — covered by TestTaskSource; here
	// just check workspaceId of someone else's workspace is refused.
	pdir := filepath.Join(work, "personal-ws")
	os.MkdirAll(pdir, 0o755)
	pw, err := a.CreateWorkspace(ctx, "个人", pdir)
	if err == nil {
		var res3 sidecar.TaskStart
		res3, err = a.Sidecars.Services.StartTask(ctx, e2ePlugin, sidecar.TaskRequest{
			ID: "t3", Title: "任务三", Prompt: "hi", WorkspaceID: pw.ID,
		})
		if err == nil && res3.Accepted {
			err = fmt.Errorf("workspaceId of a personal workspace accepted")
		}
	}
	r.step("别人的/个人工作区 workspaceId：拒绝（不免确认）", err, "")

	// 9. executors.local.enabled=false refuses every executor through the
	// single Manager.Ensure chokepoint.
	werr := a.Sidecars.Settings.Write("policy", json.RawMessage(`{"executors":{"local":{"enabled":false}}}`))
	err = werr
	for _, kind := range []string{"fake", "fakenat"} {
		stopKind(kind)
		if err == nil {
			if _, oerr := a.OpenWorkspaceRuntime(ctx, w.ID, kind); oerr == nil {
				err = fmt.Errorf("%s launched with executors.local.enabled=false", kind)
			}
		}
	}
	termWhy = a.TerminalCheck(ctx, w.ID, "codex")
	a.Sidecars.Settings.Write("policy", json.RawMessage(`{}`))
	r.step("executors.local.enabled=false：每个执行者（含本机）都被拒绝", err, "")
	err = nil
	if !strings.Contains(termWhy, "executors.local.enabled=false") {
		err = fmt.Errorf("terminal session with executors.local.enabled=false: %q", termWhy)
	}
	r.step("executors.local.enabled=false：终端会话的入口不可用并说明原因", err, termWhy)

	// runtime.providers: the sidecar asks what the host can run (workspace_task cap).
	if err == nil {
		os.WriteFile(filepath.Join(cmdDir, "1.json"), []byte(`{"method":"runtime.providers","params":{}}`), 0o644)
		err = waitFor(func() bool {
			line, ok := rec.has("cmd 1 ok ")
			if !ok {
				return false
			}
			for _, want := range []string{`"localEnabled":true`, `"kind":"index"`, `"kind":"fake"`, `"kind":"fakenat"`, `"mode":"native"`, `"readOnly":true`, `"ready":true`, `"builtin":true`} {
				if !strings.Contains(line, want) {
					return false
				}
			}
			return true
		}, 15*time.Second)
	}
	r.step("runtime.providers：全量清单含内置与三个假执行者，mode/readOnly/ready/builtin/localEnabled 齐全", err, "")

	// onProvidersChanged: registering another provider pushes the full list.
	before := uiChanges.Load()
	if err == nil {
		spec := alrt.ProviderSpec{
			Kind: "fakelate", Title: "假迟到", Plugin: e2ePlugin,
			Command: fakeBin, Mode: "managed", ReadOnly: true,
		}
		if err2 := a.Runtimes.RegisterProvider(spec); err2 != nil {
			err = err2
		} else {
			err = waitFor(func() bool {
				line, ok := rec.has("providersChanged ")
				return ok && strings.Contains(line, `"kind":"fakelate"`) && strings.Contains(line, `"kind":"index"`)
			}, 15*time.Second)
		}
	}
	r.step("onProvidersChanged：登记新执行者后边车收到全量清单通知", err, "")
	if got := uiChanges.Load() - before; got != 1 {
		err = fmt.Errorf("register notified UI %d times, want 1", got)
	}
	r.step("登记执行者：通知界面刷新可选清单", err, "")
	before = uiChanges.Load()
	err = a.Runtimes.UnregisterProvider(e2ePlugin, "fakelate")
	if got := uiChanges.Load() - before; err == nil && got != 1 {
		err = fmt.Errorf("unregister notified UI %d times, want 1", got)
	}
	r.step("移除执行者：通知界面刷新可选清单", err, "")

	// A native executor only needs an answer, even an empty one. Once
	// the owner stops, the previous successful launch grants no access.
	setHook(map[string]any{})
	err = openKind("fakenat")
	r.step("组织插件应答但未提供模型路由：本机执行者可以启动", err, "")
	if err = a.Sidecars.Stop(ctx, e2ePlugin); err == nil {
		if p, openErr := a.OpenWorkspaceRuntime(ctx, w.ID, "fakenat"); p != nil || openErr == nil || !strings.Contains(openErr.Error(), "did not answer") {
			err = fmt.Errorf("expected missing owner response, got %v", openErr)
		}
	}
	r.step("组织插件已安装但离线：拒绝再次打开本机执行者", err, "")
}

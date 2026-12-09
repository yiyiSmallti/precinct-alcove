//go:build e2e

// End-to-end check of the organization's cap on Index's permission modes:
// the owner's launch hook gives PRECINCT_PERMISSION_MAX, Alcove launches
// Index with ALCOVE_PERMISSION_MAX, and Index keeps every session within
// it whatever mode the task asks for. Writes e2e/report/permission-cap.md.
//
// Failure modes checked:
//  1. The hook's cap never reaches the Index process (no
//     ALCOVE_PERMISSION_MAX, no PermissionMax on its spec), or Alcove
//     reports the task's own mode as the one it runs at.
//  2. A task in 完全放行 under a cap of 确认每一步 writes without asking,
//     or writes though the user declined.
//  3. With the cap taken away the next launch still runs capped: the
//     write asks again.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestIndexPermissionCap(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "组织上限 e2e：owner 的启动钩子给 PRECINCT_PERMISSION_MAX，Index 的会话不超过它", file: "permission-cap.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	pub, priv, _ := ed25519.GenerateKey(nil)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	ans := &scriptedAnswerer{outcome: "rejected"}
	a := testApp(t, work, app.Config{
		TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		Answerer: ans, SidecarUI: rec,
	})
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.Sidecars.Services.Log = rec.log

	org, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer org.Close()
	org.SetScript([]fakemodel.ToolCall{{Name: "write", Input: map[string]any{"file_path": "cap.txt", "content": "written\n"}}})
	dir := filepath.Join(work, "org-ws")
	os.MkdirAll(dir, 0o755)
	w, err := a.CreateWorkspace(ctx, "组织", dir)
	if err != nil {
		t.Fatal(err)
	}

	hookFile := filepath.Join(work, "hook.json")
	setHook := func(max string) {
		env := map[string]string{"DEEPSEEK_API_KEY": "sk-org", "DEEPSEEK_BASE_URL": org.URL}
		if max != "" {
			env["PRECINCT_PERMISSION_MAX"] = max
		}
		raw, _ := json.Marshal(map[string]any{"env": env, "provider": map[string]string{"route": "deepseek-official", "model": "deepseek-v4-flash"}})
		os.WriteFile(hookFile, raw, 0o600)
	}
	setHook(permission.Ask)
	calls, _ := json.Marshal([]map[string]any{
		{"method": "runtime.registerLaunchHook", "params": map[string]any{}},
		{"method": "workspace.attach", "params": map[string]any{"workspaceId": w.ID}},
	})
	a.Sidecars.Env = []string{"FAKE_PLUGIN_CALLS=" + string(calls), "FAKE_PLUGIN_HOOK_FILE=" + hookFile}
	tgz := pack(t, work, "1.0.0", buildFakePlugin(t, work), func(pj map[string]any) {
		al := pj["alcove"].(map[string]any)
		al["capabilities"] = []any{"runtime_launch_hook", "provider_endpoint", "workspace_session"}
		al["profiles"] = []any{"worker"}
		al["sidecar"] = map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"}
	})
	s, _ := sig.Sign(tgz, priv)
	os.WriteFile(tgz+".sig", []byte(s), 0o644)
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
	if err != nil {
		r.step("工作区归带启动钩子的插件", err, "")
		t.FailNow()
	}

	// A task in 完全放行, as the user may pick it per task.
	newTask := func(id string) {
		now := time.Now().UTC()
		if err := a.Tasks.Put(w.ID, tasks.Task{ID: id, Title: id, Runtime: alrt.KindIndex, Permission: permission.Full, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	runTurn := func(p *alrt.Process, sid string) error {
		tctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if _, err := p.PromptMode(tctx, sid, "写 cap.txt", permission.Full); err != nil {
			return err
		}
		return p.Wait(tctx, sid)
	}
	asked := func() int {
		ans.mu.Lock()
		defer ans.mu.Unlock()
		return len(ans.approvals)
	}
	written := func() bool { _, err := os.Stat(filepath.Join(dir, "cap.txt")); return err == nil }

	// 1. The cap reaches the process.
	newTask("chat-cap1")
	p, err := a.OpenSessionRuntime(ctx, w.ID, "chat-cap1", alrt.KindIndex)
	if err == nil {
		env := strings.Join(append(append([]string{}, p.Spec.Env...), p.Spec.HostEnv...), "\n")
		switch {
		case p.Spec.PermissionMax != permission.Ask:
			err = fmt.Errorf("spec PermissionMax %q", p.Spec.PermissionMax)
		case !slices.Contains(strings.Split(env, "\n"), "ALCOVE_PERMISSION_MAX="+permission.Ask):
			err = errors.New("ALCOVE_PERMISSION_MAX=ask not in the process's environment")
		case a.IndexMode(p.ID, permission.Full) != permission.Ask:
			err = fmt.Errorf("IndexMode(full) = %q", a.IndexMode(p.ID, permission.Full))
		}
	}
	r.step("钩子的上限随 Index 进程拉起：ALCOVE_PERMISSION_MAX=ask，窗口报的运行档位是上限", err, "IndexMode(完全放行) = 确认每一步")

	// 2. A 完全放行 task still asks for its write; declined, nothing is written.
	if err == nil {
		err = runTurn(p, "chat-cap1")
	}
	if err == nil {
		switch {
		case asked() != 1:
			err = fmt.Errorf("%d approvals for the write", asked())
		case written():
			err = errors.New("cap.txt written though declined")
		}
	}
	r.step("任务要完全放行、上限是确认每一步：写文件先问，拒绝后不写", err, approvalDetail(ans))

	// 3. The cap taken away: the next launch runs the task's own mode.
	setHook("")
	if err == nil {
		for _, info := range a.Runtimes.List() {
			if info.ID == p.ID {
				err = a.StopRuntime(info.Key)
			}
		}
	}
	if err == nil {
		newTask("chat-cap2")
		p, err = a.OpenSessionRuntime(ctx, w.ID, "chat-cap2", alrt.KindIndex)
	}
	if err == nil && p.Spec.PermissionMax != "" {
		err = fmt.Errorf("spec PermissionMax %q after the cap went", p.Spec.PermissionMax)
	}
	if err == nil {
		err = runTurn(p, "chat-cap2")
	}
	if err == nil {
		switch {
		case asked() != 1:
			err = fmt.Errorf("%d approvals in all: the write asked again", asked())
		case !written():
			err = errors.New("cap.txt not written in 完全放行")
		}
	}
	r.step("钩子去掉上限后重新拉起：同样的完全放行任务不再问，直接写", err, "")
}

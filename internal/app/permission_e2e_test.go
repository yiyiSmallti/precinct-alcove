//go:build e2e && !windows

package app

// ADR 0018 验收 1–3 at the host: a task's tier reaches its executor as
// ALCOVE_PERMISSION, on a process of its own; an executor that declares no
// ask runs an ask task read-only; one that cannot keep to read-only is not
// started for a read-only task; a plugin's task.start may not ask for more
// than the user's default; and every approval record carries the tier.
//
// Failure modes: the tier not in the executor's environment; two tiers on
// one process; a fallback looser than asked, or a refusal not saying why;
// a plugin's full task accepted under a workspace default.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestPermissionTiers(t *testing.T) {
	// The App's background writes may outlive Close by a moment: a
	// TempDir's strict cleanup would fail the test over them.
	work, err := os.MkdirTemp("", "perm-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(work) })
	bin := filepath.Join(work, "fakeruntime")
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fakeruntime: %v\n%s", err, out)
	}
	dump := filepath.Join(work, "env")
	a, err := New(Config{DataDir: filepath.Join(work, "data"), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", ""); err != nil {
		t.Fatal(err)
	}
	for _, p := range []alrt.ProviderSpec{
		{Kind: "tiered", Title: "四档", Plugin: "@precinct/e2e", Command: bin, ReadOnly: true, Permissions: []string{permission.Ask, permission.Full}, Env: []string{"FAKE_RUNTIME_ENV_DUMP=" + dump}},
		{Kind: "twotier", Title: "两档", Plugin: "@precinct/e2e", Command: bin, ReadOnly: true, Env: []string{"FAKE_RUNTIME_ENV_DUMP=" + dump}},
		{Kind: "plain", Title: "一档", Plugin: "@precinct/e2e", Command: bin, Env: []string{"FAKE_RUNTIME_ENV_DUMP=" + dump}},
	} {
		if err := a.Runtimes.RegisterProvider(p); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(work, "ws")
	os.MkdirAll(dir, 0o755)
	w, err := a.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	open := func(kind, tier string) (*alrt.Process, string, error) {
		os.Remove(dump)
		task := tasks.Task{ID: "t-" + kind + "-" + tier, Runtime: kind, Permission: tier}
		p, err := a.OpenTaskRuntime(context.Background(), w.ID, &task)
		if err != nil {
			return nil, "", err
		}
		b, _ := os.ReadFile(dump)
		return p, string(b), nil
	}
	has := func(env, kv string) bool { return strings.Contains("\n"+env, "\n"+kv+"\n") }

	pFull, env, err := open("tiered", permission.Full)
	if err != nil || !has(env, "ALCOVE_PERMISSION=full") {
		t.Fatalf("full: %v %q", err, env)
	}
	pDef, env, err := open("tiered", "")
	if err != nil || strings.Contains(env, "ALCOVE_PERMISSION=") {
		t.Fatalf("default: %v %q", err, env)
	}
	if pFull.ID == pDef.ID {
		t.Fatal("two tiers share one process")
	}
	pRO, env, err := open("tiered", permission.ReadOnly)
	if err != nil || !has(env, "ALCOVE_PERMISSION=read-only") || !has(env, "ALCOVE_READ_ONLY=1") {
		t.Fatalf("read-only: %v %q", err, env)
	}
	if got := a.RuntimePermission(pRO.ID); got != permission.ReadOnly {
		t.Fatalf("RuntimePermission %q", got)
	}
	// 验收 3: no ask declared: an ask task runs read-only, and says so.
	pAsk, env, err := open("twotier", permission.Ask)
	if err != nil || !has(env, "ALCOVE_PERMISSION=read-only") || a.RuntimePermission(pAsk.ID) != permission.ReadOnly {
		t.Fatalf("ask on two tiers: %v %q", err, env)
	}
	// Nothing stricter than read-only: not started, with why.
	if _, _, err := open("plain", permission.ReadOnly); err == nil || !strings.Contains(err.Error(), "做不到「只读」") {
		t.Fatalf("read-only on plain: %v", err)
	}
	// 验收 2: a plugin's task asks for more than the default: refused.
	if _, why := a.taskPermission(permission.Full); !strings.Contains(why, "不能比发起它的更宽") {
		t.Fatalf("full under workspace default: %q", why)
	}
	st, _ := a.Settings()
	st.DefaultPermission = permission.Ask
	a.SaveSettings(st)
	if _, why := a.taskPermission(permission.Workspace); why == "" {
		t.Fatal("workspace under an ask default accepted")
	}
	if tier, why := a.taskPermission(permission.ReadOnly); tier != permission.ReadOnly || why != "" {
		t.Fatalf("read-only under ask: %q %q", tier, why)
	}
	if tier, _ := a.taskPermission(""); tier != permission.Ask {
		t.Fatalf("no tier under ask default: %q", tier)
	}
	// 验收 1: the approval record carries the tier.
	if rec := a.annotateDecision(pFull.ID, "s"); rec["permission"] != permission.Full {
		t.Fatalf("decision annotation %+v", rec)
	}
	// An org cap narrows: effectivePermission bounds by PRECINCT_PERMISSION_MAX.
	if tier, _ := effectivePermission(permission.Full, permission.Ask, true, []string{permission.Ask, permission.Full}, "tiered"); tier != permission.Ask {
		t.Fatalf("org cap: %q", tier)
	}
}

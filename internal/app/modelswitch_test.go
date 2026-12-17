//go:build !windows

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// modelSwitchApp is an App with the scripted fake runtime registered and one
// credential whose current model is "deepseek-v4-flash", plus a workspace to
// run tasks in. initDump collects the route every launch was initialized with
// (the fake runtime writes "provider<TAB>model" a line per initialize).
func modelSwitchApp(t *testing.T) (a *App, wsID string, task *tasks.Task, cred *credentials.Credential, initDump string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	initDump = filepath.Join(dir, "init")
	a, err = New(Config{DataDir: filepath.Join(dir, "data"), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err := os.MkdirAll(a.Plugins.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec, _ := json.Marshal(map[string]any{})
	if err := os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), rec, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The executor takes 确认每一步, so its runtime is a process of its own
	// (ADR 0018) — the case the tier-less key used to miss.
	if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{
		Kind: "fake", Title: "假", Plugin: "@precinct/e2e", Command: exe,
		Permissions: []string{permission.Ask},
		// Should the variables ever not reach the child, it runs no tests
		// instead of the whole suite (which would launch more).
		Args: []string{"-test.run=^$"},
		Env:  []string{"ALCOVE_PROP_FAKE_RUNTIME=1", "FAKE_INIT_MS=0", "FAKE_INIT_DUMP=" + initDump, "GORACE=atexit_sleep_ms=0"},
	}); err != nil {
		t.Fatal(err)
	}
	cred, err = a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-test", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.DefaultCredential = cred.ID
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	wsDir := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws, err := a.CreateWorkspace(context.Background(), "ws", wsDir)
	if err != nil {
		t.Fatal(err)
	}
	return a, ws.ID, &tasks.Task{ID: "t1", Runtime: "fake", Permission: permission.Ask}, cred, initDump
}

// launches reads back the routes the fake runtime was initialized with.
func launches(t *testing.T, initDump string) []string {
	t.Helper()
	b, err := os.ReadFile(initDump)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// TestModelSwitchReachesTheNextRound: the user picks another model in the
// window (App.Creds.SetModel, as Shell.switchModel does), and the next round
// the task runs asks the provider for that model.
//
// Failure mode, 12-10 实测: the menu writes the model, the chip says it, and
// the requests keep going to the old model until Alcove restarts. The runtime
// was looked up under a key without the task's permission tier, so a task at
// a tier of its own (确认每一步, 完全放行) never matched, the "spec changed,
// restart" comparison never ran, and the old process kept serving rounds.
func TestModelSwitchReachesTheNextRound(t *testing.T) {
	a, wsID, task, cred, initDump := modelSwitchApp(t)

	p1, err := a.OpenTaskRuntime(context.Background(), wsID, task)
	if err != nil {
		t.Fatal(err)
	}
	if got := launches(t, initDump); len(got) != 1 || got[0] != "deepseek-official\tdeepseek-v4-flash" {
		t.Fatalf("first round initialized with %q", got)
	}

	if err := a.Creds.SetModel(cred.ID, "deepseek-v4-pro"); err != nil {
		t.Fatal(err)
	}

	p2, err := a.OpenTaskRuntime(context.Background(), wsID, task)
	if err != nil {
		t.Fatal(err)
	}
	if p2 == p1 {
		t.Fatal("the next round reused the runtime on the old model")
	}
	if p2.Spec.Model != "deepseek-v4-pro" {
		t.Fatalf("the next round runs %q, want deepseek-v4-pro", p2.Spec.Model)
	}
	got := launches(t, initDump)
	if last := got[len(got)-1]; last != "deepseek-official\tdeepseek-v4-pro" {
		t.Fatalf("the runtime was initialized with %q, want deepseek-official/deepseek-v4-pro (all: %q)", last, got)
	}
	select {
	case <-p1.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("the runtime on the old model is still running after the switch")
	}
}

// TestModelSwitchReachesTheNextRoundAtTheDefaultTier is the same switch for a
// task at the default tier, whose runtime is shared: the round after the
// switch must ask for the new model too.
func TestModelSwitchReachesTheNextRoundAtTheDefaultTier(t *testing.T) {
	a, wsID, task, cred, initDump := modelSwitchApp(t)
	task.Permission = ""

	if _, err := a.OpenTaskRuntime(context.Background(), wsID, task); err != nil {
		t.Fatal(err)
	}
	if err := a.Creds.SetModel(cred.ID, "deepseek-v4-pro"); err != nil {
		t.Fatal(err)
	}
	p, err := a.OpenTaskRuntime(context.Background(), wsID, task)
	if err != nil {
		t.Fatal(err)
	}
	if p.Spec.Model != "deepseek-v4-pro" {
		t.Fatalf("the next round runs %q, want deepseek-v4-pro", p.Spec.Model)
	}
	got := launches(t, initDump)
	if last := got[len(got)-1]; last != "deepseek-official\tdeepseek-v4-pro" {
		t.Fatalf("the runtime was initialized with %q, want deepseek-official/deepseek-v4-pro (all: %q)", last, got)
	}
}

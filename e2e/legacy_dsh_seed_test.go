//go:build e2e && legacyseed

// Historical generator: this body needs the pre-P5 App.CLI/profile APIs.
// Do not run it against the P5 worktree. Use the actual seed-generator commit:
//
//	git worktree add --detach /tmp/alcove-pre-p5-seed 841ae3e14adbbfd8afb2422f4976dad399683ddc
//	cd /tmp/alcove-pre-p5-seed
//	ALCOVE_E2E_NODE=/path/to/node ALCOVE_E2E_DSH=/path/to/dsh/lib/bin.js \
//	  ALCOVE_E2E_SEED_OUT=/tmp/alcove-legacy-seed go test -tags e2e ./e2e -run '^TestSeedLegacyDSH$' -count=1
//
// That commit contains this generator under the original e2e tag and retains
// its bridge resources. The legacyseed tag here preserves the historical body
// without importing removed APIs into the P5 e2e build.
//
// Seed failures: wrong runtime or bridge, missing session log, an unfinished
// exchange, or an index/transcript that cannot be read back after the turn.
package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/profile"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestSeedLegacyDSH(t *testing.T) {
	out := os.Getenv("ALCOVE_E2E_SEED_OUT")
	if out == "" {
		t.Skip("set ALCOVE_E2E_SEED_OUT to generate a seed")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	out, err := filepath.Abs(out)
	must(err)
	must(os.MkdirAll(out, 0700))
	out, err = filepath.EvalSymlinks(out)
	must(err)
	entries, err := os.ReadDir(out)
	must(err)
	if len(entries) != 0 {
		t.Fatal("seed output directory must be empty")
	}
	if os.Getenv("ALCOVE_E2E_NODE") == "" || os.Getenv("ALCOVE_E2E_DSH") == "" {
		t.Fatal("seed generation needs ALCOVE_E2E_NODE and ALCOVE_E2E_DSH")
	}
	cli := testCLI(t, out)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	version, err := cli.Version(ctx)
	must(err)
	if version != "0.2.1-rc.5" {
		t.Fatalf("unexpected dsh version %q", version)
	}
	model, err := fakemodel.Start(0)
	must(err)
	defer model.Close()
	const prompt = "Record this legacy dsh exchange."
	const reply = "Legacy dsh exchange recorded."
	model.Respond = func([]byte) (*fakemodel.ToolCall, string) { return nil, reply }
	bridge, err := packDir(filepath.Join("..", "bridge"), out)
	must(err)
	a, err := app.New(app.Config{DataDir: filepath.Join(out, "data"), Node: cli.Node, DSHBin: cli.Bin, ToolDirs: cli.ToolDirs, BridgeTgz: bridge, AlcoveVersion: "0.1.0", Secrets: &memSecrets{m: map[string][]byte{}}})
	must(err)
	defer a.Close()
	must(a.Start(ctx))
	_, err = a.Creds.Add("seed model", "deepseek-official", model.URL, "e2e-placeholder", "deepseek-v4-flash")
	must(err)
	dir := filepath.Join(out, "workspace")
	must(os.Mkdir(dir, 0700))
	ws, err := a.CreateWorkspace(ctx, "Legacy dsh", dir)
	must(err)
	ws, err = a.Workspaces.Find(ws.ID)
	must(err)
	if ws.Profile != "ws-"+ws.ID || ws.Dir != dir {
		t.Fatal("workspace/profile mismatch")
	}
	bridgeVersion := func(dir string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
		must(err)
		var pkg struct{ Version string }
		must(json.Unmarshal(raw, &pkg))
		return pkg.Version
	}
	installed := bridgeVersion(a.CLI.PackageDir(ws.Profile, profile.BridgePackage))
	if installed == "" || installed != bridgeVersion(filepath.Join("..", "bridge")) {
		t.Fatalf("wrong installed bridge %q", installed)
	}
	now := time.Now().UTC()
	task := tasks.Task{ID: "task-legacy-dsh", Title: prompt, CreatedAt: now, UpdatedAt: now}
	must(a.Tasks.Put(ws.ID, task))
	task, ok := a.Tasks.Get(ws.ID, task.ID)
	if !ok || task.Runtime != "" {
		t.Fatal("legacy task missing or runtime set")
	}
	session := events.NewSession(task.ID)
	var mu sync.Mutex
	a.OnEvent = func(_ string, e alrt.Event) { mu.Lock(); defer mu.Unlock(); session.Apply(e.Method, e.Params) }
	p, err := a.OpenTaskRuntime(ctx, ws.ID, &task)
	must(err)
	_, err = p.PromptText(ctx, task.ID, prompt)
	must(err)
	must(p.Wait(ctx, task.ID))
	hasExchange := func(s events.Snapshot) bool {
		var user bool
		for _, entry := range s.Entries {
			if entry.Kind == events.User && entry.Text == prompt {
				user = true
			}
			if user && entry.Kind == events.Assistant && entry.Text == reply {
				return true
			}
		}
		return false
	}
	var snap events.Snapshot
	must(waitFor(func() bool { mu.Lock(); defer mu.Unlock(); snap = session.Snapshot(); return hasExchange(snap) }, 10*time.Second))
	must(a.Tasks.SaveTranscript(ws.ID, task.ID, snap))
	var saved events.Snapshot
	must(a.Tasks.LoadTranscript(ws.ID, task.ID, &saved))
	if !hasExchange(saved) {
		t.Fatal("persisted transcript missing exchange")
	}
	logs, err := filepath.Glob(filepath.Join(a.Layout.DSHHome(), "sessions", "*", task.ID, "session*.jsonl*"))
	must(err)
	if len(logs) != 1 {
		t.Fatalf("expected one session log, got %v", logs)
	}
	info, err := os.Stat(logs[0])
	must(err)
	if !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatal("empty session log")
	}
	manifest, err := json.MarshalIndent(map[string]string{"workspaceId": ws.ID, "taskId": task.ID, "sessionId": session.ID, "prompt": prompt, "reply": reply, "bridgeVersion": installed}, "", "  ")
	must(err)
	must(os.WriteFile(filepath.Join(out, "manifest.json"), append(manifest, '\n'), 0600))
}

//go:build !windows

package app

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pgregory.net/rapid"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestProp_EnsureFollowsTheLatestSpec: over any sequence of runtime opens
// for one workspace with a changing credential, model, tuning, plugin skill
// folders, plugin MCP config or owner (the fake runtime is idle, never busy
// or held), the runtime handed back always runs on exactly the spec just
// asked for, is not being stopped, and is the same process as before
// whenever nothing that matters changed (no needless restart).
//
// Covers 4e2a2b2 ("切换凭据重启运行时": the credential is compared, two
// custom endpoints can share route and model), 780189c (restart an idle
// runtime when the plugin skill folders change), the MCP-config comparison
// of 09d82b9 and the owner branch of 61778bc.
func TestProp_EnsureFollowsTheLatestSpec(t *testing.T) {
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == "100" {
		f.Value.Set("30") // each check launches processes
		defer f.Value.Set("100")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "ens")
		if err != nil {
			t.Fatal(err)
		}
		a, err := New(Config{DataDir: filepath.Join(dir, "data"), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		if err := os.MkdirAll(a.Plugins.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		rec, _ := json.Marshal(map[string]any{})
		os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), rec, 0o644)
		if err := a.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{
			Kind: "fake", Command: exe, Mode: "native",
			// Should the variables ever not reach the child, it runs no
			// tests instead of the whole suite (which would launch more).
			Args: []string{"-test.run=^$"},
			Env:  []string{"ALCOVE_PROP_FAKE_RUNTIME=1", "FAKE_INIT_MS=0", "GORACE=atexit_sleep_ms=0"},
		}); err != nil {
			t.Fatal(err)
		}
		wsDir := filepath.Join(dir, "ws")
		os.MkdirAll(wsDir, 0o755)
		w, err := a.CreateWorkspace(context.Background(), "ws", wsDir)
		if err != nil {
			t.Fatal(err)
		}
		type view struct{ cred, prov, model, tuning, skills, mcp, owner string }
		of := func(s alrt.LaunchSpec) view {
			return view{s.Credential, s.Provider, s.Model, s.Tuning, envValue(s.Env, "ALCOVE_PLUGIN_SKILL_DIRS"), envValue(s.Env, MCPConfigEnv), s.Owner}
		}
		domain := map[string][]string{
			"credential": {"c1", "c2"}, "provider": {"anthropic", "custom"}, "model": {"m1", "m2"},
			"tuning": {"", "t1"}, "owner": {"", "@prop/o"}, "skills": {"", "/skills/1", "/skills/2"}, "mcp": {"", "/mcp/1"},
		}
		fields := []string{"credential", "provider", "model", "tuning", "owner", "skills", "mcp"}
		cur := map[string]string{}
		for _, f := range fields {
			cur[f] = rapid.SampledFrom(domain[f]).Draw(t, f)
		}
		var prev *alrt.Process
		var prevView view
		n := rapid.IntRange(1, 6).Draw(t, "opens")
		for i := 0; i < n; i++ {
			if i > 0 {
				// Change one thing (or nothing) at a time, as the user does.
				if f := rapid.SampledFrom(append([]string{"nothing"}, fields...)).Draw(t, "change"); f != "nothing" {
					cur[f] = rapid.SampledFrom(domain[f]).Draw(t, f)
				}
			}
			spec := alrt.LaunchSpec{
				Profile: w.Profile, Cwd: w.Dir, Kind: "fake", ReadyTimeout: 20 * time.Second,
				Credential: cur["credential"], Provider: cur["provider"], Model: cur["model"], Tuning: cur["tuning"], Owner: cur["owner"],
			}
			// Manager.Ensure takes the provider's command but not its
			// variables (the app's launch adds those): pass them here.
			spec.Env = []string{"ALCOVE_PROP_FAKE_RUNTIME=1", "FAKE_INIT_MS=0", "GORACE=atexit_sleep_ms=0"}
			if s := cur["skills"]; s != "" {
				spec.Env = append(spec.Env, "ALCOVE_PLUGIN_SKILL_DIRS="+s)
			}
			if m := cur["mcp"]; m != "" {
				spec.Env = append(spec.Env, MCPConfigEnv+"="+m)
			}
			want := of(spec)
			p, err := a.ensure(context.Background(), spec)
			if err != nil {
				t.Fatalf("open %d: %v", i, err)
			}
			if p.Stopping() {
				t.Fatalf("open %d returned a runtime being stopped", i)
			}
			if got := of(p.Spec); got != want {
				t.Fatalf("open %d asked for %+v, got a runtime on %+v", i, want, got)
			}
			if prev != nil && want == prevView && p != prev {
				t.Fatalf("open %d restarted the runtime although nothing changed (%+v)", i, want)
			}
			prev, prevView = p, want
		}
	})
}

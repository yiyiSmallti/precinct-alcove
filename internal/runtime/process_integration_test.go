package runtime

// Failure modes: the default key aliases dsh; dsh remains reserved/builtin;
// launch accepts an empty command; inherited/plugin env forges host values;
// native providers receive package roots; stop fails to reap the process.
// Real subprocesses speak the runtime protocol. Set ALCOVE_A1_REPORT_DIR to
// retain their selected, synthetic environment observations as JSON artifacts.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

type runtimeProcessHelper struct{}

func (runtimeProcessHelper) Request(_ context.Context, method string, _ json.RawMessage) (any, error) {
	switch method {
	case "initialize":
		return map[string]any{"serverInfo": map[string]string{"name": "a1-process", "version": "1"}}, nil
	case "shutdown":
		go func() { time.Sleep(20 * time.Millisecond); os.Exit(0) }()
		return map[string]any{}, nil
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method}
}

func (runtimeProcessHelper) Notify(string, json.RawMessage) {}

func TestRuntimeProcessHelper(t *testing.T) {
	if os.Getenv("ALCOVE_A1_RUNTIME_HELPER") != "1" {
		return
	}
	values := map[string]string{}
	for _, key := range []string{"ALCOVE_NODE", "ALCOVE_DATA_DIR", "ALCOVE_RUNTIME_MODULES", "ALCOVE_PROFILE", "ALCOVE_PLUGIN_PACKAGES", "ALCOVE_PLUGIN_SKILL_DIRS"} {
		for _, kv := range os.Environ() {
			k, v, _ := strings.Cut(kv, "=")
			if strings.EqualFold(k, key) {
				values[k] = v
			}
		}
	}
	b, _ := json.MarshalIndent(values, "", "  ")
	if err := os.WriteFile(os.Getenv("ALCOVE_A1_ENV_REPORT"), b, 0o600); err != nil {
		os.Exit(2)
	}
	if err := jsonrpc.New(os.Stdin, os.Stdout, runtimeProcessHelper{}).Serve(context.Background()); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

func TestRuntimeProviderProcesses(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	reports := os.Getenv("ALCOVE_A1_REPORT_DIR")
	if reports == "" {
		reports = t.TempDir()
	}
	if err := os.MkdirAll(reports, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"ALCOVE_NODE", "ALCOVE_DATA_DIR", "ALCOVE_RUNTIME_MODULES", "ALCOVE_PROFILE", "ALCOVE_PLUGIN_PACKAGES", "ALCOVE_PLUGIN_SKILL_DIRS"} {
		t.Setenv(key, "inherited")
	}
	m := &Manager{Node: exe, DataDir: "host-data", RuntimeModules: "host-modules", IndexBin: exe}
	t.Cleanup(m.StopAll)
	providers := m.Providers()
	if len(providers) != 1 || providers[0].Kind != KindIndex || !providers[0].Builtin || !providers[0].Ready {
		t.Fatalf("builtin providers = %+v", providers)
	}
	if err := m.RegisterProvider(ProviderSpec{Kind: KindIndex, Command: exe}); err == nil {
		t.Fatal("index must remain reserved")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, mode := range []string{"managed", "native"} {
		t.Run(mode, func(t *testing.T) {
			if err := m.RegisterProvider(ProviderSpec{Kind: "dsh", Plugin: "@precinct/dsh", Mode: mode, Command: exe, Args: []string{"-test.run=^TestRuntimeProcessHelper$"}}); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(reports, "runtime-"+mode+".json")
			spec := LaunchSpec{
				Kind: "dsh", Profile: "ws-a1", Cwd: t.TempDir(), IdleTimeout: -1,
				Node: "forged-node", DataDir: "forged-data", RuntimeModules: "forged-modules",
				Env: []string{"ALCOVE_A1_RUNTIME_HELPER=1", "ALCOVE_A1_ENV_REPORT=" + file,
					"ALCOVE_NODE=forged", "alcove_node=forged", "ALCOVE_DATA_DIR=forged", "ALCOVE_PROFILE=forged",
					"ALCOVE_RUNTIME_MODULES=forged", "ALCOVE_PLUGIN_PACKAGES=forged", "alcove_plugin_packages=forged", "ALCOVE_PLUGIN_SKILL_DIRS=forged"},
				HostEnv: []string{"ALCOVE_PLUGIN_PACKAGES=host-packages", "ALCOVE_PLUGIN_SKILL_DIRS=host-skills"},
			}
			p, err := m.Ensure(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]string
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"ALCOVE_NODE": exe, "ALCOVE_DATA_DIR": "host-data", "ALCOVE_RUNTIME_MODULES": "host-modules", "ALCOVE_PROFILE": "ws-a1"}
			// Native gets the host's skill folders too (ADR 0011 决定 7), never the package list.
			want["ALCOVE_PLUGIN_SKILL_DIRS"] = "host-skills"
			if mode == "managed" {
				want["ALCOVE_PLUGIN_PACKAGES"] = "host-packages"
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("process env = %v, want %v", got, want)
			}
			if m.Get(Key{Profile: spec.Profile, Cwd: spec.Cwd, Kind: "dsh"}) != p || len(m.List()) != 1 {
				t.Fatal("registered dsh process was not tracked")
			}
			reused, err := m.Ensure(ctx, spec)
			if err != nil || reused != p {
				t.Fatalf("process reuse: %p, %v", reused, err)
			}
			if err := m.UnregisterProvider("@precinct/dsh", "dsh"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-p.Exited():
			case <-ctx.Done():
				t.Fatal("unregister left the runtime alive")
			}
		})
	}
	t.Run("default-index", func(t *testing.T) {
		file := filepath.Join(reports, "runtime-index.json")
		spec := LaunchSpec{Command: exe, Args: []string{"-test.run=^TestRuntimeProcessHelper$"}, Profile: "index-profile", Cwd: t.TempDir(), IdleTimeout: -1,
			Env: []string{"ALCOVE_A1_RUNTIME_HELPER=1", "ALCOVE_A1_ENV_REPORT=" + file, "ALCOVE_PLUGIN_PACKAGES=forged"}}
		p, err := m.Ensure(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		if p.Spec.Kind != KindIndex || m.Get(Key{Profile: spec.Profile, Cwd: spec.Cwd, Kind: KindIndex}) != p || m.Get(Key{Profile: spec.Profile, Cwd: spec.Cwd}) != p {
			t.Fatal("empty and explicit Index keys must resolve to the same process")
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var values map[string]string
		if err := json.Unmarshal(b, &values); err != nil {
			t.Fatal(err)
		}
		if _, ok := values["ALCOVE_PLUGIN_PACKAGES"]; ok {
			t.Fatal("plugin env forged package roots without HostEnv")
		}
		if err := m.Stop(Key{Profile: spec.Profile, Cwd: spec.Cwd}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("missing-command", func(t *testing.T) {
		cleaned := 0
		if _, err := Launch(ctx, LaunchSpec{OnCleanup: func() { cleaned++ }}); err == nil || cleaned != 1 {
			t.Fatalf("missing command: err=%v, cleanup=%d", err, cleaned)
		}
	})
}

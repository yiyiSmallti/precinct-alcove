//go:build e2e && !windows

package shell

// 设置 › Agent shows each agent once: whether its runtime plugin is ready
// is told on its row, not in a second list of runtimes.
//
// Failure modes: an installed runtime plugin whose runtime never registered
// is invisible on the page (the default runtime offers only Index and says
// nothing); the page still lists runtimes a second time; the row's setup
// button does not lead to the plugin's settings; once the plugin registers,
// the row and the default runtime picker do not follow.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

func TestAgentRuntimesUnifiedEndToEnd(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	build := func(pkg string) string {
		t.Helper()
		bin := filepath.Join(work, filepath.Base(pkg))
		cmd := exec.Command("go", "build", "-o", bin, pkg)
		cmd.Dir = filepath.Join("..", "..")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", pkg, err, out)
		}
		return bin
	}
	sidecarBin, runtimeBin := build("./e2e/fakeplugin"), build("./e2e/fakeruntime")
	commands := filepath.Join(work, "commands")
	must(os.Mkdir(commands, 0o700))
	const plugin = "@precinct/pi"
	t.Setenv("FAKE_PLUGIN_NAME", plugin)
	t.Setenv("FAKE_PLUGIN_CMDDIR", commands)
	t.Setenv("FAKE_RUNTIME_LOG", filepath.Join(work, "prompts.log"))
	// No agent command on PATH: the page's rows come from the plugin alone.
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("SHELL", "/bin/sh")

	pub, key, err := ed25519.GenerateKey(nil)
	must(err)
	archive := filepath.Join(work, "precinct-pi-1.0.0.tgz")
	manifest, err := json.Marshal(map[string]any{
		"name": plugin, "version": "1.0.0",
		"alcove": map[string]any{"protocol": 1, "host": "^0.1.0", "profiles": []string{},
			"capabilities": []string{"runtime_provider"}, "sidecar": map[string]string{runtime.GOOS: "bin/sidecar"}},
	})
	must(err)
	bin, err := os.ReadFile(sidecarBin)
	must(err)
	f, err := os.Create(archive)
	must(err)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range []struct {
		name string
		data []byte
		mode int64
	}{{"package/package.json", manifest, 0o644}, {"package/bin/sidecar", bin, 0o755}} {
		must(tw.WriteHeader(&tar.Header{Name: file.name, Size: int64(len(file.data)), Mode: file.mode}))
		_, err := tw.Write(file.data)
		must(err)
	}
	must(tw.Close())
	must(gz.Close())
	must(f.Close())
	signature, err := sig.Sign(archive, key)
	must(err)
	must(os.WriteFile(archive+".sig", []byte(signature), 0o600))

	var s *Shell
	a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: "0.1.0",
		Preinstall: []string{archive}, TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		PluginsChanged: func() { s.PluginsChanged() }, RuntimesChanged: func() { s.RuntimesChanged() }})
	must(err)
	s = New(a)
	a.OnSidecarState = s.OnSidecarState
	t.Cleanup(a.Close)
	must(a.Start(context.Background()))
	s.reload()
	tt := ui.NewTester(s.View, 1280, 900)

	screens := os.Getenv("ALCOVE_SCREENS")
	if screens == "" {
		screens = filepath.Join(work, "screens")
	}
	must(os.MkdirAll(screens, 0o755))
	n := 0
	shot := func(name string) {
		t.Helper()
		tt.Frame()
		n++
		f, err := os.Create(filepath.Join(screens, fmt.Sprintf("%02d-%s.png", n, name)))
		must(err)
		must(png.Encode(f, tt.Image()))
		must(f.Close())
	}
	openAgents := func() {
		s.mu.Lock()
		s.page, s.prefs.tab = PageSettings, tabAgents
		s.mu.Unlock()
		tt.Frame()
	}

	// 1. Installed, not registered: one row, not ready, and the default
	// runtime says why Pi is missing from it.
	until(t, tt, s, func() bool {
		_, ok := s.runtimePlugin("pi")
		return ok
	})
	openAgents()
	until(t, tt, s, func() bool { return s.agents.report != nil && !s.agents.detecting })
	tt.Frame()
	shot("pi-not-ready")
	for _, want := range []string{"Pi", "运行时未就绪", "Pi 的运行时就绪后才能选，见下方 Agent 列表"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %v", want, tt.Texts())
		}
	}
	for _, gone := range []string{"已安装的运行时", "运行时管理与任务默认设置"} {
		if tt.HasText(gone) {
			t.Fatalf("runtimes still listed a second time (%q): %v", gone, tt.Texts())
		}
	}
	s.mu.Lock()
	opts, _ := s.defaultRuntimeOptions(s.settings.DefaultRuntime, "")
	s.mu.Unlock()
	if len(opts) != 1 {
		t.Fatalf("default runtime offers %v before Pi is ready", opts)
	}

	// 2. The row's button opens the plugin's own settings.
	must(tt.Click("Pi 运行时设置"))
	tt.Frame()
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page != pagePlugin+plugin {
		t.Fatalf("runtime settings opened %q", page)
	}
	shot("pi-plugin-page")

	// 3. The plugin registers its runtime: the row and the picker follow.
	call, err := json.Marshal(map[string]any{"method": "runtime.register", "params": map[string]any{"kind": "pi", "title": "Pi", "command": runtimeBin}})
	must(err)
	must(os.WriteFile(filepath.Join(commands, "1.json"), call, 0o600))
	until(t, tt, s, func() bool { return s.runtimeKindReady("pi") })
	openAgents()
	shot("pi-ready")
	if !tt.HasText("运行时已就绪") || tt.HasText("运行时未就绪") || tt.HasText("的运行时就绪后才能选") {
		t.Fatalf("row did not follow registration: %v", tt.Texts())
	}
	s.mu.Lock()
	opts, _ = s.defaultRuntimeOptions(s.settings.DefaultRuntime, "")
	s.mu.Unlock()
	var labels []string
	for _, o := range opts {
		labels = append(labels, o.label)
	}
	if !strings.Contains(strings.Join(labels, "|"), "Pi") {
		t.Fatalf("default runtime does not offer Pi once ready: %v", labels)
	}
}

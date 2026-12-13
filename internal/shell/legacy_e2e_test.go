//go:build e2e

package shell

// Failure modes: legacy metadata changes kind; a missing/stopped provider accepts
// input; a saved transcript disappears; registration is mistaken for installation;
// reinstall ignores signature checks or the bundled archive; a missing default
// silently selects Index; new dsh tasks retain an ambiguous empty runtime;
// a misnamed archive wins selection or a corrupt matching archive is hidden.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestLegacyRuntimeUIEndToEnd(t *testing.T) {
	t.Run("state-install-selector-errors", func(t *testing.T) { legacyRuntimeUIEndToEnd(t, false) })
	t.Run("resume-and-explicit-new-task", func(t *testing.T) { legacyRuntimeUIEndToEnd(t, true) })
}

func legacyRuntimeUIEndToEnd(t *testing.T, resume bool) {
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
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		cmd := exec.Command("go", "build", "-o", bin, pkg)
		cmd.Dir = filepath.Join("..", "..")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", pkg, err, out)
		}
		return bin
	}
	sidecarBin, runtimeBin := build("./e2e/fakeplugin"), build("./e2e/fakeruntime")
	commands := filepath.Join(work, "commands")
	must(os.Mkdir(commands, 0700))
	log := filepath.Join(work, "prompts.log")
	t.Setenv("FAKE_PLUGIN_NAME", legacyDSHPlugin)
	t.Setenv("FAKE_PLUGIN_CMDDIR", commands)
	t.Setenv("FAKE_RUNTIME_LOG", log)
	pub, key, err := ed25519.GenerateKey(nil)
	must(err)
	archive := filepath.Join(work, "precinct-dsh-1.0.0.tgz")
	manifest, err := json.Marshal(map[string]any{
		"name": legacyDSHPlugin, "version": "1.0.0",
		"alcove": map[string]any{"protocol": 1, "host": "^0.1.0", "profiles": []string{},
			"capabilities": []string{"runtime_provider"}, "sidecar": map[string]string{runtime.GOOS: "bin/sidecar"}},
	})
	must(err)
	bin, err := os.ReadFile(sidecarBin)
	must(err)
	pack := func(manifest []byte) {
		f, err := os.Create(archive)
		must(err)
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for _, file := range []struct {
			name string
			data []byte
			mode int64
		}{{"package/package.json", manifest, 0644}, {"package/bin/sidecar", bin, 0755}} {
			must(tw.WriteHeader(&tar.Header{Name: file.name, Size: int64(len(file.data)), Mode: file.mode}))
			_, err := tw.Write(file.data)
			must(err)
		}
		must(tw.Close())
		must(gz.Close())
		must(f.Close())
	}
	pack(manifest)
	signature, err := sig.Sign(archive, key)
	must(err)
	must(os.WriteFile(archive+".sig", []byte(signature), 0600))
	// This valid dsh package has an unrelated filename and must not be selected.
	decoy := filepath.Join(work, "precinct-dsh-helper-1.0.0.tgz")
	packed, err := os.ReadFile(archive)
	must(err)
	must(os.WriteFile(decoy, packed, 0600))
	must(os.WriteFile(decoy+".sig", []byte(signature), 0600))
	var s *Shell
	a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: "0.1.0",
		Preinstall: []string{decoy, archive}, TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		PluginsChanged: func() { s.PluginsChanged() }, RuntimesChanged: func() { s.RuntimesChanged() }})
	must(err)
	s = New(a)
	a.OnSidecarState = s.OnSidecarState
	t.Cleanup(a.Close)
	must(os.Mkdir(filepath.Join(work, "workspace"), 0700))
	ws, err := a.Workspaces.Create("Legacy", filepath.Join(work, "workspace"))
	must(err)
	meta := tasks.Task{ID: "task-legacy-dsh", Title: "Legacy dsh", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	snap := events.Snapshot{Entries: []events.Entry{{Key: "user", Kind: events.User, Text: "Legacy transcript is readable."}}}
	if seed := os.Getenv("ALCOVE_LEGACY_UI_SEED"); seed != "" {
		var index struct{ Workspaces map[string][]tasks.Task }
		must(fsutil.ReadJSON(filepath.Join(seed, "data", "tasks.json"), &index))
		if len(index.Workspaces) != 1 {
			t.Fatal("expected a single legacy seed workspace")
		}
		for id, list := range index.Workspaces {
			if len(list) != 1 {
				t.Fatal("expected a single legacy seed task")
			}
			meta = list[0]
			store := tasks.Store{Dir: filepath.Join(seed, "data", "tasks")}
			must(store.LoadTranscript(id, meta.ID, &snap))
		}
	}
	if meta.Runtime != "" || len(snap.Entries) == 0 {
		t.Fatal("fixture must contain a legacy empty-runtime task and a saved transcript")
	}
	must(a.Tasks.Put(ws.ID, meta))
	must(a.Tasks.SaveTranscript(ws.ID, meta.ID, snap))
	// A previous user uninstall must not suppress this explicit reinstall.
	must(fsutil.WriteJSON(filepath.Join(a.Layout.Plugins(), "preinstalled.json"), []string{legacyDSHPlugin}, 0600))
	s.reload()
	s.mu.Lock()
	v := s.view(ws.ID)
	s.openTask(v, meta.ID)
	tk := v.tasks[meta.ID]
	s.mu.Unlock()
	tt := ui.NewTester(s.View, 1280, 900)
	shot := func(name string) {
		t.Helper()
		tt.Frame()
		if dir := os.Getenv("ALCOVE_LEGACY_SCREENS"); dir != "" {
			must(os.MkdirAll(dir, 0700))
			f, err := os.Create(filepath.Join(dir, name+".png"))
			must(err)
			must(png.Encode(f, tt.Image()))
			must(f.Close())
		}
	}
	blocked := func() {
		t.Helper()
		_ = tt.Click("消息")
		tt.Type("must not enter")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		s.mu.Lock()
		defer s.mu.Unlock()
		if tk.input != "" || tk.starting || tk.meta.Runtime != "" || len(tk.session.Entries) != len(snap.Entries) {
			t.Fatal("read-only input changed task or transcript")
		}
	}
	shot("legacy-uninstalled")
	if !tt.HasText(snap.Entries[0].Text) || !tt.HasText("运行环境已经不在了") {
		t.Fatalf("missing transcript/read-only UI: %v", tt.Texts())
	}
	blocked()
	must(tt.Click("重新安装 Index 运行环境"))
	until(t, tt, s, func() bool { return !s.legacyInstalling && s.legacyDSHState() == legacyPreparing })
	shot("legacy-preparing")
	if !tt.HasText(legacyDSHPreparingTitle) {
		t.Fatal("installed but unregistered provider was not shown as preparing")
	}
	blocked()
	call, err := json.Marshal(map[string]any{"method": "runtime.register", "params": map[string]any{"kind": "dsh", "title": "dsh", "command": runtimeBin}})
	must(err)
	must(os.WriteFile(filepath.Join(commands, "1.json"), call, 0600))
	until(t, tt, s, func() bool { return s.legacyDSHState() == legacyReady })
	shot("legacy-ready")
	if resume {
		must(a.Start(context.Background()))
		_, err = a.Creds.AddCustom("Fixture", "http://127.0.0.1:1/v1", "openai-completions", "fixture", "fixture")
		must(err)
		s.reload()
		tt.Frame()
		must(tt.Click("消息"))
		tt.Type("continue legacy")
		tt.Key(0, ui.KeyEnter)
		until(t, tt, s, func() bool {
			raw, _ := os.ReadFile(log)
			return !tk.starting && strings.Contains(string(raw), "prompt "+meta.ID+" ")
		})
		if tk.err != "" || tk.meta.Runtime != "" {
			t.Fatalf("legacy resume changed binding or failed: %s", tk.err)
		}
		s.mu.Lock()
		s.settings.DefaultRuntime = "dsh"
		s.newTask(ws.ID)
		s.mu.Unlock()
		tt.Frame()
		must(tt.Click("消息"))
		tt.Type("new explicit dsh")
		tt.Key(0, ui.KeyEnter)
		until(t, tt, s, func() bool {
			n := v.tasks[v.current]
			if n == nil || n.meta.Runtime != "dsh" || n.starting {
				return false
			}
			stored, ok := a.Tasks.Get(ws.ID, n.meta.ID)
			return ok && stored.Runtime == "dsh"
		})
		return
	}
	must(tt.Click("消息"))
	tt.Type("ready draft")
	tt.Frame()
	if tk.input != "ready draft" {
		t.Fatal("ready legacy task did not accept input")
	}
	s.mu.Lock()
	tk.input = ""
	s.mu.Unlock()
	a.Sidecars.Stop(context.Background(), legacyDSHPlugin)
	tt.Frame()
	shot("legacy-stopped")
	blocked()
	must(a.UninstallPlugin(context.Background(), legacyDSHPlugin))
	s.reloadPlugins()
	s.mu.Lock()
	s.settings.DefaultRuntime = "dsh"
	s.newTask(ws.ID)
	s.mu.Unlock()
	shot("default-dsh-missing")
	if !tt.HasText("dsh（未安装）") || s.settings.DefaultRuntime != "dsh" {
		t.Fatalf("missing default silently changed: %v", tt.Texts())
	}
	must(tt.Click("消息"))
	tt.Type("keep this draft")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if v.current != "" || v.draft != "keep this draft" {
		t.Fatal("missing default started a task or discarded the draft")
	}
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabRuntimes
	s.mu.Unlock()
	shot("settings-default-dsh-missing")
	if !tt.HasText("dsh（未安装）") || s.settings.DefaultRuntime != "dsh" {
		t.Fatal("settings selector dropped the missing configured default")
	}
	s.mu.Lock()
	s.openTask(v, meta.ID)
	s.mu.Unlock()
	// The same button must fail visibly for missing and invalid local packages.
	must(os.Rename(archive, archive+".away"))
	tt.Frame()
	must(tt.Click("重新安装 Index 运行环境"))
	until(t, tt, s, func() bool { return !s.legacyInstalling && s.legacyInstallErr != "" })
	if !strings.Contains(s.legacyInstallErr, "读取插件包失败") {
		t.Fatalf("matching missing archive was ignored: %s", s.legacyInstallErr)
	}
	must(os.Rename(archive+".away", archive))
	must(os.WriteFile(archive+".sig", []byte("invalid"), 0600))
	tt.Frame()
	must(tt.Click("重新安装 Index 运行环境"))
	until(t, tt, s, func() bool { return !s.legacyInstalling && s.legacyInstallErr != "" })
	shot("legacy-reinstall-error")
	// A valid signature over corrupt bytes must reach the archive reader.
	must(os.WriteFile(archive, []byte("corrupt archive"), 0600))
	signature, err = sig.Sign(archive, key)
	must(err)
	must(os.WriteFile(archive+".sig", []byte(signature), 0600))
	tt.Frame()
	must(tt.Click("重新安装 Index 运行环境"))
	until(t, tt, s, func() bool { return !s.legacyInstalling && s.legacyInstallErr != "" })
	if !strings.Contains(s.legacyInstallErr, "读取插件包失败") {
		t.Fatalf("corrupt matching archive was hidden or replaced: %s", s.legacyInstallErr)
	}
	shot("legacy-corrupt-bundled-archive")
	// A correctly named, signed archive must still declare the requested name.
	pack([]byte(strings.ReplaceAll(string(manifest), legacyDSHPlugin, "@precinct/other")))
	signature, err = sig.Sign(archive, key)
	must(err)
	must(os.WriteFile(archive+".sig", []byte(signature), 0600))
	tt.Frame()
	must(tt.Click("重新安装 Index 运行环境"))
	until(t, tt, s, func() bool { return !s.legacyInstalling && s.legacyInstallErr != "" })
	if !strings.Contains(s.legacyInstallErr, "随包插件已改变") {
		t.Fatalf("matching filename bypassed the package name check: %s", s.legacyInstallErr)
	}
	blocked()
	if list, err := a.Plugins.List(); err != nil || len(list) != 0 {
		t.Fatalf("invalid bundled package installed: %v %v", list, err)
	}
	if len(a.RunningRuntimes()) != 0 {
		t.Fatal("uninstall left the legacy provider running")
	}
}

//go:build e2e

// Standalone phase-one failure modes (listed before implementation):
//   - startup, workspace creation or bridge refresh spawns missing dsh/pnpm;
//   - an unselected personal conversation is saved as dsh instead of Index;
//   - Index or the catalog still resolves pi-ai through the dsh tree;
//   - the UI sends no real request to the fake model or never shows its reply;
//   - missing dsh is advertised as ready, or profile/plugin setup is attempted;
//   - a plugin install without dsh is refused before inspecting the archive;
//   - the optional-dsh notice repeats for each workspace/refresh;
//   - new daily/scheduled tasks do not inherit the Index default, or old empty-runtime tasks are rewritten
//     or launched on Index when dsh is present.
//
// Writes e2e/report/standalone.md. No real credentials or external model calls.
package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

func TestStandalone(t *testing.T) {
	node, index, modules := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_INDEX_BIN"), os.Getenv("ALCOVE_RUNTIME_MODULES")
	if node == "" || index == "" || modules == "" {
		t.Skip("set ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES (scratch npm install of pi-ai)")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the process recorder uses a POSIX shell")
	}
	for _, p := range []string{node, index, filepath.Join(modules, "@earendil-works", "pi-ai", "package.json")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
	index, _ = filepath.Abs(index)
	modules, _ = filepath.Abs(modules)
	r := &report{t: t, title: "Alcove standalone phase 1：无 dsh 个人工作区与旧任务兼容", file: "standalone.md"}
	defer r.write(fmt.Sprintf("pi-ai 1.8.0 · %s/%s · %s\n\n复现：先在临时 prefix 用 npm 安装 @earendil-works/pi-ai@1.8.0；设置 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES。兼容用例另设 ALCOVE_E2E_DSH 指向临时安装的 @deepseek-ai/dsh@0.2.1-rc.5/lib/bin.js。运行 `go test -tags e2e ./e2e -run '^TestStandalone$' -count=1 -v`。无 dsh 子用例会主动清空或替换 ALCOVE_E2E_DSH。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	check := func(name string, ok bool, detail string) {
		t.Helper()
		var err error
		if !ok {
			err = fmt.Errorf("assertion failed: %s", detail)
		}
		r.step(name, err, detail)
	}
	for _, mode := range []string{"unset", "nonexistent"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			work := shortTemp(t)
			bin := ""
			if mode == "nonexistent" {
				bin = filepath.Join(work, "absent-dsh", "lib", "bin.js")
			}
			t.Setenv("ALCOVE_E2E_DSH", bin)
			// A poisoned inherited path proves Launch passes Config.RuntimeModules.
			t.Setenv("ALCOVE_RUNTIME_MODULES", filepath.Join(work, "wrong-modules"))
			recorder, starts := standaloneNode(t, work, node)
			trapDir := filepath.Join(work, "tools")
			if err := os.MkdirAll(trapDir, 0700); err != nil {
				t.Fatal(err)
			}
			pnpmLog := filepath.Join(work, "pnpm-starts")
			if err := os.WriteFile(filepath.Join(trapDir, "pnpm"), []byte(fmt.Sprintf("#!/bin/sh\necho called >> %q\nexit 99\n", pnpmLog)), 0700); err != nil {
				t.Fatal(err)
			}
			model, err := fakeopenai.Start()
			if err != nil {
				t.Fatal(err)
			}
			defer model.Close()
			model.Pick = func(parts []string) string {
				for _, part := range parts {
					if strings.Contains(part, "STANDALONE-PERSONAL-TURN") {
						return "STANDALONE-PERSONAL-TURN"
					}
				}
				return "missing standalone prompt"
			}
			sh := shell.New(nil)
			a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), Node: recorder, DSHBin: bin, IndexBin: index, RuntimeModules: modules, ToolDirs: []string{trapDir}, Secrets: &memSecrets{m: map[string][]byte{}}})
			if err != nil {
				t.Fatal(err)
			}
			sh.App = a
			a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
			err = a.Start(ctx)
			r.step(mode+": app starts", err, "no dsh binary")
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			cred, err := a.Creds.AddCustom("standalone fake", model.URL+"/v1", "openai-completions", "standalone-test-key", "e2e-chat-model")
			if err != nil {
				t.Fatal(err)
			}
			st, _ := a.Settings()
			st.DefaultCredential = cred.ID
			if err := a.SaveSettings(st); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(work, "workspace")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			ws, err := a.CreateWorkspace(ctx, "Standalone", dir)
			r.step(mode+": personal workspace created", err, "without dsh profile")
			if err != nil {
				t.Fatal(err)
			}
			a.RefreshBridge(ctx, ws.ID)
			a.RefreshBridge(ctx, ws.ID)
			_, profileErr := os.Stat(a.CLI.ProfileDir(ws.Profile))
			check(mode+": no profile assembled", os.IsNotExist(profileErr), "profile absent after create and repeated RefreshBridge")
			logBytes, _ := os.ReadFile(filepath.Join(a.Layout.Logs(), "plugins.log"))
			check(mode+": missing-dsh notice once", strings.Count(string(logBytes), "dsh 未安装；跳过") == 1, "one notice across startup/create/refresh")
			var dshReady, indexReady, hasDSH bool
			for _, p := range a.AvailableRuntimes() {
				if p.Kind == "dsh" {
					hasDSH, dshReady = true, p.Ready
				}
				if p.Kind == "index" {
					indexReady = p.Ready
				}
			}
			check(mode+": runtime readiness", hasDSH && !dshReady && indexReady, "dsh present in list, ready=false; Index ready=true")
			m, ok := a.Catalog.Lookup("openai", "gpt-4o")
			check(mode+": catalog from independent modules", ok && m.Context == 128000, fmt.Sprintf("openai/gpt-4o context=%d", m.Context))
			deep, ok := a.Catalog.Lookup("deepseek-official", "deepseek-flash")
			check(mode+": official DeepSeek facts retained", ok && deep.Context == 1048576, "deepseek-flash context=1048576")
			check(mode+": new task defaults", a.DefaultRuntimeFor("") == "index" && a.DefaultRuntimeFor("daily") == "index" && a.DefaultRuntimeFor("schedule") == "index", "personal/daily/schedule=index")
			_, err = a.Plugins.Prepare(ctx, filepath.Join(work, "plugin.tgz"))
			check(mode+": plugin install inspects archive without dsh", errors.Is(err, os.ErrNotExist), fmt.Sprint(err))
			sh.Load()
			tt := ui.NewTester(sh.View, 1280, 1000)
			pump := func(cond func() bool) error {
				for end := time.Now().Add(35 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
					// The composer streams through a typewriter animation; Tester time
					// must advance even after the runtime has completed the turn.
					tt.Advance(25 * time.Millisecond)
					tt.Frame()
					if cond() {
						return nil
					}
				}
				return fmt.Errorf("UI timeout: %s", strings.Join(tt.Texts(), " / "))
			}
			if err := pump(func() bool { return tt.HasText("要做什么？") }); err != nil {
				t.Fatal(err)
			}
			if err := tt.Click("消息"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			const prompt = "STANDALONE-PERSONAL-TURN"
			tt.Type(prompt)
			tt.Frame()
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			err = pump(func() bool { return len(model.Bodies()) > 0 && tt.HasText("收到："+prompt) })
			r.step(mode+": composer → Index → fake model → reply", err, "default runtime left unselected; real Index process")
			if err != nil {
				t.Fatal(err)
			}
			list, err := a.Tasks.List(ws.ID)
			check(mode+": task persisted as index", err == nil && len(list) == 1 && list[0].Runtime == "index", "one task persisted with Runtime=index")
			old := tasks.Task{ID: "chat-old", Title: "old empty runtime"}
			if err := a.Tasks.Put(ws.ID, old); err != nil {
				t.Fatal(err)
			}
			_, err = a.OpenTaskRuntime(ctx, ws.ID, &old)
			check(mode+": old dsh task never silently falls back", err != nil && strings.Contains(err.Error(), "dsh"), fmt.Sprint(err))
			a.Close()
			calls, _ := os.ReadFile(starts)
			lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
			check(mode+": no dsh process spawned", len(lines) == 1 && strings.HasPrefix(lines[0], index+" --home "), "only Node entry: Index bin.js --home")
			moduleEnv, _ := os.ReadFile(starts + ".modules")
			check(mode+": configured modules injected", strings.TrimSpace(string(moduleEnv)) == modules, "inherited wrong-modules overridden by Config.RuntimeModules")
			_, err = os.Stat(pnpmLog)
			check(mode+": no pnpm process spawned", os.IsNotExist(err), "pnpm trap never called")
		})
	}
	t.Run("legacy-dsh", func(t *testing.T) {
		if os.Getenv("ALCOVE_E2E_DSH") == "" {
			r.skip("legacy empty Runtime launches dsh", "set ALCOVE_E2E_DSH to pinned 0.2.1-rc.5")
			t.Skip("dsh compatibility case needs ALCOVE_E2E_DSH")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		work := shortTemp(t)
		base := testCLI(t, work)
		ver, err := base.Version(ctx)
		if err != nil {
			t.Fatal(err)
		}
		check("compatibility runtime pinned", ver == "0.2.1-rc.5", ver)
		recorder, starts := standaloneNode(t, work, node)
		bridge, err := packDir(filepath.Join("..", "bridge"), work)
		if err != nil {
			t.Fatal(err)
		}
		a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), Node: recorder, DSHBin: base.Bin, IndexBin: index, RuntimeModules: modules, ToolDirs: base.ToolDirs, BridgeTgz: bridge, Secrets: &memSecrets{m: map[string][]byte{}}})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		model, err := fakeopenai.Start()
		if err != nil {
			t.Fatal(err)
		}
		defer model.Close()
		cred, err := a.Creds.AddCustom("legacy fake", model.URL+"/v1", "openai-completions", "standalone-test-key", "e2e-chat-model")
		if err != nil {
			t.Fatal(err)
		}
		st, _ := a.Settings()
		st.DefaultCredential = cred.ID
		if err := a.SaveSettings(st); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(work, "workspace")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		ws, err := a.CreateWorkspace(ctx, "Legacy", dir)
		if err != nil {
			t.Fatal(err)
		}
		old := tasks.Task{ID: "chat-legacy", Title: "legacy record"}
		if err := a.Tasks.Put(ws.ID, old); err != nil {
			t.Fatal(err)
		}
		stored, ok := a.Tasks.Get(ws.ID, old.ID)
		if !ok {
			t.Fatal("old record missing")
		}
		p, err := a.OpenTaskRuntime(ctx, ws.ID, &stored)
		if err == nil {
			_, err = p.PromptText(ctx, old.ID, "LEGACY-DSH-TURN")
		}
		if err == nil {
			err = p.Wait(ctx, old.ID)
		}
		r.step("old empty Runtime completes on real dsh", err, "dsh 0.2.1-rc.5 + fake model")
		if err != nil {
			t.Fatal(err)
		}
		stored, _ = a.Tasks.Get(ws.ID, old.ID)
		check("old record unchanged", stored.Runtime == "" && p.Spec.Kind == alrt.KindDSH, "Runtime remains empty; launched kind=dsh")
		check("legacy model request received", strings.Contains(strings.Join(model.Bodies(), "\n"), "LEGACY-DSH-TURN"), "real request reached local fake model")
		a.Close()
		calls, _ := os.ReadFile(starts)
		check("legacy process uses configured dsh entry", strings.Contains(string(calls), base.Bin+" --profile ") && !strings.Contains(string(calls), index+" --home "), "Node invocation recorded dsh --profile; no Index launch")
	})
}

func standaloneNode(t *testing.T, work, node string) (string, string) {
	t.Helper()
	wrapper, log := filepath.Join(work, "node-recorder"), filepath.Join(work, "node-starts")
	body := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\nprintf '%%s\\n' \"$ALCOVE_RUNTIME_MODULES\" >> %q\nexec %q \"$@\"\n", log, log+".modules", node)
	if err := os.WriteFile(wrapper, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return wrapper, log
}

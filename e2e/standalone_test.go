//go:build e2e

// Standalone phase-one failure modes (listed before implementation):
//   - startup or workspace creation spawns missing dsh/pnpm;
//   - an unselected personal conversation is saved as dsh instead of Index;
//   - Index or the catalog still resolves pi-ai through the dsh tree;
//   - the UI sends no real request to the fake model or never shows its reply;
//   - missing dsh is advertised as ready, or profile/plugin setup is attempted;
//   - a plugin install without dsh is refused before inspecting the archive;
//   - new daily/scheduled tasks do not inherit the Index default, or old empty-runtime tasks are rewritten
//     or silently launched on Index.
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
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

func TestStandalone(t *testing.T) {
	work := shortTemp(t)
	cfg := testConfig(t, work, app.Config{})
	node, index, modules := cfg.Node, cfg.IndexBin, cfg.RuntimeModules
	if runtime.GOOS == "windows" {
		t.Skip("the process recorder uses a POSIX shell")
	}
	r := &report{t: t, title: "Alcove standalone phase 1：无 dsh 个人工作区与旧任务兼容", file: "standalone.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	check := func(name string, ok bool, detail string) {
		t.Helper()
		var err error
		if !ok {
			err = fmt.Errorf("assertion failed: %s", detail)
		}
		r.step(name, err, detail)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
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
	t.Setenv("PATH", trapDir+string(os.PathListSeparator)+os.Getenv("PATH"))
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
	a := testApp(t, work, app.Config{Node: recorder, IndexBin: index, RuntimeModules: modules})
	sh.App = a
	a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
	err = a.Start(ctx)
	r.step("app starts", err, "no dsh binary")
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
	r.step("personal workspace created", err, "without dsh profile")
	if err != nil {
		t.Fatal(err)
	}
	_, profileErr := os.Stat(filepath.Join(a.Layout.LegacyDSHHome(), "profiles", ws.Profile))
	check("no profile assembled", os.IsNotExist(profileErr), "profile absent after workspace creation")
	providers := a.AvailableRuntimes()
	check("runtime readiness", len(providers) == 1 && providers[0].Kind == "index" && providers[0].Ready, "only Index is built in and ready")
	m, ok := a.Catalog.Lookup("openai", "gpt-4o")
	check("catalog from independent modules", ok && m.Context == 128000, fmt.Sprintf("openai/gpt-4o context=%d", m.Context))
	deep, ok := a.Catalog.Lookup("deepseek-official", "deepseek-flash")
	check("official DeepSeek facts retained", ok && deep.Context == 1048576, "deepseek-flash context=1048576")
	check("new task defaults", a.DefaultRuntimeFor("") == "index" && a.DefaultRuntimeFor("daily") == "index" && a.DefaultRuntimeFor("schedule") == "index", "personal/daily/schedule=index")
	_, err = a.Plugins.Prepare(ctx, filepath.Join(work, "plugin.tgz"))
	check("plugin install inspects archive without dsh", errors.Is(err, os.ErrNotExist), fmt.Sprint(err))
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
	r.step("composer → Index → fake model → reply", err, "default runtime left unselected; real Index process")
	if err != nil {
		t.Fatal(err)
	}
	list, err := a.Tasks.List(ws.ID)
	check("task persisted as index", err == nil && len(list) == 1 && list[0].Runtime == "index", "one task persisted with Runtime=index")
	old := tasks.Task{ID: "chat-old", Title: "old empty runtime"}
	if err := a.Tasks.Put(ws.ID, old); err != nil {
		t.Fatal(err)
	}
	_, err = a.OpenTaskRuntime(ctx, ws.ID, &old)
	check("old dsh task never silently falls back", err != nil && strings.Contains(err.Error(), "dsh"), fmt.Sprint(err))
	// The wrapper logs a launch's command, then its modules: a launch that
	// is starting (the built-in adapters start as the session does) may
	// have written only the first. Read once both agree.
	var lines, moduleLines []string
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		calls, _ := os.ReadFile(starts)
		moduleEnv, _ := os.ReadFile(starts + ".modules")
		lines = strings.Split(strings.TrimSpace(string(calls)), "\n")
		moduleLines = strings.Split(strings.TrimSpace(string(moduleEnv)), "\n")
		mail := false
		for _, line := range lines {
			mail = mail || nodeLaunchKind(line, index) == "mail"
		}
		if mail && len(lines) == len(moduleLines) || time.Now().After(deadline) {
			break
		}
	}
	var indexLaunches, mailLaunches, otherLaunches []string
	for _, line := range lines {
		switch nodeLaunchKind(line, index) {
		case "index":
			indexLaunches = append(indexLaunches, line)
		case "mail":
			mailLaunches = append(mailLaunches, line)
		case "pdf":
		default:
			otherLaunches = append(otherLaunches, line)
		}
	}
	check("no dsh process spawned", len(indexLaunches) == 1 && len(mailLaunches) == 1 && len(otherLaunches) == 0,
		fmt.Sprintf("only Index bin.js --home and the built-in mail adapter: %q", lines))
	modulesOK := len(moduleLines) == len(lines)
	for _, line := range moduleLines {
		modulesOK = modulesOK && line == modules
	}
	check("configured modules injected", modulesOK, fmt.Sprintf("every Node launch gets %s: %q", modules, moduleLines))
	_, err = os.Stat(pnpmLog)
	check("no pnpm process spawned", os.IsNotExist(err), "pnpm trap never called")
}

func standaloneNode(t *testing.T, work, node string) (string, string) {
	t.Helper()
	wrapper, log := filepath.Join(work, "node-recorder"), filepath.Join(work, "node-starts")
	// Keep one recorded line per launch: Node MCP adapters carry their script
	// in an argument, newlines and all. Adapters start side by side (mail and
	// PDF), so each launch writes its lines under a lock; otherwise two
	// launches can interleave into one line.
	lock := log + ".lock"
	body := fmt.Sprintf("#!/bin/sh\nwhile ! mkdir %q 2>/dev/null; do sleep 0.01; done\nprintf '%%s\\n' \"$*\" | tr '\\n' ' ' >> %q\nprintf '\\n' >> %q\nprintf '%%s\\n' \"$ALCOVE_RUNTIME_MODULES\" >> %q\nrmdir %q\nexec %q \"$@\"\n", lock, log, log, log+".modules", lock, node)
	if err := os.WriteFile(wrapper, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return wrapper, log
}

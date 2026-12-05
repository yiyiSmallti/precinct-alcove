//go:build e2e

// Device failures: dsh is visible or starts briefly, the signed daily package
// is missing from the install records, or the bot's Index lacks its MCP server.
package e2e

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

//go:embed device-start.cjs
var deviceProbe []byte

func testHost(t *testing.T, work string) app.Config {
	t.Helper()
	node, index, modules := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_INDEX_BIN"), os.Getenv("ALCOVE_RUNTIME_MODULES")
	if node == "" || index == "" || modules == "" {
		t.Skip("set ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES")
	}
	if path, err := exec.LookPath("dsh"); err == nil {
		t.Fatalf("remove dsh from device PATH: %s", path)
	}
	if os.Getenv("ALCOVE_E2E_DSH") != "" || os.Getenv("ALCOVE_E2E_TOOLDIR") != "" {
		t.Fatal("unset ALCOVE_E2E_DSH and ALCOVE_E2E_TOOLDIR on the device")
	}
	for _, path := range []string{node, index, filepath.Join(modules, "@earendil-works", "pi-ai", "dist", "index.js")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(path) {
			t.Fatalf("use an absolute runtime path: %s", path)
		}
	}
	// Record at Node startup so a dsh CLI that exits between ps samples is visible.
	probe := filepath.Join(work, "device-start.cjs")
	if err := os.WriteFile(probe, deviceProbe, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "index-path"), []byte(index), 0600); err != nil {
		t.Fatal(err)
	}
	require := "--require " + strconv.Quote(filepath.ToSlash(probe))
	t.Setenv("NODE_OPTIONS", strings.TrimSpace(os.Getenv("NODE_OPTIONS")+" "+require))
	if runtime.GOOS != "windows" {
		// The engine intentionally receives an empty parent environment. Its configured
		// Node still goes through this launcher, as do its children via NODE_OPTIONS.
		launcher := filepath.Join(work, "node")
		quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
		script := "#!/bin/sh\nif [ -z \"$NODE_OPTIONS\" ]; then export NODE_OPTIONS=" + quote(require) + "; fi\nexec " + quote(node) + " --require " + quote(probe) + " \"$@\"\n"
		if err := os.WriteFile(launcher, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		node = launcher
	}
	return app.Config{
		DataDir: filepath.Join(work, "data"), AlcoveVersion: alcoveVersion,
		Node: node, IndexBin: index, RuntimeModules: modules,
		Answerer: &scriptedAnswerer{outcome: "allowed-once"}, Secrets: &memSecrets{m: map[string][]byte{}},
	}
}

func deviceReport(r *report, work, detail string, expectIndex bool) {
	starts, err := os.ReadFile(filepath.Join(work, "node-starts"))
	if os.IsNotExist(err) {
		// The preload creates its log on the first observed Node entry point.
		err = nil
	}
	seen := strings.Fields(string(starts))
	dshErr := err
	if slices.Contains(seen, "dsh") {
		dshErr = fmt.Errorf("observed a dsh entry point")
	}
	r.step("设备全程未起过 dsh 进程", dshErr, "按 Node 启动入口记录")
	if expectIndex || slices.Contains(seen, "index") {
		if err == nil && !slices.Contains(seen, "index") {
			err = fmt.Errorf("no Index startup observed")
		}
		r.step("设备启动过 Index", err, "按 Node 启动入口记录")
	} else {
		r.skip("设备启动过 Index", "尚未执行组织工作区启动步骤")
	}
	r.title = "dsh：未安装 · " + r.title
	r.write(detail)
}

func dailyArchive(t *testing.T) string {
	t.Helper()
	if src := os.Getenv("DOVETAIL_DAILY_TGZ"); src != "" {
		return src
	}
	repo := os.Getenv("DOVETAIL_DIR")
	if repo == "" {
		root, err := filepath.Abs("..")
		if err != nil {
			t.Fatal(err)
		}
		repo = filepath.Join(filepath.Dir(root), strings.Replace(filepath.Base(root), "precinct-alcove", "precinct-dovetail", 1))
	}
	dir := filepath.Join(repo, "plugins", "alcove", "daily")
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if os.IsNotExist(err) && os.Getenv("DOVETAIL_DIR") == "" {
		t.Skip("set DOVETAIL_DAILY_TGZ or DOVETAIL_DIR")
	}
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct{ Version string }
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "dist", "precinct-daily-"+pkg.Version+".tgz")
}

func dailyInstalled(a *app.App) error {
	recs, err := a.Plugins.List()
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if rec.Name == dailyPlugin && !rec.Incomplete && slices.Contains(rec.Targets, "daily") {
			return nil
		}
	}
	return fmt.Errorf("no complete daily installation targeting daily")
}

func dailyMCP(a *app.App, cwd string) error {
	p := a.Runtimes.Get(alrt.Key{Kind: alrt.KindIndex, Profile: "daily", Cwd: cwd})
	if p == nil {
		return fmt.Errorf("no daily Index runtime in %s", cwd)
	}
	for _, kv := range p.Spec.Env {
		if path, ok := strings.CutPrefix(kv, app.MCPConfigEnv+"="); ok {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var cfg struct {
				MCPServers map[string]struct{ Plugin string }
			}
			if err = json.Unmarshal(raw, &cfg); err != nil {
				return err
			}
			if cfg.MCPServers["daily-engine"].Plugin == dailyPlugin {
				return nil
			}
		}
	}
	return fmt.Errorf("daily Index lacks daily-engine in %s", app.MCPConfigEnv)
}

//go:build e2e && dsh

// Failure modes: a runtime test uses an ambient dsh, installs the wrong
// package, or starts a turn before the actual sidecar registers its adapter.
package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

const dshPluginName = "@precinct/dsh"

func dshInput(t *testing.T, name string) string {
	t.Helper()
	path := os.Getenv(name)
	if path == "" {
		t.Skipf("set %s to run this dsh e2e", name)
	}
	path, err := filepath.Abs(path)
	mustDSH(t, err)
	_, err = os.Stat(path)
	mustDSH(t, err)
	return path
}

func mustDSH(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func configureLocalDSH(t *testing.T, a *app.App, command string) {
	t.Helper()
	_, err := exec.LookPath(command)
	mustDSH(t, err)
	prefs, err := json.Marshal(map[string]string{"source": "local", "commandPath": command})
	mustDSH(t, err)
	mustDSH(t, a.Sidecars.Settings.Write(dshPluginName, prefs))
}

func waitDSHPlugin(t *testing.T, a *app.App) {
	t.Helper()
	if err := waitFor(func() bool {
		p, ok := a.Runtimes.Provider("dsh")
		return ok && p.Plugin == dshPluginName
	}, 30*time.Second); err != nil {
		st, _ := a.Sidecars.Status(dshPluginName)
		t.Fatalf("wait for %s registration: %v (sidecar: %+v, logs: %s)", dshPluginName, err, st, a.Layout.Logs())
	}
}

// needDSHPlugin installs the locally built package into a running test app.
// The caller supplies AllowUnsigned in its Config.
func needDSHPlugin(t *testing.T, a *app.App) {
	t.Helper()
	archive := dshInput(t, "ALCOVE_E2E_DSH_PLUGIN")
	configureLocalDSH(t, a, dshInput(t, "ALCOVE_E2E_DSH_COMMAND"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	plan, err := a.PreparePlugin(ctx, archive)
	mustDSH(t, err)
	defer a.Plugins.Discard(plan)
	if !plan.OK() || plan.Package.Name != dshPluginName {
		t.Fatalf("prepare %s: package=%q problems=%v", dshPluginName, plan.Package.Name, plan.Problems)
	}
	_, err = a.InstallPlugin(t.Context(), plan)
	mustDSH(t, err)
	waitDSHPlugin(t, a)
}

func installedRuntimePlugins(t *testing.T, a *app.App) map[string]host.Installed {
	t.Helper()
	list, err := a.Plugins.List()
	mustDSH(t, err)
	installed := make(map[string]host.Installed, len(list))
	for _, rec := range list {
		if !rec.Incomplete {
			installed[rec.Name] = rec
		}
	}
	return installed
}

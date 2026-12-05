//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func testConfig(t *testing.T, work string, opts app.Config) app.Config {
	t.Helper()
	if opts.DataDir == "" {
		opts.DataDir = filepath.Join(work, "data")
	}
	if opts.AlcoveVersion == "" {
		opts.AlcoveVersion = alcoveVersion
	}
	if opts.Secrets == nil {
		opts.Secrets = &memSecrets{m: map[string][]byte{}}
	}
	for _, setting := range []struct {
		env  string
		path *string
	}{
		{"ALCOVE_E2E_NODE", &opts.Node},
		{"ALCOVE_E2E_INDEX_BIN", &opts.IndexBin},
		{"ALCOVE_RUNTIME_MODULES", &opts.RuntimeModules},
	} {
		if *setting.path == "" {
			*setting.path = os.Getenv(setting.env)
		}
		if *setting.path == "" {
			t.Skipf("set %s to run Index e2e", setting.env)
		}
		path, err := filepath.Abs(*setting.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s: %v", setting.env, err)
		}
		*setting.path = path
	}
	return opts
}

func testApp(t *testing.T, work string, opts app.Config) *app.App {
	t.Helper()
	a, err := app.New(testConfig(t, work, opts))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

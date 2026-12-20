//go:build e2e

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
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
	if opts.HostPressure == nil {
		// This machine being short of memory must not hold the cards and
		// prompts of a test back.
		opts.HostPressure = func() (map[int][]int, bool) { return nil, false }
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

// startFakeBrain runs the e2e fake plugin with the bots capability so cards
// are really assigned by the scheduler instead of staying queued.
func startFakeBrain(t *testing.T, ctx context.Context, a *app.App, work string) {
	t.Helper()
	bin := filepath.Join(work, "fakebrain")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if err := os.WriteFile(bin, buildFakePlugin(t, work), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.Sidecars.Start(ctx, sidecar.Spec{Name: "@precinct/alcove-e2e", Version: "1.0.0", Exe: bin, Dir: work, Caps: []string{"bots"}}); err != nil {
		t.Fatal(err)
	}
	if !a.Sidecars.HasBotsBrain() {
		t.Fatal("the fake brain did not start")
	}
}

// waitCardAssigned waits until the scheduler has claimed the card's job and
// its brain accepted the handoff (the job is Running by then).
func waitCardAssigned(t *testing.T, a *app.App, id string) board.Card {
	t.Helper()
	var c board.Card
	if err := waitFor(func() bool {
		got, err := a.Board.Get(id)
		if err != nil {
			return false
		}
		c = got
		return c.Delivered
	}, 30*time.Second); err != nil {
		t.Fatalf("card %s was not assigned by the scheduler: %v", id, err)
	}
	return c
}

// mailAdapterLaunch is how the built-in mailbox's Node stdio adapter starts.
// Personal workspaces get it beside their plugins' MCP servers.
const mailAdapterLaunch = "--input-type=commonjs -e // Embedded stdio adapter. The desktop host owns the mailbox."

// pdfAdapterLaunch is how the built-in PDF form tools' adapter starts,
// beside the mailbox's.
const pdfAdapterLaunch = "--input-type=commonjs -e // Embedded stdio adapter. The desktop host reads and fills the PDF forms."

// nodeLaunchKind tells the Node launches the standalone tests expect from
// anything else (dsh, pnpm or an unexpected MCP server).
func nodeLaunchKind(line, index string) string {
	switch {
	case strings.HasPrefix(line, index+" --home "):
		return "index"
	case strings.HasPrefix(line, mailAdapterLaunch):
		return "mail"
	case strings.HasPrefix(line, pdfAdapterLaunch):
		return "pdf"
	}
	return "other"
}

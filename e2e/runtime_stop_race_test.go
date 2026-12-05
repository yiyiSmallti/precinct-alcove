//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestRuntimeStopRace reproduces the race where a runtime is stopped
// (e.g. workspace takeover / read-only transition) while Ensure is opening it:
//  1. Ensure called while the old process is mid-shutdown must wait for it to
//     exit and start a fresh process rather than returning the shutting-down one
//     (which fails PromptText with "SDK server is shutting down").
//  2. Stop called while a Launch is in flight must not let Ensure hand back
//     the process that Stop is about to shut down.
func TestRuntimeStopRace(t *testing.T) {
	work := shortTemp(t)
	cfg := testConfig(t, work, app.Config{})
	ctx := context.Background()
	model, err := fakemodel.Start(1)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()

	ws := filepath.Join(work, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	m := &alrt.Manager{Node: cfg.Node, DataDir: cfg.DataDir, RuntimeModules: cfg.RuntimeModules}
	defer m.StopAll()

	spec := alrt.LaunchSpec{
		Profile:     "sdk",
		Cwd:         ws,
		Provider:    "deepseek-official",
		Model:       "deepseek-v4-flash",
		Env:         []string{"DEEPSEEK_API_KEY=sk-e2e-not-a-real-key", "DEEPSEEK_BASE_URL=" + model.URL},
		IdleTimeout: -1,
	}
	spec = indexLaunchSpec(cfg, spec)
	key := alrt.Key{Profile: spec.Profile, Cwd: spec.Cwd, Kind: spec.Kind}

	t.Run("ensure_while_stopping", func(t *testing.T) {
		for iter := range 5 {
			p1, err := m.Ensure(ctx, spec)
			if err != nil {
				t.Fatalf("iter %d: initial Ensure: %v", iter, err)
			}

			var stopWG sync.WaitGroup
			stopWG.Add(1)
			go func() {
				defer stopWG.Done()
				_ = m.Stop(key)
			}()

			// Wait briefly so Stop has entered p1.Stop("shutdown") while p1
			// has not yet exited, then call Ensure and immediately prompt.
			time.Sleep(5 * time.Millisecond)
			p2, err := m.Ensure(ctx, spec)
			stopWG.Wait()
			if err != nil {
				t.Fatalf("iter %d: Ensure during Stop: %v", iter, err)
			}
			if p2 == p1 {
				t.Fatalf("iter %d: Ensure returned the shutting-down process %s", iter, p1.ID)
			}
			sid := fmt.Sprintf("stop-race-%d-%d", iter, time.Now().UnixNano())
			if _, err := p2.PromptText(ctx, sid, "ping"); err != nil {
				t.Fatalf("iter %d: PromptText on process returned by Ensure: %v", iter, err)
			}
			wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err = p2.Wait(wctx, sid)
			cancel()
			if err != nil {
				t.Fatalf("iter %d: Wait: %v", iter, err)
			}
		}
	})

	t.Run("stop_while_launching", func(t *testing.T) {
		_ = m.Stop(key)
		for iter := range 5 {
			errCh := make(chan error, 1)
			procCh := make(chan *alrt.Process, 1)
			go func() {
				p, err := m.Ensure(ctx, spec)
				procCh <- p
				errCh <- err
			}()

			// Wait until Ensure has entered Launch (key is in starting), then Stop.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if len(m.Keys()) > 0 {
					break
				}
				time.Sleep(2 * time.Millisecond)
			}
			_ = m.Stop(key)

			p := <-procCh
			err := <-errCh
			if err != nil {
				if errors.Is(err, alrt.ErrRestarted) {
					continue
				}
				t.Fatalf("iter %d: Ensure during Stop returned unexpected error: %v", iter, err)
			}
			// If Ensure returned a process, it must still be alive and usable,
			// not the one Stop just shut down.
			sid := fmt.Sprintf("launch-race-%d-%d", iter, time.Now().UnixNano())
			if _, perr := p.PromptText(ctx, sid, "ping"); perr != nil {
				t.Fatalf("iter %d: PromptText after concurrent Stop failed (returned shutting-down process): %v", iter, perr)
			}
			wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			perr := p.Wait(wctx, sid)
			cancel()
			if perr != nil {
				t.Fatalf("iter %d: Wait: %v", iter, perr)
			}
			_ = m.Stop(key)
		}
	})
}

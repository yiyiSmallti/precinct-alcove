package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

type ownerOp struct {
	attach bool
	delay  time.Duration
}

// serialOwner replays ops one at a time as workspace.attach/detach define
// them: whether each succeeds, and the owner afterwards.
func serialOwner(owner, plugin string, attach bool) (string, bool) {
	if attach {
		if owner != workspace.Personal && owner != plugin {
			return owner, false
		}
		return plugin, true
	}
	if owner != plugin {
		return owner, owner == workspace.Personal
	}
	return workspace.Personal, true
}

// linearizable reports whether some interleaving of the per-plugin op lists,
// run serially from personal, gives exactly the observed outcomes and final
// owner.
func linearizable(plugins []string, ops [][]ownerOp, ok [][]bool, final string) bool {
	var try func(owner string, pos []int) bool
	try = func(owner string, pos []int) bool {
		done := true
		for g := range ops {
			if pos[g] == len(ops[g]) {
				continue
			}
			done = false
			next, success := serialOwner(owner, plugins[g], ops[g][pos[g]].attach)
			if success != ok[g][pos[g]] {
				continue
			}
			pos[g]++
			found := try(next, pos)
			pos[g]--
			if found {
				return true
			}
		}
		return done && owner == final
	}
	return try(workspace.Personal, make([]int, len(ops)))
}

// TestProp_AttachDetachAreLinearizable: two plugins attaching and detaching
// the same personal workspace concurrently (workspace.attach /
// workspace.detach), each op after a random short pause, always produce
// outcomes (which calls succeeded) and a final owner that some serial order
// of the same calls would produce: an owner check and the change it allows
// never interleave with another plugin's. A plugin named "personal" is
// never let in.
//
// Covers 08dc155: "Serialize attach/detach; refuse a plugin named personal
// as owner".
func TestProp_AttachDetachAreLinearizable(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "own")
		if err != nil {
			t.Fatal(err)
		}
		a, err := New(Config{DataDir: filepath.Join(dir, "data"), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		plugins := []string{"@prop/a", "@prop/b"}
		if err := os.MkdirAll(a.Plugins.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		recs := map[string]any{}
		for _, p := range append(plugins, workspace.Personal) {
			recs[p] = map[string]any{"name": p, "version": "1.0.0"}
		}
		b, _ := json.Marshal(recs)
		if err := os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		wsDir := filepath.Join(dir, "ws")
		if err := os.MkdirAll(wsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		w, err := a.CreateWorkspace(context.Background(), "ws", wsDir)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()

		if rapid.Bool().Draw(t, "tryPersonal") {
			err := a.attachWorkspace(ctx, workspace.Personal, w.ID)
			if !errors.Is(err, sidecar.ErrNotPermitted) {
				t.Fatalf("a plugin named personal attached: %v", err)
			}
		}

		ops := make([][]ownerOp, len(plugins))
		for g := range plugins {
			n := rapid.IntRange(1, 4).Draw(t, fmt.Sprint("ops", g))
			for i := 0; i < n; i++ {
				ops[g] = append(ops[g], ownerOp{
					attach: rapid.Bool().Draw(t, "attach"),
					delay:  time.Duration(rapid.IntRange(0, 400).Draw(t, "delayUs")) * time.Microsecond,
				})
			}
		}
		ok := make([][]bool, len(plugins))
		errs := make([][]error, len(plugins))
		var wg sync.WaitGroup
		start := make(chan struct{})
		for g := range plugins {
			ok[g] = make([]bool, len(ops[g]))
			errs[g] = make([]error, len(ops[g]))
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				<-start
				for i, op := range ops[g] {
					time.Sleep(op.delay)
					if op.attach {
						errs[g][i] = a.attachWorkspace(ctx, plugins[g], w.ID)
					} else {
						errs[g][i] = a.detachWorkspace(ctx, plugins[g], w.ID)
					}
					ok[g][i] = errs[g][i] == nil
				}
			}(g)
		}
		close(start)
		wg.Wait()
		for g := range errs {
			for i, err := range errs[g] {
				if err != nil && !errors.Is(err, sidecar.ErrNotPermitted) {
					t.Fatalf("%s op %d failed for another reason: %v", plugins[g], i, err)
				}
			}
		}
		cur, err := a.Workspaces.Find(w.ID)
		if err != nil {
			t.Fatal(err)
		}
		final := cur.OwnerName()
		if !linearizable(plugins, ops, ok, final) {
			t.Fatalf("no serial order explains it: ops %v, succeeded %v, final owner %s", ops, ok, final)
		}
	})
}

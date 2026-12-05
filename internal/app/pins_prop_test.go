package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// pinApp is an App with a personal workspace and two plugins, recorded as
// installed and enabled there, whose MCP servers own preview annotations.
func pinApp(t *rapid.T, outer *testing.T) (*App, *workspace.Workspace) {
	dir, err := os.MkdirTemp(outer.TempDir(), "pins")
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{DataDir: filepath.Join(dir, "data"), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(a.Plugins.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	recs := map[string]any{}
	for _, p := range []string{"@prop/a", "@prop/b"} {
		recs[p] = map[string]any{"name": p, "version": "1.0.0", "targets": []string{workspace.Personal}}
	}
	b, _ := json.Marshal(recs)
	if err := os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	wsDir := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "doc.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(context.Background(), "ws", wsDir)
	if err != nil {
		t.Fatal(err)
	}
	return a, w
}

type pinSnap struct {
	rev   int64
	items []alrt.SyncedPin
}

var stagedNote = regexp.MustCompile(`：([ab]-p\d-v\d)`)

// TestProp_PinsDeliveredOnceAndNeverResurrected: plugins' MCP servers send
// annotation snapshots (pins.sync) for one workspace — new ones, delayed and
// replayed old ones, malformed ones missing rev or items — while messages
// stage the pending annotations and then go out (commit) or fail (abort),
// in any order. Then:
//   - a malformed pins.sync is refused and changes nothing;
//   - a staged annotation was never delivered before, unless the owner's
//     newest snapshot dropped it after that delivery (the preview removed it)
//     or a later version of the same pin was delivered since;
//   - while one stage is in flight, another stages nothing;
//   - with one owner, a stage carries exactly the annotations of the owner's
//     newest snapshot that were not delivered (edits made while a stage was
//     in flight included).
//
// Covers bdc099e (stage across the prompt RPC), 0b32fe9 (reserve staged pins,
// retain in-flight edits), 08c35c2 (acknowledge consumed pins, suppress stale
// resurrections), d7152db (prune retired acknowledgements), 38cca17 (a
// handover keeps the previous owner's acknowledgements) and c82c3f0
// (pins.sync requires rev and items).
func TestProp_PinsDeliveredOnceAndNeverResurrected(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) { checkPins(rt, t, rapid.Bool().Draw(rt, "twoOwners"), nil) })
}

// TestProp_PinHandoverKeepsAcknowledgements: the same properties, starting
// from a handover — owner a's annotations go out, then owner b takes the
// emptied bucket — before any interleaving; a's later or delayed snapshots
// that still show what went out must not send it again.
//
// Covers 38cca17: "标注交接保留原主确认记录".
func TestProp_PinHandoverKeepsAcknowledgements(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		checkPins(rt, t, true, [][2]string{{"a", "snapshot"}, {"a", "stage"}, {"a", "commit"}, {"b", "snapshot"}})
	})
}

// checkPins runs the prefix steps (owner, op), then random ones.
func checkPins(t *rapid.T, outer *testing.T, twoOwners bool, prefix [][2]string) {
	{
		a, w := pinApp(t, outer)
		doc := filepath.Join(w.Dir, "doc.md")
		owners := []string{"a"}
		if twoOwners {
			owners = append(owners, "b")
		}
		plugin := map[string]string{"a": "@prop/a", "b": "@prop/b"}
		history := map[string][]pinSnap{}
		maxRev := map[string]int64{}
		newest := map[string][]alrt.SyncedPin{}
		delivered := map[string]bool{} // by note (owner, pin, version)
		var inFlight []string
		var commit, abort func()

		sync := func(o string, raw json.RawMessage) error {
			_, err := a.workspaceCall(context.Background(), plugin[o], mcpOwner(plugin[o], w.ID), w.ID, "pins.sync", raw)
			return err
		}

		ops := len(prefix) + rapid.IntRange(1, 30).Draw(t, "ops")
		for step := 0; step < ops; step++ {
			var o, op string
			if step < len(prefix) {
				o, op = prefix[step][0], prefix[step][1]
			} else {
				o = rapid.SampledFrom(owners).Draw(t, "owner")
				op = rapid.SampledFrom([]string{"snapshot", "snapshot", "replay", "malformed", "stage", "commit", "abort"}).Draw(t, "op")
			}
			switch op {
			case "snapshot":
				var items []alrt.SyncedPin
				for n := 1; n <= 3; n++ {
					if v := rapid.IntRange(0, 2).Draw(t, fmt.Sprint("p", n)); v > 0 {
						items = append(items, alrt.SyncedPin{ID: fmt.Sprintf("%s-p%d", o, n), Path: doc, Where: fmt.Sprintf("第 %d 段", n), Note: fmt.Sprintf("%s-p%d-v%d", o, n, v)})
					}
				}
				if items == nil {
					items = []alrt.SyncedPin{}
				}
				maxRev[o]++
				snap := pinSnap{rev: maxRev[o], items: items}
				history[o] = append(history[o], snap)
				raw, _ := json.Marshal(map[string]any{"rev": snap.rev, "items": snap.items})
				if err := sync(o, raw); err != nil && len(owners) == 1 {
					t.Fatalf("snapshot rev %d refused: %v", snap.rev, err)
				}
				// The owner's newest view: what it no longer shows was removed.
				present := map[string]bool{}
				for _, it := range items {
					present[it.Note] = true
				}
				for note := range delivered {
					if note[0] == o[0] && !present[note] {
						delete(delivered, note)
					}
				}
				newest[o] = items
			case "replay":
				if len(history[o]) == 0 {
					continue
				}
				old := rapid.SampledFrom(history[o]).Draw(t, "old")
				raw, _ := json.Marshal(map[string]any{"rev": old.rev, "items": old.items})
				_ = sync(o, raw) // a delayed or repeated frame: no model change
			case "malformed":
				var raw string
				switch rapid.IntRange(0, 3).Draw(t, "shape") {
				case 0:
					raw = `{"items":[]}`
				case 1:
					raw = fmt.Sprintf(`{"rev":%d}`, maxRev[o]+1)
				case 2:
					raw = fmt.Sprintf(`{"rev":%d,"items":null}`, maxRev[o]+1)
				default:
					raw = `{"rev":`
				}
				if err := sync(o, json.RawMessage(raw)); err == nil {
					t.Fatalf("malformed pins.sync %s accepted", raw)
				}
			case "stage":
				prefix, count, c, ab := a.StageWorkspacePins(w.ID)
				var staged []string
				for _, m := range stagedNote.FindAllStringSubmatch(prefix, -1) {
					staged = append(staged, m[1])
				}
				if count != len(staged) {
					t.Fatalf("stage count %d but %d annotations in the text", count, len(staged))
				}
				if inFlight != nil {
					if count != 0 {
						t.Fatalf("staged %v while %v were still in flight", staged, inFlight)
					}
					continue
				}
				for _, note := range staged {
					if delivered[note] {
						t.Fatalf("annotation %s staged again after it was delivered and is still shown", note)
					}
				}
				if len(owners) == 1 {
					var want []string
					for _, it := range newest[o] {
						if !delivered[it.Note] {
							want = append(want, it.Note)
						}
					}
					sort.Strings(want)
					got := slices.Clone(staged)
					sort.Strings(got)
					if !slices.Equal(got, want) {
						t.Fatalf("staged %v, want the undelivered annotations of the newest snapshot %v", got, want)
					}
				}
				if count > 0 {
					inFlight, commit, abort = staged, c, ab
				}
			case "commit":
				if inFlight == nil {
					continue
				}
				commit()
				for _, note := range inFlight {
					// The host remembers one delivered version per pin: a
					// later version supersedes the earlier one, and going
					// back to the earlier text is a new edit.
					pin := note[:strings.LastIndex(note, "-v")]
					for d := range delivered {
						if strings.HasPrefix(d, pin+"-v") {
							delete(delivered, d)
						}
					}
					delivered[note] = true
				}
				inFlight = nil
			case "abort":
				if inFlight == nil {
					continue
				}
				abort()
				inFlight = nil
			}
		}
	}
}

// TestRepeatedSnapshotKeepsLaterAcknowledgement: an owner's snapshot that
// arrived while its annotation was in flight, delivered again after the
// annotation went out, must not drop that acknowledgement; otherwise the
// owner's next snapshot showing the annotation sends it a second time.
func TestRepeatedSnapshotKeepsLaterAcknowledgement(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		a, w := pinApp(rt, t)
		doc := filepath.Join(w.Dir, "doc.md")
		pin := []alrt.SyncedPin{{ID: "a-p1", Path: doc, Where: "第 1 段", Note: "a-p1-v1"}}
		sync := func(rev int64, items []alrt.SyncedPin) {
			raw, _ := json.Marshal(map[string]any{"rev": rev, "items": items})
			if _, err := a.workspaceCall(context.Background(), "@prop/a", mcpOwner("@prop/a", w.ID), w.ID, "pins.sync", raw); err != nil {
				rt.Fatal(err)
			}
		}
		sync(1, pin)
		_, n, commit, _ := a.StageWorkspacePins(w.ID)
		if n != 1 {
			rt.Fatalf("staged %d, want 1", n)
		}
		sync(2, []alrt.SyncedPin{})
		commit()
		sync(2, []alrt.SyncedPin{}) // the same frame again
		sync(3, pin)
		if _, n, _, _ := a.StageWorkspacePins(w.ID); n != 0 {
			rt.Fatalf("delivered annotation staged again (%d)", n)
		}
	})
}

//go:build e2e

package app

// ADR 0017 验收 2: what runs outlives a restart. Alcove pins a runtime and
// a plugin pushes two panel tasks; Alcove closes and a new one opens on the
// same data directory, as the resident host restarting does: the pin is
// there, and the tasks show, marked 等待插件确认, until the plugin's next
// handshake replaces them. A plugin no longer installed leaves nothing.
//
// Failure modes: the pin not written, or not read back; a task lost, its
// parent link lost, or shown as current; a removed plugin's tasks shown.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestResidentStateSurvivesRestart(t *testing.T) {
	data := t.TempDir()
	secrets := &memSecrets{m: map[string][]byte{}} // the Keychain, across the restart
	open := func() *App {
		a, err := New(Config{DataDir: data, Secrets: secrets})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := open()
	key := alrt.Key{Profile: "p1", Cwd: filepath.Join(data, "ws"), Kind: "codex", Worktree: "feat"}
	a.PinRuntime(key, true)
	for _, task := range []sidecar.PanelTask{{ID: "t1", Title: "拆分", State: "running", Origin: "daily"},
		{ID: "t2", ParentID: "t1", Title: "后端", State: "waiting", Origin: "daily"}} {
		if err := a.upsertTask("@precinct/daily", task); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.upsertTask("@precinct/gone", sidecar.PanelTask{ID: "x", Title: "x", State: "running", Origin: "x"}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	if _, err := os.Stat(filepath.Join(data, "host", "panel.json")); err != nil {
		t.Fatal("panel.json not written:", err)
	}

	b := open()
	defer b.Close()
	b.restorePins()
	b.restorePanel(map[string]bool{"@precinct/daily": true})
	if got := b.Runtimes.PinnedKeys(); len(got) != 1 || got[0] != key {
		t.Fatalf("pins after restart %+v", got)
	}
	tasks := b.PanelTasks()
	var daily []PanelTask
	for _, task := range tasks {
		if task.Plugin == "@precinct/gone" {
			t.Fatal("a removed plugin's task came back")
		}
		if task.Plugin == "@precinct/daily" {
			daily = append(daily, task)
		}
	}
	if len(daily) != 2 || daily[0].ID != "t1" || daily[1].ParentID != "t1" || !daily[0].Restored || !daily[1].Restored {
		t.Fatalf("panel after restart %+v", daily)
	}
	// The plugin's handshake drops what was restored; it pushes again.
	b.dropPluginTasks("@precinct/daily")
	if err := b.upsertTask("@precinct/daily", sidecar.PanelTask{ID: "t1", Title: "拆分", State: "done", Origin: "daily"}); err != nil {
		t.Fatal(err)
	}
	for _, task := range b.PanelTasks() {
		if task.Plugin == "@precinct/daily" && (task.Restored || task.ID == "t2") {
			t.Fatalf("restored task kept after the re-push: %+v", task)
		}
	}
}

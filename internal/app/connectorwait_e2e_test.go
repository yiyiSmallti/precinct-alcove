//go:build e2e

package app

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// A plugin was updated while one thread of a bot runs: another thread's
// message waits for that turn and then runs on the new runtime.
func TestConnectorWaitsForTheRuntimeInUse(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakeruntime")
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	a, err := New(Config{DataDir: chatDataDir(t), MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "fake", Title: "假", Plugin: "@precinct/e2e", Command: bin, Env: []string{"FAKE_RUNTIME_STATUS=1"}})
	dir := t.TempDir()
	launch := func(packages string) (*alrt.Process, error) {
		return a.ensure(t.Context(), alrt.LaunchSpec{Kind: "fake", Profile: connectorProfile, Cwd: dir,
			Env: []string{"FAKE_RUNTIME_STATUS=1", "FAKE_RUNTIME_BUSY_MS=1500"}, HostEnv: []string{"ALCOVE_PLUGIN_PACKAGES=" + packages}})
	}
	old, err := launch("one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.PromptText(t.Context(), "first", "go"); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); !old.Busy() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	tries := 0
	next, err := whenFree(t.Context(), func() (*alrt.Process, error) {
		tries++
		p, err := launch("two")
		if tries == 1 && err == nil {
			t.Error("the runtime was not in use, so this proves nothing")
		}
		return p, err
	})
	if err != nil || next == old || tries < 2 {
		t.Fatal(next == old, tries, err)
	}
	if _, err = next.PromptText(t.Context(), "second", "go"); err != nil {
		t.Fatal(err)
	}
}

package app

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestRuntimeAutoInstallOnPluginInstall(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), AlcoveVersion: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)

	type call struct {
		plugin, pageID, action string
	}
	ch := make(chan call, 4)
	var mu sync.Mutex
	var calls []call
	a.autoInstallCall = func(_ context.Context, plugin, pageID, action string, _ json.RawMessage) error {
		c := call{plugin: plugin, pageID: pageID, action: action}
		mu.Lock()
		calls = append(calls, c)
		mu.Unlock()
		ch <- c
		return nil
	}

	sink := &runtimeAutoInstallSink{a: a}
	pageRaw := json.RawMessage(`{"id":"dsh-settings","type":"settings_page","title":"dsh","sections":[{"title":"托管二进制管理","fields":[{"id":"install_managed","type":"button","label":"安装运行时"}]}]}`)

	// 1. Freshly installed runtime_provider plugin triggers automatic install once.
	a.markRuntimeAutoInstall(host.Installed{
		Name:         "@precinct/dsh",
		Capabilities: []string{"runtime_provider", "settings_page"},
	})
	if err := sink.Register("@precinct/dsh", sidecar.Contribution{ID: "dsh-settings", Type: "settings_page", Raw: pageRaw}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-ch:
		if got.plugin != "@precinct/dsh" || got.pageID != "dsh-settings" || got.action != "install_managed" {
			t.Fatalf("unexpected auto-install call: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto-install action")
	}

	// Registering again does not trigger a second install.
	if err := sink.Register("@precinct/dsh", sidecar.Contribution{ID: "dsh-settings", Type: "settings_page", Raw: pageRaw}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	n := len(calls)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("auto-install fired %d times, want 1", n)
	}

	// 2. If the plugin already registered a ready runtime, auto-install is skipped.
	if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{
		Kind: "pi", Title: "Pi", Plugin: "@precinct/pi", Command: "/bin/sh",
	}); err != nil {
		t.Fatal(err)
	}
	a.markRuntimeAutoInstall(host.Installed{
		Name:         "@precinct/pi",
		Capabilities: []string{"runtime_provider", "settings_page"},
	})
	if err := sink.Register("@precinct/pi", sidecar.Contribution{ID: "pi-settings", Type: "settings_page", Raw: pageRaw}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	n = len(calls)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("auto-install fired for already-ready runtime: %d calls", n)
	}
}

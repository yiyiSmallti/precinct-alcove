package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// runtimeAutoInstallTimeout bounds the automatic managed-runtime install
// triggered right after a runtime_provider plugin is installed.
const runtimeAutoInstallTimeout = 10 * time.Minute

// runtimeAutoInstallSink wraps Config.SidecarUI so that a freshly installed
// runtime_provider plugin automatically installs its managed runtime once it
// registers its settings page, instead of leaving the user to open settings
// and click 「安装运行时」 manually.
type runtimeAutoInstallSink struct {
	a     *App
	inner sidecar.UISink
}

func (s *runtimeAutoInstallSink) Register(plugin string, c sidecar.Contribution) error {
	var err error
	if s.inner != nil {
		err = s.inner.Register(plugin, c)
	}
	if err == nil && c.Type == "settings_page" {
		s.a.maybeAutoInstallRuntime(plugin, c.ID, c.Raw)
	}
	return err
}

func (s *runtimeAutoInstallSink) Update(plugin, id string, data json.RawMessage) error {
	if s.inner != nil {
		return s.inner.Update(plugin, id, data)
	}
	return nil
}

func (s *runtimeAutoInstallSink) Unregister(plugin, id string) {
	if s.inner != nil {
		s.inner.Unregister(plugin, id)
	}
}

func (a *App) markRuntimeAutoInstall(rec host.Installed) {
	if !slices.Contains(rec.Capabilities, "runtime_provider") {
		return
	}
	a.mu.Lock()
	if a.autoInstallRuntimes == nil {
		a.autoInstallRuntimes = map[string]bool{}
	}
	a.autoInstallRuntimes[rec.Name] = true
	a.mu.Unlock()
}

func (a *App) clearRuntimeAutoInstall(plugin string) {
	a.mu.Lock()
	delete(a.autoInstallRuntimes, plugin)
	a.mu.Unlock()
}

func (a *App) pluginHasReadyRuntime(plugin string) bool {
	if a.Runtimes == nil {
		return false
	}
	for _, p := range a.Runtimes.Providers() {
		if p.Plugin == plugin && p.Ready {
			return true
		}
	}
	return false
}

func (a *App) maybeAutoInstallRuntime(plugin, pageID string, raw json.RawMessage) {
	a.mu.Lock()
	pending := a.autoInstallRuntimes[plugin]
	a.mu.Unlock()
	if !pending {
		return
	}
	if a.pluginHasReadyRuntime(plugin) {
		a.clearRuntimeAutoInstall(plugin)
		return
	}
	btnID, ok := runtimeInstallButton(raw)
	if !ok {
		return
	}
	a.mu.Lock()
	if !a.autoInstallRuntimes[plugin] {
		a.mu.Unlock()
		return
	}
	delete(a.autoInstallRuntimes, plugin)
	call := a.autoInstallCall
	a.mu.Unlock()

	if call == nil && a.Sidecars != nil {
		call = a.Sidecars.UIAction
	}
	if call == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), runtimeAutoInstallTimeout)
		defer cancel()
		_ = call(ctx, plugin, pageID, btnID, json.RawMessage(`{"values":{}}`))
	}()
}

// runtimeInstallButton finds the button field ID that installs a managed
// runtime on a runtime_provider plugin's declarative settings_page.
func runtimeInstallButton(raw json.RawMessage) (string, bool) {
	var page struct {
		Sections []struct {
			Fields []struct {
				ID    string `json:"id"`
				Type  string `json:"type"`
				Label string `json:"label"`
			} `json:"fields"`
		} `json:"sections"`
	}
	if json.Unmarshal(raw, &page) != nil {
		return "", false
	}
	for _, sec := range page.Sections {
		for _, fd := range sec.Fields {
			if fd.Type != "button" || fd.ID == "" {
				continue
			}
			label := strings.TrimSpace(fd.Label)
			if label == "安装运行时" {
				return fd.ID, true
			}
			switch strings.ToLower(fd.ID) {
			case "install", "install_managed", "install-managed", "install_runtime", "install-runtime":
				if strings.Contains(label, "安装") {
					return fd.ID, true
				}
			}
		}
	}
	return "", false
}

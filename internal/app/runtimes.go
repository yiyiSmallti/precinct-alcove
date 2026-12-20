package app

import (
	"fmt"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// RunningRuntimes lists the running runtimes, for the runtime panel.
func (a *App) RunningRuntimes() []alrt.Info { return a.Runtimes.List() }

// AvailableRuntimes lists the built-in and plugin-registered runtimes.
func (a *App) AvailableRuntimes() []alrt.ProviderInfo { return a.Runtimes.Providers() }

// StopRuntime stops one runtime, whatever it is doing; its sessions can be
// resumed on the next message.
func (a *App) StopRuntime(k alrt.Key) error { return a.Runtimes.Stop(k) }

// PinRuntime keeps k's runtime from exiting when idle, until unpinned; the
// pin outlives a restart (ADR 0017 决定 2).
func (a *App) PinRuntime(k alrt.Key, on bool) {
	a.Runtimes.Pin(k, on)
	a.savePins()
}

// DefaultRuntimeFor resolves the configured default runtime for origin
// ("" for new user conversations, "daily" for daily tasks, "schedule" for
// scheduled tasks).
func (a *App) DefaultRuntimeFor(origin string) string {
	st, err := a.Settings()
	if err != nil {
		return (Settings{}).RuntimeFor(origin)
	}
	return st.RuntimeFor(origin)
}

// DefaultRuntimeIn is the executor a new conversation in workspace id starts
// with.
func (a *App) DefaultRuntimeIn(id string) string {
	st, _ := a.Settings()
	return st.ProjectRuntime(id)
}

// RuntimeFor resolves the configured runtime for origin on Settings.
func (s Settings) RuntimeFor(origin string) string {
	switch origin {
	case "schedule":
		if s.ScheduledTaskRuntime != "" {
			return alrt.NormalizeKind(s.ScheduledTaskRuntime)
		}
		if s.DailyTaskRuntime != "" {
			return alrt.NormalizeKind(s.DailyTaskRuntime)
		}
	case "daily":
		if s.DailyTaskRuntime != "" {
			return alrt.NormalizeKind(s.DailyTaskRuntime)
		}
	}
	if s.DefaultRuntime == "" {
		return alrt.KindIndex
	}
	return s.DefaultRuntime
}

func (a *App) registerRuntime(plugin string, reg sidecar.RuntimeRegistration) error {
	kind := strings.TrimSpace(reg.Kind)
	if kind == "" {
		return fmt.Errorf("runtime kind is empty")
	}
	if kind == "dsh" {
		if plugin != "@precinct/dsh" {
			return fmt.Errorf("runtime kind dsh is reserved for @precinct/dsh")
		}
		records, err := a.Plugins.List()
		if err != nil {
			return err
		}
		verified := false
		for _, rec := range records {
			if rec.Name == plugin && !rec.Incomplete && (a.cfg.AllowUnsigned || (rec.SignedBy == 0 && len(a.cfg.TrustedKeys) != 0)) {
				verified = true
				break
			}
		}
		if !verified {
			return fmt.Errorf("Index 需要已安装的第一方签名插件")
		}
	}
	return a.Runtimes.RegisterProvider(alrt.ProviderSpec{
		Kind:        kind,
		Title:       reg.Title,
		Plugin:      plugin,
		Command:     reg.Command,
		Args:        reg.Args,
		Env:         reg.Env,
		Mode:        reg.Mode,
		ReadOnly:    reg.ReadOnly,
		Permissions: reg.Permissions,
	})
}

func (a *App) unregisterRuntime(plugin, kind string) error {
	return a.Runtimes.UnregisterProvider(plugin, kind)
}

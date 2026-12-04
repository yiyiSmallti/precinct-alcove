package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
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

// PinRuntime keeps k's runtime from exiting when idle, until unpinned or
// Alcove quits.
func (a *App) PinRuntime(k alrt.Key, on bool) { a.Runtimes.Pin(k, on) }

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
	if origin == "" && s.DefaultRuntime == "" {
		return alrt.KindIndex
	}
	return alrt.NormalizeKind(s.DefaultRuntime)
}

func (a *App) registerRuntime(plugin string, reg sidecar.RuntimeRegistration) error {
	kind := strings.TrimSpace(reg.Kind)
	if kind == "" {
		return fmt.Errorf("runtime kind is empty")
	}
	return a.Runtimes.RegisterProvider(alrt.ProviderSpec{
		Kind:     kind,
		Title:    reg.Title,
		Plugin:   plugin,
		Command:  reg.Command,
		Args:     reg.Args,
		Env:      reg.Env,
		Mode:     reg.Mode,
		ReadOnly: reg.ReadOnly,
	})
}

func (a *App) unregisterRuntime(plugin, kind string) error {
	return a.Runtimes.UnregisterProvider(plugin, kind)
}

// Missing dsh is normal for personal Index workspaces; report it once per app.
func (a *App) dshAvailable() bool {
	if a.CLI.Available() {
		return true
	}
	a.noDSH.Do(func() {
		a.pluginLog("host", "info", "dsh 未安装；跳过工作区 dsh profile 和 bridge；插件由 Alcove 安装")
	})
	return false
}

// A workspace made without dsh needs its profile on the first dsh launch.
// Serialize the check and assembly: two old tasks may be resumed together.
func (a *App) ensureDSHProfile(ctx context.Context, profile string) error {
	a.profileMu.Lock()
	defer a.profileMu.Unlock()
	if !a.CLI.Available() {
		return errors.New("dsh 运行时未安装或尚未就绪")
	}
	if err := a.Plugins.FinishRemovals(ctx); err != nil {
		return err
	}
	a.prunePluginVersions()
	_, err := os.Stat(a.CLI.ProfileDir(profile))
	if errors.Is(err, os.ErrNotExist) {
		if err = a.Profiles.Base(ctx, profile); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	kind, err := a.pluginWorkspaceKind(profile)
	if err != nil {
		return err
	}
	recs, err := a.Plugins.List()
	if err != nil {
		return err
	}
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].InstalledAt.Before(recs[j].InstalledAt) })
	for _, rec := range recs {
		if pluginEnabled(rec, kind) || !rec.Incomplete && rec.DshPending && (slices.Contains(rec.Profiles, profile) || !rec.DshBundle && rec.DshStore) {
			if err := a.Plugins.AddToProfile(ctx, rec.Name, profile); err != nil {
				return err
			}
		}
	}
	return nil
}

package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/development"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

// PreparePlugin checks a package file for the install dialog. Hand the plan
// to InstallPlugin, or to DiscardPlugin when the user cancels.
func (a *App) PreparePlugin(ctx context.Context, tgz string) (*host.Plan, error) {
	plan, err := a.Plugins.Prepare(ctx, tgz)
	if err == nil {
		plan.Source = host.FileSource
	}
	return plan, err
}

// PreparePluginSource checks a package file, a folder or a Git repository.
// The last two must be signed even where packages need not be.
func (a *App) PreparePluginSource(ctx context.Context, req mesh.PluginPrepareRequest) (*host.Plan, error) {
	switch req.Source {
	case "":
		return a.PreparePlugin(ctx, req.Path)
	case "folder", "git":
		return development.PrepareSource(ctx, a.Plugins, req.Path, req.Source == "git")
	}
	return nil, fmt.Errorf("不支持的插件来源 %q", req.Source)
}

// DiscardPlugin drops a plan the user did not install.
func (a *App) DiscardPlugin(plan *host.Plan) { a.Plugins.Discard(plan) }

// RestartPlugin starts an installed plugin's sidecar again (the plugin
// page's button for a crashed or stopped sidecar); it clears the crash
// count.
func (a *App) RestartPlugin(ctx context.Context, name string) error {
	recs, err := a.Plugins.List()
	if err != nil {
		return err
	}
	for _, r := range recs {
		if r.Name == name && !r.Incomplete && r.Sidecar != "" {
			return a.Sidecars.Start(ctx, a.sidecarSpec(r))
		}
	}
	return fmt.Errorf("%s has no sidecar to start", name)
}

// Plugin secrets are what a plugin's settings page collects in secretRef
// fields. The value goes to the system credential store; the plugin only
// ever gets the reference (keychain.ref), never the value.

func pluginSecretKey(plugin, name string) string { return "plugin/" + plugin + "/" + name }

func (a *App) pluginSecretsIndex() string { return filepath.Join(a.Layout.Root, "plugin-secrets.json") }

// SetPluginSecret stores value under the plugin's name and returns its
// reference.
func (a *App) SetPluginSecret(plugin, name string, value []byte) (string, error) {
	if plugin == "" || name == "" {
		return "", errors.New("plugin secret needs a plugin and a name")
	}
	key := pluginSecretKey(plugin, name)
	if err := a.cfg.Secrets.Set(key, value); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	idx := map[string][]string{}
	if err := fsutil.ReadJSON(a.pluginSecretsIndex(), &idx); err != nil {
		return "", err
	}
	for _, n := range idx[plugin] {
		if n == name {
			return key, nil
		}
	}
	idx[plugin] = append(idx[plugin], name)
	sort.Strings(idx[plugin])
	return key, fsutil.WriteJSON(a.pluginSecretsIndex(), idx, 0o600)
}

// keychainRef answers keychain.ref: the reference of a secret the plugin
// stored through its settings page.
func (a *App) keychainRef(plugin, name string) (string, error) {
	key := pluginSecretKey(plugin, name)
	if _, err := a.cfg.Secrets.Get(key); err != nil {
		if errors.Is(err, credentials.ErrNotFound) {
			return "", fmt.Errorf("no secret %q for %s", name, plugin)
		}
		return "", err
	}
	return key, nil
}

// forgetPluginSecrets deletes everything the plugin stored.
func (a *App) forgetPluginSecrets(plugin string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	idx := map[string][]string{}
	if err := fsutil.ReadJSON(a.pluginSecretsIndex(), &idx); err != nil {
		return err
	}
	var errs []error
	for _, n := range idx[plugin] {
		if err := a.cfg.Secrets.Delete(pluginSecretKey(plugin, n)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if _, ok := idx[plugin]; !ok {
		return nil
	}
	delete(idx, plugin)
	return fsutil.WriteJSON(a.pluginSecretsIndex(), idx, 0o600)
}

// A named background profile (daily or an organisation) is already its kind;
// workspace profiles get their kind from ownership, never from dsh files.
func (a *App) pluginWorkspaceKind(prof string) (string, error) {
	all, err := a.Workspaces.All()
	if err != nil {
		return "", err
	}
	for _, w := range all {
		if w.Profile == prof {
			return w.OwnerName(), nil
		}
	}
	return prof, nil
}

func pluginEnabled(rec host.Installed, kind string) bool {
	return rec.EnabledFor(kind)
}

// Runtime launch specs are immutable. Keep every old version while a start is
// in flight, and otherwise retain paths mentioned in environment or argv.
func (a *App) prunePluginVersions() {
	a.pluginVersionsMu.Lock()
	defer a.pluginVersionsMu.Unlock()
	unknown := a.backgroundUnknown()
	if err := a.Plugins.PruneVersions(func(dir string) bool {
		if unknown {
			return true
		}
		for _, key := range a.Runtimes.Keys() {
			proc := a.Runtimes.Get(key)
			if proc == nil {
				return true
			}
			select {
			case <-proc.Exited():
				continue
			default:
			}
			values := append([]string{proc.Spec.Command}, proc.Spec.Args...)
			values = append(values, proc.Spec.Env...)
			values = append(values, proc.Spec.HostEnv...)
			// MCP servers run from the version directories their file names.
			values = append(values, mcpConfigValues(proc.Spec.Env)...)
			path := filepath.ToSlash(filepath.Clean(dir))
			for _, value := range values {
				value = strings.ReplaceAll(value, `\`, "/")
				if runtime.GOOS == "windows" {
					value = strings.ToLower(value)
					path = strings.ToLower(path)
				}
				// Values may be path lists, JSON arrays, or command flags. Requiring
				// the following separator avoids confusing versions 1.0 and 1.0.1.
				for rest := value; ; {
					i := strings.Index(rest, path)
					if i < 0 {
						break
					}
					tail := rest[i+len(path):]
					if tail == "" || strings.ContainsRune("/\"' :;,]}", rune(tail[0])) {
						return true
					}
					rest = tail
				}
			}
		}
		return false
	}); err != nil {
		a.pluginLog("host", "error", "plugin version cleanup: "+err.Error())
	}
}

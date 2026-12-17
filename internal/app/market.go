package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

const dovetailPlugin = "@precinct/dovetail"
const officialMarketIndexJSON = `"https://market.precinct.cloud/plugins/index.json"`

// legacyMarketIndex is where the official market was before it moved to
// Cloudflare. GitHub Pages still serves it, but an address saved as this
// (the market page saves what it shows when 刷新 is clicked) means "the
// official market" and follows it to the new place.
const legacyMarketIndex = "https://yiyismallti.github.io/alcove-releases/plugins"

// The host supplies the default even for a Dovetail sidecar carried over from
// an older installation. Saved addresses take precedence, except the old
// official one.
func withDefaultMarketIndex(value json.RawMessage) json.RawMessage {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(value, &settings); err != nil {
		return value
	}
	if raw := settings["index"]; len(raw) != 0 {
		var index string
		if err := json.Unmarshal(raw, &index); err != nil {
			return value
		}
		index = strings.TrimSpace(index)
		if index != "" && !isLegacyMarketIndex(index) {
			return value
		}
	}
	if settings == nil {
		settings = make(map[string]json.RawMessage)
	}
	settings["index"] = json.RawMessage(officialMarketIndexJSON)
	effective, _ := json.Marshal(settings)
	return effective
}

// isLegacyMarketIndex reports whether loc is the old official index, as the
// file or as its folder.
func isLegacyMarketIndex(loc string) bool {
	loc = strings.TrimSuffix(strings.TrimSuffix(loc, "/index.json"), "/")
	return strings.EqualFold(loc, legacyMarketIndex)
}

// market is the host side of a plugin market (plugin_install cap). The
// market only finds and downloads packages; Alcove checks each one like a
// file install and the user confirms it.
type market struct{ a *App }

func (m market) Plugins() ([]sidecar.InstalledPlugin, error) {
	recs, err := m.a.Plugins.List()
	var out []sidecar.InstalledPlugin
	for _, r := range recs {
		out = append(out, sidecar.InstalledPlugin{Name: r.Name, Version: r.Version, Incomplete: r.Incomplete})
	}
	return out, err
}

func (m market) TrustedKeys() []string {
	var out []string
	for _, k := range m.a.cfg.TrustedKeys {
		out = append(out, base64.StdEncoding.EncodeToString(k))
	}
	return out
}

func (m market) Install(ctx context.Context, plugin, path string) (sidecar.InstallResult, error) {
	a := m.a
	plan, err := a.Plugins.Prepare(ctx, path)
	if err != nil {
		return sidecar.InstallResult{}, err
	}
	plan.Source = host.MarketSource
	if !plan.OK() {
		a.Plugins.Discard(plan)
		var msgs []string
		for _, p := range plan.Problems {
			msgs = append(msgs, p.Message)
		}
		return sidecar.InstallResult{}, errors.New(strings.Join(msgs, "; "))
	}
	res := sidecar.InstallResult{Name: plan.Package.Name, Version: plan.Package.Version}
	if a.cfg.ConfirmInstall == nil || !a.cfg.ConfirmInstall(ctx, plugin, plan) {
		a.Plugins.Discard(plan)
		return res, nil
	}
	// A market may update itself: its sidecar stops midway, and the update
	// must not stop with it.
	_, err = a.InstallPlugin(context.WithoutCancel(ctx), plan)
	if a.cfg.PluginsChanged != nil {
		a.cfg.PluginsChanged()
	}
	if err != nil {
		return sidecar.InstallResult{}, err
	}
	res.Installed = true
	return res, nil
}

// preinstall installs the packages shipped with Alcove that are missing,
// and updates installed ones the shipped version is newer than. A package
// the user uninstalled after its first install stays uninstalled.
func (a *App) preinstall(ctx context.Context) {
	changed := false
	for _, path := range requiredFirst(a.cfg.Preinstall) {
		installed, err := a.preinstallOne(ctx, path)
		if err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("preinstall %s: %v", path, err))
		}
		changed = changed || installed
	}
	if changed && a.cfg.PluginsChanged != nil {
		a.cfg.PluginsChanged()
	}
}

// ReinstallBundledPlugin is an explicit user request, so it bypasses the
// offered-once marker without bypassing package or signature validation.
func (a *App) ReinstallBundledPlugin(ctx context.Context, name string) (*host.Installed, error) {
	if !pkg.ValidName(name) {
		return nil, fmt.Errorf("invalid plugin name %q", name)
	}
	// Already installed but its sidecar stopped or crashed: installing the same
	// version again is refused as already-installed, so start it instead.
	recs, err := a.Plugins.List()
	if err != nil {
		return nil, err
	}
	for i := range recs {
		if r := recs[i]; r.Name == name && !r.Incomplete && r.Sidecar != "" {
			err := a.RestartPlugin(ctx, name)
			if a.cfg.PluginsChanged != nil {
				a.cfg.PluginsChanged()
			}
			if err != nil {
				return nil, err
			}
			return &r, nil
		}
	}
	prefix := strings.ReplaceAll(strings.TrimPrefix(name, "@"), "/", "-") + "-"
	// Select by npm archive filename: a damaged matching file must fail
	// Prepare with its real diagnostics, rather than look like a missing package.
	for _, path := range a.cfg.Preinstall {
		file := filepath.Base(path)
		if !strings.HasPrefix(file, prefix) || !strings.HasSuffix(file, ".tgz") {
			continue
		}
		version := strings.TrimSuffix(strings.TrimPrefix(file, prefix), ".tgz")
		if _, err := pkg.Satisfies(version, "*"); err != nil {
			continue
		}
		plan, err := a.Plugins.Prepare(ctx, path)
		if err != nil {
			return nil, err
		}
		defer a.Plugins.Discard(plan)
		if plan.Package.Name != name {
			return nil, fmt.Errorf("随包插件已改变：需要 %s，校验后得到 %s", name, plan.Package.Name)
		}
		if !plan.OK() {
			var messages []string
			for _, problem := range plan.Problems {
				messages = append(messages, problem.Message)
			}
			return nil, errors.New(strings.Join(messages, "; "))
		}
		if !a.approveBundledUpdate(ctx, plan) {
			return nil, errors.New("未同意新的插件权限")
		}
		rec, err := a.InstallPlugin(ctx, plan)
		if a.cfg.PluginsChanged != nil {
			a.cfg.PluginsChanged()
		}
		return rec, err
	}
	return nil, fmt.Errorf("安装包中没有可用的 %s 插件包，请重新安装完整版 Alcove 或从文件安装插件", name)
}

func (a *App) preinstallOne(ctx context.Context, path string) (bool, error) {
	p, err := pkg.Inspect(path)
	if err != nil {
		return false, err
	}
	// The names installed once, so an uninstalled one stays uninstalled.
	var offered []string
	listPath := filepath.Join(a.Layout.Plugins(), "preinstalled.json")
	if err := fsutil.ReadJSON(listPath, &offered); err != nil {
		return false, err
	}
	recs, err := a.Plugins.List()
	if err != nil {
		return false, err
	}
	var cur *host.Installed
	for i := range recs {
		if recs[i].Name == p.Name {
			cur = &recs[i]
		}
	}
	switch {
	case cur == nil && slices.Contains(offered, p.Name):
		return false, nil // uninstalled by the user
	case cur != nil && cur.Incomplete:
		return false, nil // the plugin page offers the cleanup
	case cur != nil:
		if newer, err := pkg.Satisfies(cur.Version, "<"+p.Version); err != nil || !newer {
			// Installed before Alcove shipped it, at this version or later:
			// still mark it offered, or uninstalling it would bring it back.
			return false, offer(listPath, offered, p.Name)
		}
	}
	plan, err := a.Plugins.Prepare(ctx, path)
	if err != nil {
		return false, err
	}
	if !plan.OK() {
		a.Plugins.Discard(plan)
		return false, fmt.Errorf("%s", plan.Problems[0])
	}
	if !a.approveBundledUpdate(ctx, plan) {
		a.Plugins.Discard(plan)
		return false, fmt.Errorf("%s 权限或插件动作有变更，请在插件页确认更新", p.Name)
	}
	if _, err := a.InstallPlugin(ctx, plan); err != nil {
		return false, err
	}
	return true, offer(listPath, offered, p.Name)
}

// offer adds name to the shipped packages installed once (preinstalled.json).
func offer(listPath string, offered []string, name string) error {
	if slices.Contains(offered, name) {
		return nil
	}
	return fsutil.WriteJSON(listPath, append(offered, name), 0o600)
}

// requiredFirst orders shipped packages so that each comes after the shipped
// ones its alcove.requires names (cloister needs daily installed first). A
// package that cannot be read, or a requirement cycle, keeps its place;
// installing it then reports the problem.
func requiredFirst(paths []string) []string {
	needs := map[string][]string{} // path -> names it requires
	names := map[string]string{}   // name -> path
	for _, path := range paths {
		p, err := pkg.Inspect(path)
		if err != nil {
			continue
		}
		names[p.Name] = path
		reqs, _ := p.Requirements()
		for _, r := range reqs {
			needs[path] = append(needs[path], r.Name)
		}
	}
	var out []string
	placed := map[string]bool{}
	var place func(path string, seen map[string]bool)
	place = func(path string, seen map[string]bool) {
		if placed[path] || seen[path] {
			return
		}
		seen[path] = true
		for _, n := range needs[path] {
			if dep, ok := names[n]; ok {
				place(dep, seen)
			}
		}
		placed[path] = true
		out = append(out, path)
	}
	for _, path := range paths {
		place(path, map[string]bool{})
	}
	return out
}

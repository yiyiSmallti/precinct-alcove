package host

import (
	"maps"
	"runtime"
	"slices"
	"strings"
)

// NeedsReview blocks unattended bundled upgrades. Interactive installs
// already show the checked snapshot and wait for a decision.
func (p *Plan) NeedsReview() bool {
	old := p.Replaces
	if old == nil || p.Package == nil || p.Package.Alcove == nil {
		return false
	}
	a := p.Package.Alcove
	if p.SourceChanged() {
		return true
	}
	if !sameSet(old.Capabilities, a.Capabilities) ||
		!sameSet(old.Targets, a.Profiles) ||
		!sameSet(old.SkillDirs, a.SkillDirs) ||
		!sameSet(old.Previews, a.Previews) ||
		old.Contributes.ReviewKey() != a.Contributes.ReviewKey() ||
		old.SignedBy != p.SignedBy || (old.Sidecar != "") != (len(a.Sidecar) > 0) ||
		old.Assistant != a.Assistant || len(old.MCP) != len(a.MCP) {
		return true
	}
	for _, m := range old.MCP {
		srv, ok := a.MCP[m.Name]
		cmd, available := srv.CommandFor(runtime.GOOS)
		if !ok || !available || !slices.Equal(m.Args, srv.Args) || !maps.Equal(m.Env, srv.Env) || cmd != m.Command {
			return true
		}
	}
	return false
}

// SourceChanged reports that the update comes from somewhere else than the
// installed version did. A record from before sources were kept has none to
// compare. A new commit of the same repository is the same source.
func (p *Plan) SourceChanged() bool {
	return p.Replaces != nil && p.Replaces.Source != "" && origin(p.Replaces.Source) != origin(p.Source)
}

// The packages Alcove ships and its plugin market are one channel: a plugin
// moves between them with every release, the market always asks, and the
// signer is compared as well.
func origin(source string) string {
	if source == BundledSource {
		return MarketSource
	}
	if repo, _, ok := strings.Cut(source, " @ "); ok && strings.HasPrefix(source, GitSource) {
		return repo
	}
	return source
}

// Where a package came from, as kept in Installed.Source.
const (
	BundledSource = "Alcove 随包插件"
	GitSource     = "Git · "
	FolderSource  = "本地文件夹 · "
	FileSource    = "插件包文件"
	MarketSource  = "插件市场"
)

// EnabledFor reports whether the plugin takes part in workspaces of kind
// (personal, or an organisation's plugin name), as alcove.profiles says.
func (r Installed) EnabledFor(kind string) bool {
	return !r.Incomplete && (slices.Contains(r.Targets, kind) || r.Name == kind)
}

// ShownFor is EnabledFor for what a plugin adds to the window. One that
// declares no profiles only holds data and is for every workspace: what
// reads files or messages must declare them (pkg.Check).
func (r Installed) ShownFor(kind string) bool {
	return !r.Incomplete && len(r.Targets) == 0 || r.EnabledFor(kind)
}

func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

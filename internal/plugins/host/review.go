package host

import (
	"maps"
	"runtime"
	"slices"
)

// NeedsReview blocks unattended bundled upgrades. Interactive installs
// already show the checked snapshot and wait for a decision.
func (p *Plan) NeedsReview() bool {
	old := p.Replaces
	if old == nil || p.Package == nil || p.Package.Alcove == nil {
		return false
	}
	a := p.Package.Alcove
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

func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

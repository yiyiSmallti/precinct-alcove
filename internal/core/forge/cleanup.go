package forge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// OpenBranchPR uses the host's checkout, never Git metadata from the task.
// A missing tool, ambiguous remote or unsupported forge is not proof that
// there is no PR. Only a purely local repository needs no forge check.
func OpenBranchPR(ctx context.Context, dir, branch string, o Options) (bool, error) {
	remotes, err := git(ctx, dir, "remote")
	if err != nil || remotes == "" {
		return false, err
	}
	unknown := errors.New("无法确认远端仓库的 PR 状态")
	if remotes != "origin" {
		return false, unknown
	}
	origin, err := git(ctx, dir, "remote", "get-url", "--all", "origin")
	if err != nil || strings.ContainsAny(origin, "\r\n") {
		return false, unknown
	}
	r, err := parseRemote(origin)
	if err != nil || r.scheme != "https" && r.scheme != "http" {
		return false, unknown
	}
	if r.host == "github.com" {
		if o.GitHubCLI == nil {
			return false, errNoCLI
		}
		gh, env := o.GitHubCLI(ctx)
		if gh == "" {
			return false, errNoCLI
		}
		raw, err := runGH(ctx, gh, env, dir, "pr", "list", "--repo", r.owner+"/"+r.name, "--state", "open", "--head", branch, "--limit", "1", "--json", "number")
		var list []json.RawMessage
		if err != nil || json.Unmarshal([]byte(raw), &list) != nil || list == nil {
			return false, unknown
		}
		return len(list) != 0, nil
	}
	g, err := giteaFor(ctx, dir, r)
	if err != nil || g == nil {
		return false, unknown
	}
	_, open, err := g.find(ctx, "open", branch)
	return open, err
}

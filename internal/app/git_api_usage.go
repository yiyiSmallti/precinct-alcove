package app

import (
	"context"
	"net/url"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

// GitAPIUsage is what one sign-in on a code host has used of its requests.
type GitAPIUsage struct {
	Provider issues.Provider
	Name     string // the source's, or the host
	Limits   []issues.RateLimit
	Err      error
}

// GitAPIUsage asks GitHub and GitLab how many requests are used: for each
// issue source of theirs, and for gh and glab's own sign-in when no source
// uses it.
func (a *App) GitAPIUsage(ctx context.Context) ([]GitAPIUsage, error) {
	saved, err := a.IssueSources()
	if err != nil {
		return nil, err
	}
	var srcs []issues.SourceConfig
	covered := map[issues.Provider]bool{}
	for _, src := range saved {
		if src.Provider != issues.ProviderGitHub && src.Provider != issues.ProviderGitLab {
			continue
		}
		srcs = append(srcs, src)
		info, _ := issues.ProviderMeta(src.Provider)
		if src.EffectiveAuthMode() == issues.AuthCLI && sameURLHost(src.EffectiveBaseURL(), info.DefaultBaseURL) {
			covered[src.Provider] = true
		}
	}
	if !covered[issues.ProviderGitHub] && userGH(ctx) != "" {
		srcs = append(srcs, issues.SourceConfig{Provider: issues.ProviderGitHub, AuthMode: issues.AuthCLI, Label: "gh"})
	}
	if !covered[issues.ProviderGitLab] && userGLab(ctx) != "" {
		srcs = append(srcs, issues.SourceConfig{Provider: issues.ProviderGitLab, AuthMode: issues.AuthCLI, Label: "glab"})
	}
	out := make([]GitAPIUsage, len(srcs))
	var wait sync.WaitGroup
	for i, src := range srcs {
		out[i] = GitAPIUsage{Provider: src.Provider, Name: src.DisplayName()}
		wait.Go(func() {
			creds, err := a.issueCredentials(ctx, src)
			if err == nil {
				out[i].Limits, err = issues.RateLimits(ctx, src, creds, a.issueClientOpts())
			}
			out[i].Err = err
		})
	}
	wait.Wait()
	return out, nil
}

func sameURLHost(a, b string) bool {
	x, err := url.Parse(a)
	y, err2 := url.Parse(b)
	return err == nil && err2 == nil && x.Hostname() == y.Hostname()
}

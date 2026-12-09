package app

import (
	"context"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// SessionPullRequest is the pull request of a session's folder dir in
// workspace wsID, for its side panel: the one at known once the session
// is linked to it, else the one of dir's branch (nil when there is none).
// Gitea is read with the member's git credential, GitHub through the
// GitHub CLI plugin's gh or else the user's own, as their agent runs it.
func (a *App) SessionPullRequest(ctx context.Context, wsID, dir, known string) (*forge.PR, error) {
	return forge.Lookup(ctx, dir, known, forge.Options{GitHubCLI: func(ctx context.Context) (string, []string) {
		if w, err := a.Workspaces.Find(wsID); err == nil {
			lc := sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir}
			if dir != w.Dir {
				lc.Worktree = dir
			}
			for _, env := range a.Sidecars.LaunchHooks(ctx, lc).EnvBy {
				if gh := envValue(env, GitHubCLIEnv); gh != "" {
					return gh, env
				}
			}
		}
		return userGH(ctx), nil
	}})
}

// userGH is gh as the user's login shell finds it, looked up again after
// a while so one installed meanwhile is found.
var userGHCache struct {
	sync.Mutex
	path string
	at   time.Time
}

// FindGH looks gh up; e2e tests point it at a stand-in.
var FindGH = func(ctx context.Context) string { return termsess.Find(ctx, "gh") }

func userGH(ctx context.Context) string {
	userGHCache.Lock()
	defer userGHCache.Unlock()
	if userGHCache.at.IsZero() || time.Since(userGHCache.at) > 5*time.Minute {
		userGHCache.path, userGHCache.at = FindGH(ctx), time.Now()
	}
	return userGHCache.path
}

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// LookupPR reads a folder's pull request; tests point it at a stand-in
// forge instead of a network.
var LookupPR = forge.Lookup

// SessionPullRequest is the pull request of a session's folder dir in
// workspace wsID, for its side panel: the one at known once the session
// is linked to it, else the one of dir's branch (nil when there is none).
// Gitea is read with the member's git credential, GitHub through the
// GitHub CLI plugin's gh or else the user's own, as their agent runs it.
func (a *App) SessionPullRequest(ctx context.Context, wsID, dir, known string) (*forge.PR, error) {
	p, err := LookupPR(ctx, dir, known, a.forgeOptions(wsID, dir))
	a.markPRMerge(p)
	return p, err
}

func (a *App) forgeOptions(wsID, dir string) forge.Options {
	return forge.Options{Credentials: a.forgeCredentials, GitHubCLI: func(ctx context.Context) (string, []string) {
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
	}}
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

// The pull request each session is linked to, by workspace and task: this
// Alcove's own record (session-prs.json), so a window on a resident host
// keeps its links without writing the host's task list. A link outlives the
// branch: once merged and deleted, the session still shows its PR.
type sessionPRLink struct {
	URL    string `json:"url"`
	Number int    `json:"number,omitempty"`
}

// sessionPRsMu serializes the file's writes; reads go to the file, a few a
// minute while a session shows.
var sessionPRsMu sync.Mutex

func (a *App) sessionPRFile() string { return filepath.Join(a.cfg.DataDir, "session-prs.json") }

func (a *App) sessionPRsLocked() map[string]sessionPRLink {
	m := map[string]sessionPRLink{}
	if b, err := os.ReadFile(a.sessionPRFile()); err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

// SessionPRLink is the URL and number of the pull request the session is
// linked to; "" when none is.
func (a *App) SessionPRLink(wsID, task string) (string, int) {
	sessionPRsMu.Lock()
	defer sessionPRsMu.Unlock()
	l := a.sessionPRsLocked()[wsID+"\x00"+task]
	return l.URL, l.Number
}

// LinkSessionPR links the session to the pull request at url.
func (a *App) LinkSessionPR(wsID, task, url string, number int) error {
	sessionPRsMu.Lock()
	defer sessionPRsMu.Unlock()
	m := a.sessionPRsLocked()
	m[wsID+"\x00"+task] = sessionPRLink{URL: url, Number: number}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(a.sessionPRFile(), b, 0o600)
}

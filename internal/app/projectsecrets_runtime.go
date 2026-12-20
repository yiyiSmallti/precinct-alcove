package app

import (
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// runningProjectLaunch reuses the project environment of a matching live
// runtime when resolving the configured secrets fails (for example an
// external vault is temporarily unavailable). Sending a message to a task
// that is already running must not fail just because a new launch cannot
// resolve secrets.
func (a *App) runningProjectLaunch(w *workspace.Workspace, kind string, wti *worktree.Info) ([]string, string, bool) {
	if w == nil || a.Runtimes == nil {
		return nil, "", false
	}
	wantKind := alrt.NormalizeKind(kind)
	wantWT := ""
	if wti != nil {
		wantWT = wti.Name
	}
	owner := ownerKey(w)
	for _, info := range a.Runtimes.List() {
		p := a.Runtimes.Get(info.Key)
		if p == nil || p.Stopping() {
			continue
		}
		select {
		case <-p.Exited():
			continue
		default:
		}
		if p.Spec.Kind != wantKind || p.Spec.Cwd != w.Dir || p.Spec.Worktree != wantWT || p.Spec.Owner != owner {
			continue
		}
		var env []string
		if a.ProjectSecrets != nil {
			if entries, err := a.ProjectSecrets.List(w.ID); err == nil {
				for _, e := range entries {
					if e.StageOf() != projectsecrets.StageRuntime {
						continue
					}
					if v := envValue(p.Spec.Env, e.Name); v != "" {
						env = append(env, e.Name+"="+v)
					}
				}
			}
		}
		tuning := ""
		if i := strings.LastIndex(p.Spec.Tuning, "\nproject-secrets:"); i >= 0 {
			tuning = p.Spec.Tuning[i:]
		}
		return env, tuning, true
	}
	return nil, "", false
}

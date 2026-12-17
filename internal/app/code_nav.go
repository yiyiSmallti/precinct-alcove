package app

import (
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// CodeTrust is the user's answer to whether language servers, which may run
// a project's build scripts, can be started in its folder.
type CodeTrust string

const (
	CodeTrustUnasked CodeTrust = ""
	CodeTrustAllowed CodeTrust = "allowed"
	CodeTrustDenied  CodeTrust = "denied"
)

// CodeTrustOf is the answer for dir. A task's copy of the project at repo,
// made from the commit base, has the project's answer until it is given its
// own; but only commits the default branch holds are trusted with it, as
// others, a pull request's, may be anyone's.
func (a *App) CodeTrustOf(dir, repo, base string) CodeTrust {
	own := a.codeTrust(dir)
	if own != CodeTrustUnasked || repo == "" || filepath.Clean(repo) == filepath.Clean(dir) {
		return own
	}
	trust := a.codeTrust(repo)
	if trust == CodeTrustAllowed && !worktree.InDefaultBranch(repo, base) {
		return CodeTrustUnasked
	}
	return trust
}

func (a *App) codeTrust(dir string) CodeTrust {
	var saved struct {
		CodeTrust CodeTrust `json:"codeTrust"`
	}
	if fsutil.ReadJSON(a.projectFile(dir), &saved) != nil {
		return CodeTrustUnasked
	}
	switch saved.CodeTrust {
	case CodeTrustAllowed, CodeTrustDenied:
		return saved.CodeTrust
	}
	return CodeTrustUnasked
}

// SetCodeTrust keeps the user's answer for dir.
func (a *App) SetCodeTrust(dir string, t CodeTrust) error {
	return a.updateProject(dir, map[string]any{"codeTrust": t})
}

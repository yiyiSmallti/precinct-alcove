package worktree

import (
	"errors"
	"fmt"
	"strings"
)

// Delivery of coding tasks (ADR 0011 决定 3–4): the worktree starts from the
// remote's default branch, the host commits what the executor left, pushes
// the branch fast-forward only and never to the default branch.

// ErrNoRemote is RemoteBase's answer for a repository without origin.
var ErrNoRemote = errors.New("仓库没有远端 origin")

// ErrRemoteMoved is Push's answer when the remote branch has commits the
// local one does not: someone else pushed. Nothing is forced.
var ErrRemoteMoved = errors.New("远端分支被别人推过，快进推送被拒绝")

// RemoteBase fetches origin and returns its default branch and that
// branch's commit. A repository without origin is ErrNoRemote; a failed
// fetch is an error, never a silent fallback to HEAD.
func RemoteBase(repoRoot string) (sha, branch string, err error) {
	if _, err := git(repoRoot, "remote", "get-url", "origin"); err != nil {
		return "", "", ErrNoRemote
	}
	if _, err := git(repoRoot, "fetch", "--quiet", "origin"); err != nil {
		return "", "", fmt.Errorf("git fetch 失败：%w", err)
	}
	branch, err = DefaultBranch(repoRoot)
	if err != nil {
		return "", "", err
	}
	sha, err = git(repoRoot, "rev-parse", "--verify", "refs/remotes/origin/"+branch+"^{commit}")
	if err != nil {
		return "", "", fmt.Errorf("远端没有默认分支 %s：%w", branch, err)
	}
	return sha, branch, nil
}

// DefaultBranch is origin's default branch: what the remote's HEAD points
// at, else the local origin/HEAD, else main or master when origin has one.
func DefaultBranch(repoRoot string) (string, error) {
	if out, err := git(repoRoot, "ls-remote", "--symref", "origin", "HEAD"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if rest, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
				if name, _, ok := strings.Cut(rest, "\t"); ok && name != "" {
					return name, nil
				}
			}
		}
	}
	if out, err := git(repoRoot, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if name, ok := strings.CutPrefix(out, "origin/"); ok && name != "" {
			return name, nil
		}
	}
	for _, name := range []string{"main", "master"} {
		if _, err := git(repoRoot, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+name); err == nil {
			return name, nil
		}
	}
	return "", errors.New("认不出远端的默认分支")
}

// Head is the worktree's current commit.
func Head(info *Info) (string, error) { return git(info.Path, "rev-parse", "HEAD") }

// Commit adds every change in the worktree (the dependency links are
// excluded) and commits it. Nothing to commit is (false, HEAD, nil). The
// identity rule is the merge's: Alcove's only when user.email is empty,
// passed with -c, never written to git config.
func Commit(info *Info, repoRoot, message string) (committed bool, sha string, err error) {
	status, err := git(info.Path, "status", "--porcelain")
	if err != nil {
		return false, "", err
	}
	if status != "" {
		if _, err := git(info.Path, "add", "-A"); err != nil {
			return false, "", err
		}
		if _, err := git(info.Path, append(commitEnvArgs(repoRoot), "commit", "--no-verify", "-m", message)...); err != nil {
			return false, "", err
		}
		committed = true
	}
	sha, err = Head(info)
	return committed, sha, err
}

// Restore puts the worktree back at sha, dropping what was changed or
// committed since (an independent review is read-only). It reports whether
// anything had changed.
func Restore(info *Info, sha string) (bool, error) {
	head, err := Head(info)
	if err != nil {
		return false, err
	}
	status, err := git(info.Path, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	if head == sha && status == "" {
		return false, nil
	}
	if _, err := git(info.Path, "reset", "--hard", "--quiet", sha); err != nil {
		return true, err
	}
	if _, err := git(info.Path, "clean", "-fdq"); err != nil {
		return true, err
	}
	return true, nil
}

// Push pushes the worktree's branch to origin's remoteBranch, fast-forward
// only: no --force, no lease. A rejection because the remote branch moved
// is ErrRemoteMoved.
func Push(info *Info, remoteBranch string) error {
	out, err := git(info.Path, "push", "--porcelain", "origin", "refs/heads/"+info.Branch+":refs/heads/"+remoteBranch)
	if err == nil {
		return nil
	}
	msg := err.Error() + out
	for _, s := range []string{"[rejected]", "non-fast-forward", "fetch first", "stale info"} {
		if strings.Contains(msg, s) {
			return ErrRemoteMoved
		}
	}
	return err
}

// OriginURL is origin's URL.
func OriginURL(repoRoot string) (string, error) { return git(repoRoot, "remote", "get-url", "origin") }

package worktree

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	// A single-branch clone's configured fetch skips the default branch: fetch it by name.
	if _, err := git(repoRoot, "fetch", "--quiet", "origin", "+refs/heads/"+branch+":refs/remotes/origin/"+branch); err != nil {
		return "", "", fmt.Errorf("git fetch %s 失败：%w", branch, err)
	}
	if sha, err = remoteHead(repoRoot, branch); err != nil {
		return "", "", err
	}
	return sha, branch, nil
}

// RemoteBaseAt is RemoteBase of a repository someone else fetched: origin's
// branch as refs/remotes/origin holds it now, read without touching the
// network, with RemoteBase's errors.
func RemoteBaseAt(repoRoot, branch string) (sha string, err error) {
	if _, err := git(repoRoot, "remote", "get-url", "origin"); err != nil {
		return "", ErrNoRemote
	}
	return remoteHead(repoRoot, branch)
}

func remoteHead(repoRoot, branch string) (string, error) {
	sha, err := git(repoRoot, "rev-parse", "--verify", "refs/remotes/origin/"+branch+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("远端没有默认分支 %s：%w", branch, err)
	}
	return sha, nil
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

// Commit adds every change in the worktree and commits it, except the
// dependency links and the .env files copied in from the workspace (they
// stay out even when the baseline's .gitignore does not cover them).
// Nothing to commit is (false, HEAD, nil). The identity rule is the
// merge's: Alcove's only when user.email is empty, passed with -c, never
// written to git config.
func Commit(info *Info, repoRoot, message string, config ...string) (committed bool, sha string, err error) {
	if err := onBranch(info); err != nil {
		return false, "", err
	}
	status, err := git(info.Path, "status", "--porcelain")
	if err != nil {
		return false, "", err
	}
	if status != "" {
		args := []string{"add", "-A", "--", "."}
		copied, err := copiedEnvFiles(info, repoRoot)
		if err != nil {
			return false, "", err
		}
		for _, rel := range copied {
			args = append(args, ":(exclude,literal)"+rel)
		}
		if _, err := git(info.Path, args...); err != nil {
			return false, "", err
		}
		if _, err := git(info.Path, "diff", "--cached", "--quiet"); err != nil {
			if _, err := git(info.Path, slices.Concat(commitEnvArgs(repoRoot), config, []string{"commit", "--no-verify", "-m", message})...); err != nil {
				return false, "", err
			}
			committed = true
		}
	}
	sha, err = Head(info)
	return committed, sha, err
}

// copiedEnvFiles are the worktree's untracked .env and .env.* files that
// also sit, ignored, at the same place in the workspace: what populateDeps
// copied in.
func copiedEnvFiles(info *Info, repoRoot string) ([]string, error) {
	out, err := git(info.Path, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var copied []string
	for _, rel := range strings.Split(out, "\x00") {
		base := filepath.Base(rel)
		if rel == "" || (base != ".env" && !strings.HasPrefix(base, ".env.")) {
			continue
		}
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(rel))); err == nil {
			copied = append(copied, rel)
		}
	}
	return copied, nil
}

// onBranch refuses a worktree the executor switched off its branch: Commit
// and Push work on info.Branch, and a HEAD elsewhere would be reported but
// never pushed.
func onBranch(info *Info) error {
	cur, err := git(info.Path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return fmt.Errorf("worktree 不在分支 %s 上（HEAD 已分离）", info.Branch)
	}
	if cur != info.Branch {
		return fmt.Errorf("worktree 被切到了分支 %s，不是任务的分支 %s", cur, info.Branch)
	}
	return nil
}

// Restore puts the worktree back at sha, dropping what was changed or
// committed since (an independent review is read-only); the .env files
// copied in from the workspace stay. It reports whether anything had
// changed.
func Restore(info *Info, repoRoot, sha string) (bool, error) {
	head, err := Head(info)
	if err != nil {
		return false, err
	}
	copied, err := copiedEnvFiles(info, repoRoot)
	if err != nil {
		return false, err
	}
	statusArgs, cleanArgs := []string{"status", "--porcelain", "--", "."}, []string{"clean", "-fdq"}
	for _, rel := range copied {
		statusArgs = append(statusArgs, ":(exclude,literal)"+rel)
		cleanArgs = append(cleanArgs, "-e", "/"+rel)
	}
	status, err := git(info.Path, statusArgs...)
	if err != nil {
		return false, err
	}
	if head == sha && status == "" {
		return false, nil
	}
	if _, err := git(info.Path, "reset", "--hard", "--quiet", sha); err != nil {
		return true, err
	}
	if _, err := git(info.Path, cleanArgs...); err != nil {
		return true, err
	}
	return true, nil
}

// Push pushes the worktree's branch to origin's remoteBranch, fast-forward
// only: no --force, no lease. A rejection because the remote branch moved
// is ErrRemoteMoved.
func Push(info *Info, remoteBranch string) error {
	if err := onBranch(info); err != nil {
		return err
	}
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

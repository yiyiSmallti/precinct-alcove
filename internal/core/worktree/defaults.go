package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// UpdateDefault fetches origin and fast-forwards the local branch of origin's
// default one. It leaves the branch alone, without an error, when there is
// nothing safe to do: no origin, no such local branch, commits only the local
// one has, uncommitted changes, or a checkout somebody works in (inUse for
// the one at root, always for another).
func UpdateDefault(ctx context.Context, root string, inUse bool) error {
	if _, err := git(root, "remote", "get-url", "origin"); err != nil {
		return nil
	}
	args := gitArgs([]string{"fetch", "--quiet", "origin"})
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = root
	// Nobody is there to answer a prompt.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if _, err := runGit(cmd, args); err != nil {
		return err
	}
	branch, err := DefaultBranch(root)
	if err != nil {
		return err
	}
	ref, remote := "refs/heads/"+branch, "refs/remotes/origin/"+branch
	local, err := git(root, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return nil
	}
	next, err := git(root, "rev-parse", "--verify", "--quiet", remote)
	if err != nil || next == local {
		return nil
	}
	if _, err := git(root, "merge-base", "--is-ancestor", local, next); err != nil {
		return nil
	}
	list, err := git(root, "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}
	at, path := "", ""
	for line := range strings.Lines(list) {
		line = strings.TrimRight(line, "\r\n")
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			path = p
		} else if line == "branch "+ref {
			at = path
		}
	}
	if at == "" {
		_, err := git(root, "update-ref", ref, next, local)
		return err
	}
	if inUse || canonical(at) != canonical(root) {
		return nil
	}
	if status, err := git(root, "status", "--porcelain"); err != nil || status != "" {
		return err
	}
	_, err = git(root, "merge", "--ff-only", "--quiet", remote)
	return err
}

// DirsIn keeps the directories of dirs that commit base has.
func DirsIn(root, base string, dirs []string) []string {
	var out []string
	for _, d := range dirs {
		if d = relativePath(d); d == "" {
			continue
		}
		if kind, err := git(root, "cat-file", "-t", base+":"+d); err == nil && kind == "tree" {
			out = append(out, d)
		}
	}
	return out
}

// UpstreamBase is the commit the checkout's branch shares with its upstream,
// and the upstream's name: what differs from it was not pushed yet.
func UpstreamBase(info *Info, repoRoot string) (base, name string, err error) {
	ref, err := worktreeGit(info, repoRoot, "rev-parse", "--symbolic-full-name", "@{upstream}")
	if err != nil || !strings.HasPrefix(ref, "refs/") {
		// A push without -u still leaves the remote's branch behind.
		ref = "refs/remotes/origin/" + info.Branch
	}
	base, err = worktreeGit(info, repoRoot, "merge-base", "HEAD", ref)
	if err != nil {
		return "", "", fmt.Errorf("没有上游分支：%w", err)
	}
	if !isHex(base) {
		return "", "", errors.New("没有上游分支")
	}
	name = strings.TrimPrefix(strings.TrimPrefix(ref, "refs/remotes/"), "refs/heads/")
	return base, name, nil
}

package worktree

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// OffBranchError is what TakeBack, and so Commit, Push and MergeBranch,
// answer when the worktree's HEAD is off the task's branch and could not be
// put back: trying again changes nothing until someone does.
type OffBranchError struct {
	Branch string // the task's branch
	Head   string // the branch HEAD is on; "" when detached
	Why    string
}

func (e *OffBranchError) Error() string {
	where := "worktree 的 HEAD 已分离，不在任务分支 " + e.Branch + " 上"
	if e.Head != "" {
		where = "worktree 被切到了分支 " + e.Head + "，不是任务的分支 " + e.Branch
	}
	if e.Why != "" {
		where += "：" + e.Why
	}
	return where + "。宿主不替它提交或推送；把要留的提交合进 " + e.Branch + "，在 worktree 里 git switch " + e.Branch + " 后再继续"
}

// Adoption is what TakeBack did: From is the branch HEAD was on ("" when it
// was on the task's already), Old and Head the task branch's commit before
// and after, Deleted whether From was removed.
type Adoption struct {
	From, Old, Head string
	Deleted         bool
}

// TakeBack puts HEAD back on the task's branch when the executor moved it
// to another local branch (a project skill giving every change its own
// branch, 2026-12-18): the executor's commits are the task's. HEAD at the
// task branch's commit just goes back. A branch with commits on top of the
// task branch is taken only when this worktree created it, so another
// task's branch or the user's never lands in this task's push: the task
// branch fast-forwards to it. Only refs move; the index and files stay, and
// uncommitted changes with them. The branch this worktree created is then
// deleted: a stale copy of the task branch the next round could switch to
// again. Anything else is an *OffBranchError.
func TakeBack(info *Info) (Adoption, error) {
	return takeBack(info, func(args ...string) (string, error) { return git(info.Path, args...) })
}

// gitIn runs git in one worktree.
type gitIn func(args ...string) (string, error)

func takeBack(info *Info, run gitIn) (Adoption, error) {
	ref := "refs/heads/" + info.Branch
	cur, err := run("symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return Adoption{}, &OffBranchError{Branch: info.Branch}
	}
	if cur == ref {
		return Adoption{}, nil
	}
	from := strings.TrimPrefix(cur, "refs/heads/")
	off := func(why string) (Adoption, error) {
		return Adoption{}, &OffBranchError{Branch: info.Branch, Head: from, Why: why}
	}
	task, err := run("rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return off("任务分支不见了")
	}
	head, err := run("rev-parse", "--verify", "--quiet", cur+"^{commit}")
	if err != nil {
		return off("它还没有提交")
	}
	if _, err := run("merge-base", "--is-ancestor", task, head); err != nil {
		return off(fmt.Sprintf("它不是接着任务分支往下做的（任务分支的提交 %.8s 不在它的历史里）", task))
	}
	out, err := run("worktree", "list", "--porcelain", "-z")
	if err != nil {
		return Adoption{}, err
	}
	checkedOut := map[string]int{}
	for _, field := range strings.Split(out, "\x00") {
		if b, ok := strings.CutPrefix(field, "branch "); ok {
			checkedOut[b]++
		}
	}
	if checkedOut[ref] > 0 {
		return off("任务分支在另一个 worktree 里检出着")
	}
	created := createdHere(run, from)
	if head != task {
		if !created {
			return off("这个分支不是在这个 worktree 里新建的，宿主不把它的提交并进任务分支")
		}
		if _, err := run("update-ref", "-m", "alcove: take over "+from, ref, head, task); err != nil {
			return Adoption{}, err
		}
	}
	if _, err := run("symbolic-ref", "-m", "alcove: back on "+info.Branch, "HEAD", ref); err != nil {
		return Adoption{}, err
	}
	a := Adoption{From: from, Old: task, Head: head}
	// Checked out in another worktree too (--ignore-other-worktrees), it stays.
	if created && checkedOut[cur] == 1 {
		_, err := run("update-ref", "-d", cur, head)
		a.Deleted = err == nil
	}
	return a, nil
}

// createdHere reports whether branch was made by a switch in run's worktree
// (git checkout -b, git switch -c): the branch's first reflog entry and the
// worktree's own HEAD moving to it are the same moment. Without reflogs
// nothing is known, and it is false.
func createdHere(run gitIn, branch string) bool {
	born := reflog(run, "refs/heads/"+branch)
	if len(born) == 0 {
		return false
	}
	at := born[len(born)-1].at
	for _, e := range reflog(run, "HEAD") {
		if strings.HasPrefix(e.subject, "checkout: moving from ") && strings.HasSuffix(e.subject, " to "+branch) && e.at >= at && e.at-at <= 2 {
			return true
		}
	}
	return false
}

type reflogEntry struct {
	at      int64
	subject string
}

// reflog is ref's reflog, newest first; nil when it has none.
func reflog(run gitIn, ref string) []reflogEntry {
	out, err := run("reflog", "show", "--date=unix", "--format=%gd%x09%gs", ref, "--")
	if err != nil {
		return nil
	}
	var entries []reflogEntry
	for _, line := range strings.Split(out, "\n") {
		sel, subject, _ := strings.Cut(line, "\t")
		_, at, ok := strings.Cut(strings.TrimSuffix(sel, "}"), "@{")
		n, err := strconv.ParseInt(at, 10, 64)
		if ok && err == nil {
			entries = append(entries, reflogEntry{at: n, subject: subject})
		}
	}
	return entries
}

func onBranch(info *Info) error {
	_, err := TakeBack(info)
	return err
}

// Restore puts the worktree back at sha, dropping what was changed or
// committed since (an independent review is read-only); the .env files
// copied in from the workspace stay. It reports whether anything had
// changed.
func Restore(info *Info, repoRoot, sha string) (bool, error) {
	ref := "refs/heads/" + info.Branch
	cur, _ := git(info.Path, "symbolic-ref", "--quiet", "HEAD")
	moved := cur != ref
	if moved {
		// A reviewer that switched branch or detached HEAD goes back to the
		// task's branch first, so the reset moves that one, never a branch
		// it switched to; one it created holds only what the review drops.
		if _, err := git(info.Path, "symbolic-ref", "-m", "alcove: back on "+info.Branch, "HEAD", ref); err != nil {
			return false, err
		}
		if b, ok := strings.CutPrefix(cur, "refs/heads/"); ok && createdHere(func(args ...string) (string, error) { return git(info.Path, args...) }, b) {
			_, _ = git(info.Path, "update-ref", "-d", cur)
		}
	}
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
		return moved, nil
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

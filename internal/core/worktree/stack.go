package worktree

import (
	"errors"
	"fmt"
	"slices"
)

// ErrMergeConflict is MergeBranch's answer when origin's branch does not
// merge cleanly: the merge was undone and the worktree is as it was.
var ErrMergeConflict = errors.New("合并有冲突，已撤销这次合并")

// MergeBranch fetches origin's branch and merges it into the worktree's own
// with a merge commit, never a rebase: what a stacked task does once the
// task under it was merged. It reports whether HEAD moved. A conflict is
// undone and reported as ErrMergeConflict.
func MergeBranch(info *Info, branch string) (moved bool, err error) {
	if err := onBranch(info); err != nil {
		return false, err
	}
	if err := validBranch(info.Path, branch); err != nil {
		return false, err
	}
	out, err := git(info.Path, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return false, err
	}
	if out != "" {
		return false, errors.New("副本里有未提交的改动，先提交后再合并")
	}
	remote := "refs/remotes/origin/" + branch
	if _, err := git(info.Path, "fetch", "--quiet", "origin", "+refs/heads/"+branch+":"+remote); err != nil {
		return false, fmt.Errorf("git fetch %s 失败：%w", branch, err)
	}
	before, err := Head(info)
	if err != nil {
		return false, err
	}
	args := slices.Concat(commitEnvArgs(info.Path), []string{"merge", "--no-edit", "--no-verify", remote})
	if _, err := git(info.Path, args...); err != nil {
		unmerged, _ := git(info.Path, "ls-files", "--unmerged")
		_, _ = git(info.Path, "merge", "--abort")
		if unmerged != "" {
			return false, ErrMergeConflict
		}
		return false, err
	}
	after, err := Head(info)
	return after != before, err
}

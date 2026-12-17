package app

import (
	"errors"
	"strings"
)

// Hash Git's logical index entries, not stat caches or the worktree.
// --revs-only also succeeds for an unborn branch, returning no parent.
func mobileIndexVersion(run func(...string) (string, error)) (string, string, error) {
	entries, err := run("ls-files", "--stage", "-z")
	if err != nil {
		return "", "", err
	}
	parent, err := run("rev-parse", "--revs-only", "HEAD")
	if err != nil {
		return "", "", err
	}
	branch, err := run("branch", "--show-current")
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(branch), mobileRevision([]byte(branch + "\x00" + parent + "\x00" + entries)), nil
}

func checkMobileIndex(run func(...string) (string, error), branch, revision string) error {
	current, version, err := mobileIndexVersion(run)
	if err != nil {
		return err
	}
	if branch != current || revision != version {
		return errors.New("分支或暂存内容已改变，请刷新后再提交")
	}
	return nil
}

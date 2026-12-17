package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
)

// mobileRepo runs Git in one repository: run returns a bounded output,
// stream copies an unbounded one without keeping it.
type mobileRepo struct {
	run    func(args ...string) (string, error)
	stream func(w io.Writer, args ...string) error
}

// indexVersion hashes Git's logical index entries, not stat caches or the
// worktree. Their list grows with the repository, not with the changes, so
// it is hashed as Git writes it. --revs-only also succeeds for an unborn
// branch, returning no parent.
func (g mobileRepo) indexVersion() (branch, version string, err error) {
	parent, err := g.run("rev-parse", "--revs-only", "HEAD")
	if err != nil {
		return "", "", err
	}
	branch, err = g.run("branch", "--show-current")
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", branch, parent)
	if err = g.stream(h, "ls-files", "--stage", "-z"); err != nil {
		return "", "", err
	}
	return strings.TrimSpace(branch), fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (g mobileRepo) checkIndex(branch, revision string) error {
	current, version, err := g.indexVersion()
	if err != nil {
		return err
	}
	if branch != current || revision != version {
		return errors.New("分支或暂存内容已改变，请刷新后再提交")
	}
	return nil
}

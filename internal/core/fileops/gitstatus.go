package fileops

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// GitFileStatus represents the Git status of a file or propagated folder.
type GitFileStatus string

const (
	GitNone      GitFileStatus = ""
	GitModified  GitFileStatus = "modified"
	GitAdded     GitFileStatus = "added"
	GitDeleted   GitFileStatus = "deleted"
	GitRenamed   GitFileStatus = "renamed"
	GitCopied    GitFileStatus = "copied"
	GitUntracked GitFileStatus = "untracked"
	GitIgnored   GitFileStatus = "ignored"
)

// Badge returns the single-letter status badge shown in the file tree.
func (s GitFileStatus) Badge() string {
	switch s {
	case GitModified:
		return "M"
	case GitAdded:
		return "A"
	case GitDeleted:
		return "D"
	case GitRenamed:
		return "R"
	case GitCopied:
		return "C"
	case GitUntracked:
		return "U"
	default:
		return ""
	}
}

func gitStatusPriority(s GitFileStatus) int {
	switch s {
	case GitDeleted:
		return 5
	case GitModified:
		return 4
	case GitAdded, GitUntracked:
		return 3
	case GitRenamed:
		return 2
	case GitCopied:
		return 1
	default:
		return 0
	}
}

// GitStatusMap is what Git says of the files under a folder, by their paths
// from the top of the repository.
type GitStatusMap struct {
	dir     string // the folder asked about
	prefix  string // dir from the top of the repository, "" or ending in "/"
	files   map[string]GitFileStatus
	folders map[string]GitFileStatus
}

// StatusOf returns the status of the item at absPath. What is in an ignored
// or untracked folder has the folder's.
func (m *GitStatusMap) StatusOf(absPath string, isDir bool) GitFileStatus {
	if m == nil {
		return GitNone
	}
	rel, err := filepath.Rel(m.dir, absPath)
	if err != nil || !filepath.IsLocal(rel) {
		return GitNone
	}
	p := path.Join(m.prefix, filepath.ToSlash(rel))
	if isDir {
		if s := m.folders[p]; s != GitNone {
			return s
		}
	}
	if s := m.files[p]; s != GitNone {
		return s
	}
	for p = path.Dir(p); p != "." && p != "/"; p = path.Dir(p) {
		if s := m.files[p]; s == GitIgnored || s == GitUntracked {
			return s
		}
	}
	return GitNone
}

// ReadGitStatus returns the status of the files under dir, or nil when it is
// not in a repository.
func ReadGitStatus(ctx context.Context, dir string) (*GitStatusMap, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		// Looking must not take the lock a git command of the user's needs.
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		cmd.WaitDelay = time.Second
		hideConsoleWindow(cmd)
		return cmd.Output()
	}
	prefix, err := run("rev-parse", "--show-prefix")
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, nil
	}
	out, err := run("-c", "core.longpaths=true", "status", "--porcelain=v1", "-z", "-uall", "--ignored=matching", "--", ".")
	if err != nil {
		return nil, err
	}
	return parseGitStatus(dir, strings.TrimRight(string(prefix), "\r\n"), out), nil
}

// parseGitStatus reads `git status --porcelain=v1 -z`.
func parseGitStatus(dir, prefix string, raw []byte) *GitStatusMap {
	m := &GitStatusMap{dir: filepath.Clean(dir), prefix: prefix, files: map[string]GitFileStatus{}, folders: map[string]GitFileStatus{}}
	parts := bytes.Split(raw, []byte{0})
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if len(rec) < 4 {
			continue
		}
		x, y := rec[0], rec[1]
		p := strings.TrimSuffix(string(rec[3:]), "/")
		// The path it was renamed or copied from follows.
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
		st := classifyXY(x, y)
		if st == GitNone || p == "" {
			continue
		}
		if gitStatusPriority(st) >= gitStatusPriority(m.files[p]) {
			m.files[p] = st
		}
		// The folders around a change show it, but for a file gone, which is
		// not in the tree to be found, and for ignored ones.
		if st == GitDeleted || st == GitIgnored {
			continue
		}
		for d := path.Dir(p); d != "." && d != "/"; d = path.Dir(d) {
			if gitStatusPriority(st) <= gitStatusPriority(m.folders[d]) {
				break // and so do those above
			}
			m.folders[d] = st
		}
	}
	return m
}

func classifyXY(x, y byte) GitFileStatus {
	switch {
	case x == '?' && y == '?':
		return GitUntracked
	case x == '!' && y == '!':
		return GitIgnored
	}
	var best GitFileStatus
	for _, c := range []byte{x, y} {
		var cur GitFileStatus
		switch c {
		case 'D':
			cur = GitDeleted
		case 'M', 'U', 'T':
			cur = GitModified
		case 'A':
			cur = GitAdded
		case 'R':
			cur = GitRenamed
		case 'C':
			cur = GitCopied
		}
		if gitStatusPriority(cur) > gitStatusPriority(best) {
			best = cur
		}
	}
	return best
}

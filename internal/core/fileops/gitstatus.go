package fileops

import (
	"bytes"
	"context"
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

// GitStatusMap holds per-file and propagated ancestor-directory Git statuses
// keyed by cleaned absolute path.
type GitStatusMap struct {
	Root      string
	AliasRoot string // non-symlink-resolved root when caller dir differs from git's realpath (e.g. /var vs /private/var on macOS)
	Files     map[string]GitFileStatus
	Folders   map[string]GitFileStatus
	Ignored   map[string]bool
}

// StatusOf returns the Git status for an absolute file or directory path.
func (m *GitStatusMap) StatusOf(absPath string, isDir bool) (GitFileStatus, bool) {
	if m == nil {
		return GitNone, false
	}
	clean := filepath.Clean(absPath)
	st, ign := m.lookup(clean, isDir)
	if st != GitNone || ign {
		return st, ign
	}
	if m.AliasRoot != "" && m.AliasRoot != m.Root {
		if rel, err := filepath.Rel(m.AliasRoot, clean); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			mapped := filepath.Clean(filepath.Join(m.Root, rel))
			return m.lookup(mapped, isDir)
		}
	}
	return GitNone, false
}

func (m *GitStatusMap) lookup(clean string, isDir bool) (GitFileStatus, bool) {
	ignored := m.Ignored[clean]
	if isDir {
		return m.Folders[clean], ignored
	}
	return m.Files[clean], ignored
}

// ReadGitStatus runs `git status --porcelain=v1 -z -uall --ignored=matching`
// inside dir and computes file statuses and folder propagation (matching Orca:
// `deleted` does not propagate to ancestor folders).
func ReadGitStatus(ctx context.Context, dir string) (*GitStatusMap, error) {
	if dir == "" {
		return nil, nil
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Find git repo top-level so paths returned by git status (always relative
	// to repo root) resolve accurately even when dir is a subdirectory.
	topCmd := exec.CommandContext(tctx, "git", "-C", dir, "rev-parse", "--show-toplevel")
	hideConsoleWindow(topCmd)
	topOut, err := topCmd.Output()
	if err != nil {
		return nil, nil // not a git repo or git unavailable
	}
	repoRoot := strings.TrimSpace(string(topOut))
	if repoRoot == "" {
		return nil, nil
	}
	repoRoot = filepath.Clean(repoRoot)

	cmd := exec.CommandContext(tctx, "git", "-C", repoRoot, "status", "--porcelain=v1", "-z", "-uall", "--ignored=matching")
	hideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	m := ParseGitStatusPorcelainZ(repoRoot, out)
	cleanDir := filepath.Clean(dir)
	if evalDir, err := filepath.EvalSymlinks(cleanDir); err == nil {
		evalDir = filepath.Clean(evalDir)
		if evalDir == repoRoot && cleanDir != repoRoot {
			m.AliasRoot = cleanDir
		} else if rel, rerr := filepath.Rel(repoRoot, evalDir); rerr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			// dir is a subdir of repoRoot via a symlinked prefix: strip rel from cleanDir.
			suffix := string(filepath.Separator) + rel
			if strings.HasSuffix(cleanDir, suffix) {
				m.AliasRoot = filepath.Clean(strings.TrimSuffix(cleanDir, suffix))
			}
		}
	}
	return m, nil
}

// ParseGitStatusPorcelainZ parses NUL-delimited `git status --porcelain=v1 -z`
// output into a GitStatusMap with ancestor directory propagation.
func ParseGitStatusPorcelainZ(repoRoot string, raw []byte) *GitStatusMap {
	m := &GitStatusMap{
		Root:    filepath.Clean(repoRoot),
		Files:   map[string]GitFileStatus{},
		Folders: map[string]GitFileStatus{},
		Ignored: map[string]bool{},
	}
	if len(raw) == 0 {
		return m
	}

	parts := bytes.Split(raw, []byte{0})
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if len(rec) < 4 {
			continue
		}
		x, y := rec[0], rec[1]
		relSlash := strings.TrimSuffix(string(rec[3:]), "/")
		// Rename/copy entries are followed by an extra NUL-terminated original path.
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
		if relSlash == "" {
			continue
		}
		absPath := filepath.Clean(filepath.Join(m.Root, filepath.FromSlash(relSlash)))
		if x == '!' && y == '!' {
			m.Ignored[absPath] = true
			continue
		}

		st := classifyXY(x, y)
		if st == GitNone {
			continue
		}
		if prev := m.Files[absPath]; gitStatusPriority(st) > gitStatusPriority(prev) {
			m.Files[absPath] = st
		}

		// Propagate to ancestor folders except deleted (matching Orca).
		if st != GitDeleted {
			dirRel := path.Dir(relSlash)
			for dirRel != "" && dirRel != "." && dirRel != "/" {
				absDir := filepath.Clean(filepath.Join(m.Root, filepath.FromSlash(dirRel)))
				if prev := m.Folders[absDir]; gitStatusPriority(st) > gitStatusPriority(prev) {
					m.Folders[absDir] = st
				}
				next := path.Dir(dirRel)
				if next == dirRel {
					break
				}
				dirRel = next
			}
		}
	}
	return m
}

func classifyXY(x, y byte) GitFileStatus {
	if x == '?' && y == '?' {
		return GitUntracked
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

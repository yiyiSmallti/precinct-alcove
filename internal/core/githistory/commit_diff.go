package githistory

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	MaxDiffFileLines  = 5000
	MaxDiffTotalBytes = 2 << 20
)

// LoadCommitDiff compares the selected commit to its first parent, including
// merges. For a root commit diff-tree --root supplies the empty tree.
func LoadCommitDiff(ctx context.Context, dir, commitID string) (*CommitDiffResult, error) {
	if !IsFullOID(commitID) {
		return nil, errors.New("需要完整的提交哈希")
	}
	out, _, err := runGit(ctx, dir, []string{"rev-list", "--parents", "-n1", commitID + "^{commit}", "--"}, runOpts{})
	parts := strings.Fields(string(out))
	if err != nil || len(parts) == 0 || !IsFullOID(parts[0]) {
		return nil, fmt.Errorf("找不到提交 %s", commitID)
	}
	res := &CommitDiffResult{CommitOID: parts[0], ShortOID: ShortHash(parts[0]), BaseShort: "空树"}
	args := []string{"diff-tree", "-r", "--root", "--no-commit-id", "--no-color", "--no-textconv", "--no-ext-diff",
		"--find-renames", "--submodule=short", "--no-relative", "--raw", "--numstat", "-z"}
	if len(parts) > 1 {
		res.ParentOID = parts[1]
		res.BaseShort = ShortHash(parts[1])
		args = append(args, parts[1])
	}
	args = append(args, parts[0], "--")
	// Read metadata even for a commit whose patch exceeds the output limit.
	raw, _, err := runGit(ctx, dir, append([]string{args[0], "-p"}, args[1:]...), runOpts{maxBytes: 16 << 20})
	if errors.Is(err, errOutputTooLarge) {
		raw, _, err = runGit(ctx, dir, args, runOpts{})
	}
	if err != nil {
		return nil, err
	}
	res.Files, err = parseCommitDiff(string(raw))
	if err != nil {
		return nil, err
	}
	return res, nil
}

// Use Git's NUL-delimited path records. Patch headers are ambiguous for
// binary files, renames and filenames containing whitespace or quotes.
func parseCommitDiff(raw string) ([]CommitFileDiff, error) {
	invalid := errors.New("无法解析 Git 改动清单")
	var files []CommitFileDiff
	var typeChanged []bool
	next := func() string {
		var field string
		field, raw, _ = strings.Cut(raw, "\x00")
		return field
	}
	for strings.HasPrefix(raw, ":") {
		fields := strings.Fields(next())
		if len(fields) != 5 || fields[4] == "" {
			return nil, invalid
		}
		f := CommitFileDiff{Path: next(), Status: "modified"}
		changed := false
		switch fields[4][0] {
		case 'A':
			f.Status = "added"
		case 'D':
			f.Status = "deleted"
		case 'R':
			f.Status = "renamed"
			f.OldPath, f.Path = f.Path, next()
		case 'T':
			// A type change has one raw and numstat record, but Git writes
			// its patch as a deletion followed by a creation.
			changed = true
		}
		if f.Path == "" {
			return nil, invalid
		}
		files = append(files, f)
		typeChanged = append(typeChanged, changed)
	}
	for i := range files {
		f := &files[i]
		stat := strings.SplitN(next(), "\t", 3)
		if len(stat) != 3 {
			return nil, invalid
		}
		path := stat[2]
		if path == "" {
			if next() != f.OldPath {
				return nil, invalid
			}
			path = next()
		}
		if path != f.Path {
			return nil, invalid
		}
		f.Binary = stat[0] == "-"
		if !f.Binary {
			a, e1 := strconv.Atoi(stat[0])
			d, e2 := strconv.Atoi(stat[1])
			if e1 != nil || e2 != nil {
				return nil, invalid
			}
			f.Added, f.Removed = a, d
		}
	}
	patch := strings.TrimPrefix(raw, "\x00")
	takeSection := func() string {
		if patch == "" {
			return ""
		}
		end := strings.Index(patch, "\ndiff --git ")
		if end < 0 {
			end = len(patch)
		} else {
			end++
		}
		text := patch[:end]
		patch = patch[end:]
		return text
	}
	budget := MaxDiffTotalBytes
	for i := range files {
		f := &files[i]
		if patch == "" {
			f.TooBig = !f.Binary
			continue
		}
		text := takeSection()
		if typeChanged[i] {
			text += takeSection()
		}
		if f.Binary {
			continue
		}
		if len(text) > budget || f.Added+f.Removed > MaxDiffFileLines {
			f.TooBig = true
			continue
		}
		f.Text = strings.Clone(text)
		budget -= len(text)
	}
	return files, nil
}

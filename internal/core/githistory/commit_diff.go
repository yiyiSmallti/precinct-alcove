package githistory

import (
	"context"
	"fmt"
	"strings"
)

// Size caps for per-file and total commit diff payloads.
const (
	MaxDiffFileLines  = 5000
	MaxDiffTotalBytes = 2 << 20
)

// LoadCommitDiff returns the changed files and unified diffs introduced by commitID
// compared to its first parent (or empty tree for a root commit).
func LoadCommitDiff(ctx context.Context, dir, commitID string) (*CommitDiffResult, error) {
	if !IsSafeRef(commitID) {
		return nil, fmt.Errorf("无效的提交哈希：%s", commitID)
	}
	revOut, _, err := runGit(ctx, dir, []string{
		"rev-list", "--parents", "-n", "1", "--no-walk=unsorted", "--end-of-options", commitID + "^{commit}",
	}, runOpts{})
	if err != nil {
		return nil, fmt.Errorf("找不到提交 %s", commitID)
	}
	parts := strings.Fields(strings.TrimSpace(string(revOut)))
	if len(parts) == 0 || !IsFullOID(parts[0]) {
		return nil, fmt.Errorf("找不到提交 %s", commitID)
	}
	oid := parts[0]
	parentOID := ""
	baseShort := "空树"
	if len(parts) > 1 && IsFullOID(parts[1]) {
		parentOID = parts[1]
		baseShort = ShortHash(parentOID)
	}

	raw, _, err := runGit(ctx, dir, []string{
		"show",
		"--root",
		"-m",
		"--first-parent",
		"--no-show-signature",
		"--no-color",
		"--find-renames",
		"--format=",
		oid,
	}, runOpts{maxBytes: 16 << 20})
	if err != nil {
		return nil, err
	}

	files := parseMultiFileDiff(string(raw))
	total := 0
	for i := range files {
		if files[i].Binary {
			files[i].Text = ""
			continue
		}
		total += len(files[i].Text)
		if files[i].Added+files[i].Removed > MaxDiffFileLines || total > MaxDiffTotalBytes {
			files[i].Text = ""
			files[i].TooBig = true
		}
	}

	return &CommitDiffResult{
		CommitOID: oid,
		ParentOID: parentOID,
		ShortOID:  ShortHash(oid),
		BaseShort: baseShort,
		Files:     files,
	}, nil
}

func parseMultiFileDiff(raw string) []CommitFileDiff {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	chunks := strings.Split("\n"+raw, "\ndiff --git ")
	out := make([]CommitFileDiff, 0, len(chunks)-1)
	for _, ch := range chunks[1:] {
		ch = strings.TrimSuffix(ch, "\n")
		f := CommitFileDiff{Status: "modified"}
		lines := strings.Split(ch, "\n")
		head := "diff --git " + lines[0]
		inHunk := false
		for _, l := range lines {
			switch {
			case strings.HasPrefix(l, "@@ "):
				inHunk = true
			case !inHunk && strings.HasPrefix(l, "new file mode"):
				f.Status = "added"
			case !inHunk && strings.HasPrefix(l, "deleted file mode"):
				f.Status = "deleted"
			case !inHunk && strings.HasPrefix(l, "rename from "):
				f.Status = "renamed"
				f.OldPath = unquoteGitPath(strings.TrimPrefix(l, "rename from "))
			case !inHunk && strings.HasPrefix(l, "rename to "):
				f.Path = unquoteGitPath(strings.TrimPrefix(l, "rename to "))
			case !inHunk && (strings.HasPrefix(l, "Binary files") || l == "GIT binary patch"):
				f.Binary = true
			case !inHunk && strings.HasPrefix(l, "+++ b/"):
				if f.Path == "" {
					f.Path = unquoteGitPath(strings.TrimPrefix(l, "+++ b/"))
				}
			case !inHunk && strings.HasPrefix(l, `+++ "b/`):
				if f.Path == "" {
					f.Path = strings.TrimPrefix(unquoteGitPath(strings.TrimPrefix(l, "+++ ")), "b/")
				}
			case !inHunk && strings.HasPrefix(l, "--- a/"):
				if f.Path == "" && f.Status == "deleted" {
					f.Path = unquoteGitPath(strings.TrimPrefix(l, "--- a/"))
				}
			case !inHunk && strings.HasPrefix(l, `--- "a/`):
				if f.Path == "" && f.Status == "deleted" {
					f.Path = strings.TrimPrefix(unquoteGitPath(strings.TrimPrefix(l, "--- ")), "a/")
				}
			case inHunk && strings.HasPrefix(l, "+"):
				f.Added++
			case inHunk && strings.HasPrefix(l, "-"):
				f.Removed++
			}
		}
		if f.Path == "" {
			if parts := strings.Fields(head); len(parts) >= 4 {
				f.Path = strings.TrimPrefix(unquoteGitPath(parts[3]), "b/")
			}
		}
		if f.Status == "renamed" && f.OldPath == f.Path {
			f.OldPath = ""
		}
		f.Text = head + "\n" + strings.Join(lines[1:], "\n")
		out = append(out, f)
	}
	return out
}

func unquoteGitPath(p string) string {
	p = strings.TrimSpace(p)
	if len(p) < 2 || p[0] != '"' || p[len(p)-1] != '"' {
		return p
	}
	p = p[1 : len(p)-1]
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] != '\\' || i+1 >= len(p) {
			b.WriteByte(p[i])
			continue
		}
		i++
		switch p[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '"', '\\':
			b.WriteByte(p[i])
		default:
			if i+2 < len(p) && p[i] >= '0' && p[i] <= '3' && p[i+1] >= '0' && p[i+1] <= '7' && p[i+2] >= '0' && p[i+2] <= '7' {
				v := (p[i]-'0')*64 + (p[i+1]-'0')*8 + (p[i+2] - '0')
				b.WriteByte(v)
				i += 2
			} else {
				b.WriteByte(p[i])
			}
		}
	}
	return b.String()
}

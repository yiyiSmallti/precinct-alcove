package gitops

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Change is a repository-relative path. Index and Work are Git porcelain v2
// codes ('.' means unchanged). OldPath is the source of a staged rename.
type Change struct {
	Path, OldPath                             string
	Index, Work                               byte
	Conflict, Submodule, CommitChanged, Dirty bool
	indexOID, headMode, headOID               string
	size, mtime                               int64
}

// Stageable excludes inner submodule edits and unresolved conflicts from bulk add.
func (c Change) Stageable() bool {
	return c.Work != '.' && !c.Conflict && (!c.Submodule || c.CommitChanged || c.Work == 'D')
}

// Stash identifies one reflog entry by both its selector and its object.
type Stash struct{ Ref, OID, Subject string }

// Snapshot lists only changes under Scope (repository-relative, "." at
// the root). References, operations and stash entries are repository-wide.
// Branch is empty for detached HEAD, Head for an unborn branch.
// RemoteBranches uses remote/name. PushRemote respects branch.pushRemote and
// remote.pushDefault. Operation names a paused Git operation, if any.
type Snapshot struct {
	Scope                                               string
	linked, pullRebase                                  bool
	Root, Branch, Head, Upstream, PushRemote, Operation string
	Ahead, Behind                                       int
	Changes                                             []Change
	Branches, RemoteBranches, Remotes                   []string
	Stashes                                             []Stash
	common, gitDir, merge, remote, hooks                string
	files                                               map[string]os.FileInfo
	tips                                                map[string]string
	configID                                            [32]byte
	operationID                                         int64
	// Config are options for git before every command Execute runs, such as
	// the project's own commit author.
	Config []string
}

func (s *Snapshot) git(ctx context.Context, args ...string) (string, error) {
	return s.run(ctx, "", args...)
}

// Load reads a trusted host workspace without fetching. Use LoadWorktree
// for task checkouts so Git never discovers executor-controlled metadata.
func Load(ctx context.Context, dir string) (*Snapshot, error) {
	s, err := discover(ctx, dir)
	if err != nil {
		return nil, err
	}
	return s.read(ctx)
}

func (s *Snapshot) read(ctx context.Context) (*Snapshot, error) {
	s.tips = map[string]string{}
	s.files = map[string]os.FileInfo{}
	ignore := "none"
	if s.linked {
		// Nested repositories in the executor's writable tree have no
		// host-trusted config. Do not start Git inside them from status.
		ignore = "dirty"
	}
	raw, err := s.git(ctx, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--ignore-submodules="+ignore, "--find-renames", "--", s.Scope)
	if err != nil {
		return nil, err
	}
	if err = s.parse(raw); err != nil {
		return nil, err
	}
	for _, op := range []struct{ path, name string }{
		{"rebase-apply/applying", "am"}, {"rebase-merge", "rebase"}, {"rebase-apply", "rebase"}, {"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"}, {"sequencer", "sequencer"},
	} {
		if info, err := os.Stat(filepath.Join(s.gitDir, op.path)); err == nil {
			s.operationID = info.ModTime().UnixNano()
			s.Operation = op.name
			break
		}
	}
	raw, err = s.git(ctx, "for-each-ref", "--format=%(refname)%09%(objectname)%09%(symref)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(raw, "\n") {
		p := strings.Split(line, "\t")
		if len(p) != 3 || p[2] != "" {
			continue
		}
		s.tips[p[0]] = p[1]
		if name, ok := strings.CutPrefix(p[0], "refs/heads/"); ok {
			s.Branches = append(s.Branches, name)
		} else if name, ok := strings.CutPrefix(p[0], "refs/remotes/"); ok {
			s.RemoteBranches = append(s.RemoteBranches, name)
		}
	}
	raw, err = s.git(ctx, "remote")
	if err != nil {
		return nil, err
	}
	if raw != "" {
		s.Remotes = strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	}
	if len(s.Remotes) > 0 {
		raw, err = s.git(ctx, "config", "--null", "--get-regexp", "^(pull\\.rebase|color\\.ui|remote\\..*\\.(url|pushurl|mirror)|url\\..*|remote\\.pushdefault|branch\\..*\\.(pushremote|remote|merge|rebase))$")
		if err != nil {
			return nil, err
		}
		s.configID = sha256.Sum256([]byte(raw))
		values := map[string]string{}
		for item := range strings.SplitSeq(raw, "\x00") {
			k, v, explicit := strings.Cut(item, "\n")
			if !explicit && strings.HasSuffix(k, ".rebase") {
				v = "true"
			}
			values[k] = v
		}
		prefix := "branch." + s.Branch + "."
		s.pullRebase = pullUsesRebase(values, prefix)
		s.merge = values[prefix+"merge"]
		s.remote = values[prefix+"remote"]
		for _, r := range []string{values[prefix+"pushremote"], values["remote.pushdefault"], s.remote, "origin", s.Remotes[0]} {
			if r != "" && r != "." && (r != "origin" || slices.Contains(s.Remotes, r)) {
				s.PushRemote = r
				break
			}
		}
	}
	raw, err = s.git(ctx, "stash", "list", "-z", "--format=%gd%x00%H%x00%gs")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(raw, "\x00")
	for len(fields) >= 3 {
		s.Stashes = append(s.Stashes, Stash{fields[0], fields[1], fields[2]})
		fields = fields[3:]
	}
	return s, nil
}

func (s *Snapshot) parse(raw string) error {
	records := strings.Split(raw, "\x00")
	bad := errors.New("Git 文件状态格式异常")
	for i := 0; i < len(records); i++ {
		r := records[i]
		if r == "" {
			continue
		}
		if r[0] == '#' {
			if len(r) < 2 {
				return bad
			}
			k, v, _ := strings.Cut(r[2:], " ")
			switch k {
			case "branch.oid":
				if v != "(initial)" {
					s.Head = v
				}
			case "branch.head":
				if v != "(detached)" {
					s.Branch = v
				}
			case "branch.upstream":
				s.Upstream = v
			case "branch.ab":
				fmt.Sscanf(v, "+%d -%d", &s.Ahead, &s.Behind)
			}
			continue
		}
		var c Change
		switch r[0] {
		case '?':
			if len(r) < 3 {
				return bad
			}
			c.Index, c.Work, c.Path = '.', '?', r[2:]
		case '1', '2', 'u':
			count := 9
			if r[0] == '2' {
				count = 10
			}
			if r[0] == 'u' {
				count = 11
				c.Conflict = true
			}
			p := strings.SplitN(r, " ", count)
			if len(p) != count || len(p[1]) != 2 || len(p[2]) != 4 {
				return bad
			}
			c.Index, c.Work, c.Path, c.indexOID = p[1][0], p[1][1], p[count-1], p[7]
			if r[0] != 'u' {
				c.headMode, c.headOID = p[3], p[6]
			}
			if p[2][0] == 'S' {
				c.Submodule = true
				c.CommitChanged = p[2][1] == 'C'
				c.Dirty = p[2][2:] != ".."
			}
			if r[0] == '2' {
				i++
				if i >= len(records) || !validPath(records[i]) {
					return bad
				}
				if c.Index == 'R' {
					c.OldPath = records[i]
				}
			}
		default:
			return bad
		}
		// A nested untracked repository ends in slash. Never delete it recursively.
		if strings.HasSuffix(c.Path, "/") {
			c.Submodule = true
			c.Path = strings.TrimSuffix(c.Path, "/")
		}
		if !validPath(c.Path) || !s.includes(c.Path) || c.OldPath != "" && !s.includes(c.OldPath) {
			return bad
		}
		if info, err := os.Lstat(filepath.Join(s.Root, filepath.FromSlash(c.Path))); err == nil {
			s.files[c.Path] = info
			// Windows reads file identity lazily by path. Pin it now so a
			// later replacement cannot pass as the reviewed file.
			os.SameFile(info, info)
			c.size, c.mtime = info.Size(), info.ModTime().UnixNano()
		}
		s.Changes = append(s.Changes, c)
	}
	return nil
}

func validPath(name string) bool {
	p, err := filepath.Localize(name)
	return err == nil && p != "." && filepath.IsLocal(p)
}

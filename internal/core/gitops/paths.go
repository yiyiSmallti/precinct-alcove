package gitops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (s *Snapshot) byPath() map[string]Change {
	m := make(map[string]Change, len(s.Changes))
	for _, c := range s.Changes {
		if prev, ok := m[c.Path]; ok {
			// A staged deletion can coexist with an untracked replacement.
			if c.Work == '?' {
				prev.Work = '?'
				c = prev
			} else {
				c.Work = '?'
			}
		}
		m[c.Path] = c
	}
	return m
}

func (s *Snapshot) paths(ctx context.Context, names []string, args ...string) error {
	if len(names) == 0 {
		return nil
	}
	_, err := run(ctx, s.Root, strings.Join(names, "\x00")+"\x00", append(args, "--pathspec-from-file=-", "--pathspec-file-nul")...)
	return err
}

func (s *Snapshot) change(ctx context.Context, live *Snapshot, q Request) error {
	if len(q.Paths) == 0 {
		return errors.New("未选择文件")
	}
	before, after := s.byPath(), live.byPath()
	var add, reset, restore, remove, checkout []string
	for _, path := range q.Paths {
		c, ok := after[path]
		if !ok || c != before[path] {
			return errChanged
		}
		pair := []string{path}
		if c.OldPath != "" {
			pair = append(pair, c.OldPath)
		}
		switch q.Action {
		case Stage:
			if !c.Stageable() && !(c.Conflict && len(q.Paths) == 1) {
				return errChanged
			}
			add = append(add, path)
		case Unstage:
			if c.Index == '.' || c.Conflict {
				return errChanged
			}
			reset = append(reset, pair...)
		case Discard, DiscardStaged:
			if c.Conflict || c.Submodule {
				return errors.New("请单独处理冲突或子模块")
			}
			if q.Action == DiscardStaged {
				if c.Index == '.' {
					return errChanged
				}
				// Never overwrite a later edit, including ignored replacements at
				// staged deletions and the source side of renames.
				keep := c.Work != '.'
				for _, name := range pair {
					if name != path || c.Index == 'D' {
						if _, err := os.Lstat(filepath.Join(s.Root, filepath.FromSlash(name))); !os.IsNotExist(err) {
							keep = true
						}
					}
				}
				if keep || s.Head == "" {
					reset = append(reset, pair...)
					if !keep {
						remove = append(remove, path)
					}
				} else {
					checkout = append(checkout, pair...)
				}
			} else {
				switch c.Work {
				case '.':
					return errChanged
				case '?':
					remove = append(remove, path)
				case 'A':
					reset = append(reset, path)
					remove = append(remove, path)
				default:
					restore = append(restore, path)
				}
			}
		}
	}
	if len(add) > 0 {
		return s.paths(ctx, add, "add")
	}
	for _, group := range [][]string{restore, checkout, remove} {
		for _, name := range group {
			if err := s.checkFile(name); err != nil {
				return err
			}
		}
	}
	if err := s.paths(ctx, reset, "reset", "--quiet"); err != nil {
		return err
	}
	if err := s.paths(ctx, checkout, "restore", "--source=HEAD", "--staged", "--worktree"); err != nil {
		return err
	}
	if err := s.paths(ctx, restore, "restore", "--worktree"); err != nil {
		return err
	}
	if len(remove) == 0 {
		return nil
	}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range remove {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.checkFile(name); err != nil {
			return err
		}
		if err := root.Remove(filepath.FromSlash(name)); err != nil {
			return err
		}
	}
	return nil
}

// Refuse to follow a replaced parent or let restore recursively remove a
// directory which now occupies a previously tracked file's path.
func (s *Snapshot) checkFile(name string) error {
	dir := s.Root
	parts := strings.Split(name, "/")
	for i, part := range parts {
		dir = filepath.Join(dir, part)
		st, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if (i < len(parts)-1) != st.IsDir() {
			return fmt.Errorf("路径已被替换，未丢弃 %s", name)
		}
	}
	return nil
}

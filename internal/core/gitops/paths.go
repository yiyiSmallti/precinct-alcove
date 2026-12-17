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
	_, err := s.run(ctx, strings.Join(names, "\x00")+"\x00", append(args, "--pathspec-from-file=-", "--pathspec-file-nul")...)
	return err
}

func (s *Snapshot) change(ctx context.Context, live *Snapshot, q Request) error {
	if len(q.Paths) == 0 {
		return errors.New("未选择文件")
	}
	before, after := s.byPath(), live.byPath()
	var add, deleted, restore, remove []string
	var reset []Change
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
			if c.Work == 'D' {
				deleted = append(deleted, path)
			} else {
				add = append(add, path)
			}
		case Unstage:
			if c.Index == '.' || c.Conflict {
				return errChanged
			}
			reset = append(reset, c)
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
				reset = append(reset, c)
				if !keep {
					if c.inHead() {
						restore = append(restore, path)
					} else {
						remove = append(remove, path)
					}
					if c.OldPath != "" {
						restore = append(restore, c.OldPath)
					}
				}
			} else {
				switch c.Work {
				case '.':
					return errChanged
				case '?':
					remove = append(remove, path)
				case 'A':
					reset = append(reset, c)
					remove = append(remove, path)
				default:
					restore = append(restore, path)
				}
			}
		}
	}
	if q.Action == Stage {
		// Unlike a literal pathspec, update-index stdin names exact entries.
		// Remove old entries first for file/directory transitions. Never use
		// --replace: an unselected conflicting entry must fail the write.
		if err := live.checkNesting(q.Paths, func(c Change) bool { return c.Work == 'D' }); err != nil {
			return err
		}
		input := strings.Join(append(deleted, add...), "\x00") + "\x00"
		_, err := s.run(ctx, input, "update-index", "--add", "--remove", "-z", "--stdin")
		return err
	}
	for _, group := range [][]string{restore, remove} {
		for _, name := range group {
			if err := s.checkFile(name); err != nil {
				return err
			}
		}
	}
	if err := live.unstage(ctx, reset); err != nil {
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
		if err := s.removeReviewed(root, name); err != nil {
			return err
		}
	}
	return nil
}

// inHead is false for new files and for the new name of a rename, whose
// reported HEAD entry belongs to OldPath.
func (c Change) inHead() bool {
	return c.Index != 'R' && c.Index != 'C' && strings.Trim(c.headMode, "0") != ""
}

// unstage puts exactly these index entries back to HEAD. A pathspec, even a
// literal one, would also reset everything below a same-named directory.
func (s *Snapshot) unstage(ctx context.Context, list []Change) error {
	if len(list) == 0 {
		return nil
	}
	var names []string
	var gone, back strings.Builder
	put := func(c Change, path string) {
		names = append(names, path)
		fmt.Fprintf(&back, "%s %s\t%s\x00", c.headMode, c.headOID, path)
	}
	for _, c := range list {
		if c.inHead() {
			put(c, c.Path)
			continue
		}
		fmt.Fprintf(&gone, "0 %s\t%s\x00", strings.Repeat("0", len(c.headOID)), c.Path)
		names = append(names, c.Path)
		if c.OldPath != "" {
			put(c, c.OldPath)
		}
	}
	if err := s.checkNesting(names, func(c Change) bool { return c.Index != '.' && c.Index != 'D' }); err != nil {
		return err
	}
	_, err := s.run(ctx, gone.String()+back.String(), "update-index", "-z", "--index-info")
	return err
}

// The index cannot hold both a file and entries below it. Name the
// unselected change in the way instead of replacing it silently.
func (s *Snapshot) checkNesting(names []string, holds func(Change) bool) error {
	selected, held := map[string]bool{}, map[string]bool{}
	for _, name := range names {
		selected[name] = true
	}
	for _, c := range s.Changes {
		if !selected[c.Path] && holds(c) {
			held[c.Path] = true
		}
	}
	check := func(paths, in map[string]bool) error {
		for name := range paths {
			for i, r := range name {
				if r == '/' && in[name[:i]] {
					return fmt.Errorf("%s 和 %s 占用同一路径，请一并选择", name[:i], name)
				}
			}
		}
		return nil
	}
	if err := check(held, selected); err != nil {
		return err
	}
	return check(selected, held)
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

package worktree

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// CommitError is a failure before the workspace merge has begun. Its
// remediation belongs in the source worktree, not the destination.
type CommitError struct{ Err error }

func (e *CommitError) Error() string { return e.Err.Error() }
func (e *CommitError) Unwrap() error { return e.Err }

// ConflictError lets both merge entry points open the review on the
// destination checkout. The source worktree is not where Git stopped.
type ConflictError struct{ Files []string }

func (e *ConflictError) Error() string { return "合并冲突：" + strings.Join(e.Files, "、") }

type ConflictEntry struct {
	Path         string
	Mine, Theirs bool
	Submodule    bool
}

type ConflictState struct {
	Root, Operation, Branch string
	Files                   []ConflictEntry
	repo, admin, common     string
	run                     string
	index                   [32]byte
	// Config are options for git when the operation goes on.
	Config []string
}

func (s *ConflictState) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := reviewCommand(ctx, args)
	cmd.Dir = s.Root
	cmd.Env = append(os.Environ(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0")
	if s.common != "" {
		cmd.Env = append(cmd.Env, "GIT_DIR="+s.admin, "GIT_COMMON_DIR="+s.common, "GIT_WORK_TREE="+s.Root)
	}
	return cmd
}

func (s *ConflictState) read(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := s.command(ctx, args...).Output()
	if ctx.Err() != nil {
		return "", errors.New("读取 Git 状态超时")
	}
	if e, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("git %s：%s", args[0], strings.TrimSpace(string(e.Stderr)))
	}
	return string(b), err
}

// ReviewRoot also accepts an unborn HEAD. Available still requires a commit
// because creating a linked checkout needs a base.
func ReviewRoot(dir string) (string, error) {
	out, err := (&ConflictState{Root: dir}).read("rev-parse", "--show-toplevel")
	if err != nil {
		return "", errors.New("无法读取 Git 仓库目录")
	}
	return filepath.Clean(strings.TrimRight(out, "\r\n")), nil
}

// InspectConflicts always uses this checkout's private git directory, even
// for a workspace which is itself a linked worktree or a subdirectory.
func InspectConflicts(dir string, wt *Info) (*ConflictState, error) {
	root, err := ReviewRoot(dir)
	if err != nil {
		return nil, err
	}
	s := &ConflictState{repo: root, Root: root}
	if wt != nil {
		common, err := CommonDir(root)
		if err != nil {
			return nil, err
		}
		common, name, err := trustedAdmin(wt.Path, common)
		if err != nil {
			return nil, err
		}
		s.Root, s.common, s.admin = canonical(wt.Path), common, filepath.Join(common, "worktrees", name)
	} else {
		admin, err := s.read("rev-parse", "--absolute-git-dir")
		if err != nil {
			return nil, err
		}
		s.admin = filepath.Clean(strings.TrimSpace(admin))
	}
	head, err := s.read("rev-parse", "HEAD", "--abbrev-ref", "HEAD")
	if err == nil {
		_, s.Branch, _ = strings.Cut(strings.TrimSpace(head), "\n")
	} else {
		ref, e := s.read("symbolic-ref", "--short", "HEAD")
		if e != nil {
			return nil, err
		}
		s.Branch = strings.TrimSpace(ref)
		head = "unborn:" + s.Branch
	}
	s.run = s.admin + "\x00" + head
	for _, m := range []struct{ path, op string }{
		{"rebase-merge", "rebase"}, {"rebase-apply", "rebase"}, {"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry-pick"},
	} {
		p := filepath.Join(s.admin, m.path)
		st, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if m.path == "rebase-apply" {
			if _, e := os.Stat(filepath.Join(p, "applying")); !os.IsNotExist(e) {
				break
			}
		}
		s.Operation = m.op
		s.run += fmt.Sprintf("%s:%d", m.path, st.ModTime().UnixNano())
		if st.IsDir() {
			p = filepath.Join(p, "orig-head")
		}
		if marker, e := os.Lstat(p); e == nil && marker.Mode().IsRegular() && marker.Size() <= 4096 {
			if b, e := os.ReadFile(p); e == nil {
				s.run += string(b)
			}
		}
		break
	}
	raw, err := s.read("ls-files", "--unmerged", "-z")
	if err != nil {
		return nil, err
	}
	s.index = sha256.Sum256([]byte(raw))
	if s.Operation != "" {
		staged, err := s.read("diff", "--cached", "--no-ext-diff", "--raw", "--no-abbrev", "-z", "--")
		if err != nil {
			return nil, err
		}
		s.index = sha256.Sum256([]byte(raw + staged))
	}
	for rec := range strings.SplitSeq(raw, "\x00") {
		if rec == "" {
			continue
		}
		meta, path, ok := strings.Cut(rec, "\t")
		if !ok || !filepath.IsLocal(filepath.FromSlash(path)) || !utf8.ValidString(path) {
			return nil, errors.New("冲突文件路径无效，请在 Git 中处理")
		}
		if len(s.Files) == 0 || s.Files[len(s.Files)-1].Path != path {
			s.Files = append(s.Files, ConflictEntry{Path: path})
		}
		f := &s.Files[len(s.Files)-1]
		f.Mine = f.Mine || strings.HasSuffix(meta, " 2")
		f.Theirs = f.Theirs || strings.HasSuffix(meta, " 3")
		f.Submodule = f.Submodule || strings.HasPrefix(meta, "160000 ")
	}
	return s, nil
}

func (s *ConflictState) check() error {
	var wt *Info
	if s.common != "" {
		wt = &Info{Path: s.Root}
	}
	now, err := InspectConflicts(s.repo, wt)
	if err != nil {
		return err
	}
	if now.run != s.run || now.index != s.index || now.Operation != s.Operation {
		return errors.New("Git 操作或冲突列表已经变化，请刷新")
	}
	return nil
}

func (s *ConflictState) Finish(abort bool) error {
	return s.FinishContext(context.Background(), abort)
}

func (s *ConflictState) FinishContext(parent context.Context, abort bool) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	unlock, err := beginReviewWrite(s.repo)
	if err != nil {
		return err
	}
	defer unlock()
	switch s.Operation {
	case "merge", "rebase", "cherry-pick":
	default:
		return errors.New("没有可继续或中止的 Git 操作")
	}
	if err := s.check(); err != nil {
		return err
	}
	action := "--continue"
	if abort {
		action = "--abort"
	} else if len(s.Files) > 0 {
		return errors.New("请先解决并暂存全部冲突")
	}
	args := slices.Concat(commitEnvArgs(s.repo), s.Config, []string{s.Operation, action})
	if s.Operation == "rebase" {
		if abort {
			err = s.checkAbort()
		} else {
			err = s.checkRebaseTodo()
		}
		if err != nil {
			return err
		}
	}
	_, err = reviewRun(ctx, s.command(ctx, args...), args)
	return err
}

// ConflictFile is a snapshot used to detect edits by a terminal or agent.
type ConflictFile struct {
	ConflictEntry
	Text, Reason   string
	markerSize     int
	mode           os.FileMode
	size, modified int64
}

func (f ConflictFile) Special() bool {
	return f.Submodule || f.mode != 0 && !f.mode.IsRegular()
}

func (s *ConflictState) Load(path string) (ConflictFile, error) {
	var file ConflictFile
	for _, e := range s.Files {
		if e.Path == path {
			file.ConflictEntry = e
			break
		}
	}
	if file.Path == "" {
		return file, errors.New("文件不在冲突列表中")
	}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return file, err
	}
	defer root.Close()
	name := filepath.FromSlash(path)
	st, err := root.Lstat(name)
	if os.IsNotExist(err) {
		file.Reason = "文件已移除"
		return file, nil
	}
	if err != nil {
		return file, err
	}
	file.mode, file.size, file.modified = st.Mode(), st.Size(), st.ModTime().UnixNano()
	switch {
	case !st.Mode().IsRegular() || file.Submodule:
		file.Reason = "特殊文件，请在 Git 中处理"
	case st.Size() > MaxTotalBytes:
		file.Reason = "文件过大，请在外部编辑后暂存"
	default:
		b, err := root.ReadFile(name)
		if err != nil {
			return file, err
		}
		if !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
			file.Reason = "二进制或非 UTF-8 文件"
		} else {
			attr, err := s.read("check-attr", "-z", "conflict-marker-size", "--", path)
			if err != nil {
				return file, err
			}
			fields := strings.Split(attr, "\x00")
			if len(fields) != 4 || fields[0] != path {
				return file, errors.New("无法读取冲突标记长度")
			}
			file.markerSize, _ = strconv.Atoi(fields[2])
			file.Text = string(b)
		}
	}
	return file, nil
}

// Resolve saves text and stages exactly one path, or checks out the
// explicitly selected side for a binary or modify/delete conflict.
func (s *ConflictState) Resolve(f ConflictFile, text, side string) error {
	return s.ResolveContext(context.Background(), f, text, side)
}

func (s *ConflictState) ResolveContext(parent context.Context, f ConflictFile, text, side string) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	unlock, err := beginReviewWrite(s.repo)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.check(); err != nil {
		return err
	}
	now, err := s.Load(f.Path)
	if err != nil {
		return err
	}
	if now != f {
		return errors.New("文件已在外部修改，请刷新后重试")
	}
	if f.Special() {
		return errors.New("请用 Git 处理特殊文件")
	}
	run := func(args ...string) error {
		args = append([]string{"--literal-pathspecs"}, args...)
		_, err := reviewRun(ctx, s.command(ctx, args...), args)
		return err
	}
	switch side {
	case "ours", "theirs":
		if side == "ours" && !f.Mine || side == "theirs" && !f.Theirs {
			return run("rm", "--", f.Path)
		}
		if err := run("checkout", "--"+side, "--", f.Path); err != nil {
			return err
		}
	case "":
		if f.Reason != "" {
			return errors.New(f.Reason)
		}
		if _, markers := f.Blocks(text); markers {
			return errors.New("请先删除所有冲突标记")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.Text != text {
			if err := s.replace(f, text); err != nil {
				return err
			}
		}
	default:
		return errors.New("未知的冲突处理方式")
	}
	return run("add", "--", f.Path)
}

func (s *ConflictState) replace(f ConflictFile, text string) error {
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.FromSlash(f.Path)
	tmp := filepath.Join(filepath.Dir(name), ".alcove-"+rand.Text())
	out, err := root.OpenFile(tmp, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	if _, err = out.WriteString(text); err == nil {
		err = out.Chmod(f.mode.Perm())
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

// Never let the automatic add -A/commit in Merge silently accept an
// unresolved operation in the task worktree.
func checkMergeSource(repoRoot string, info *Info) error {
	state, err := InspectConflicts(repoRoot, info)
	if err != nil {
		return err
	}
	if state.Operation != "" || len(state.Files) > 0 {
		return errors.New("独立副本有未完成的 Git 操作，请先在「Git 冲突与 AI 动作」中处理")
	}
	return nil
}

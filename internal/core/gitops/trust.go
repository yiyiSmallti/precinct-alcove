package gitops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// pinHooks keeps a repository-relative core.hooksPath (such as .husky) on
// the user's own copy. Git would otherwise resolve it inside the task, whose
// executor can edit those scripts.
func (s *Snapshot) pinHooks(ctx context.Context, host *Snapshot) error {
	raw, err := host.git(ctx, "config", "--null", "--type=path", "--default", "", "--get", "core.hooksPath")
	if err != nil {
		return err
	}
	if dir := strings.TrimSuffix(raw, "\x00"); dir != "" {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(host.Root, dir)
		}
		s.hooks = dir
	}
	return nil
}

// childConfig returns environment overrides for commands that compare the
// worktree internally. submodule.<name>.ignore in .gitmodules outranks
// diff.ignoreSubmodules and would start Git inside an executor-controlled
// child, so override every name that any revision involved may define.
func (s *Snapshot) childConfig(ctx context.Context, args []string) ([]string, error) {
	switch args[0] {
	case "stash", "rebase", "pull":
	default:
		return nil, nil
	}
	names := map[string]bool{}
	collect := func(text string) error {
		raw, err := s.run(ctx, text, "config", "--file", "-", "--null", "--name-only", "--list")
		if err != nil {
			return err
		}
		for name := range strings.SplitSeq(raw, "\x00") {
			if strings.HasPrefix(name, "submodule.") && strings.HasSuffix(name, ".ignore") {
				names[name] = true
			}
		}
		return nil
	}
	// Git itself stops on a malformed file, or skips it while unmerged.
	if b, err := os.ReadFile(filepath.Join(s.Root, ".gitmodules")); err == nil {
		_ = collect(string(b))
	}
	revisions := []string{"", "HEAD", "ORIG_HEAD", "@{upstream}"}
	for _, arg := range args[1:] {
		if strings.HasPrefix(arg, "refs/") {
			revisions = append(revisions, arg)
		}
	}
	for _, rev := range revisions {
		text, err := s.git(ctx, "cat-file", "blob", rev+":.gitmodules")
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		// Git accepts the valid beginning of a malformed blob.
		if err := collect(text); err != nil {
			return nil, errors.New("无法解析 .gitmodules，请在终端处理")
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	n, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	var env []string
	for name := range names {
		i := strconv.Itoa(n)
		env = append(env, "GIT_CONFIG_KEY_"+i+"="+name, "GIT_CONFIG_VALUE_"+i+"=dirty")
		n++
	}
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(n)), nil
}

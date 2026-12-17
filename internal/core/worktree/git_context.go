package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// snippet limits both memory and prompt size. Do not execute repository
// diff helpers or text conversions while collecting context.
func (s *ConflictState) snippet(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := s.command(ctx, args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	const limit = 32 << 10
	data, err := io.ReadAll(io.LimitReader(out, limit+1))
	if err != nil || len(data) > limit {
		_ = cmd.Process.Kill()
	}
	wait := cmd.Wait()
	if err != nil {
		return "", err
	}
	if len(data) > limit {
		return gitSnippetText(data[:limit], true), nil
	}
	if wait != nil {
		return "", fmt.Errorf("读取 git %s 失败：%w", args[0], wait)
	}
	return gitSnippetText(data, false), nil
}

func (s *ConflictState) ActionContext(action, base string) (map[string]string, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	v := map[string]string{"branch": s.Branch, "baseBranch": base}
	var err error
	get := func(key string, args ...string) {
		if err == nil {
			v[key], err = s.snippet(args...)
		}
	}
	diff := func(key, rev, format string) {
		get(key, "diff", "--no-color", "--no-ext-diff", "--no-textconv", format, rev, "--")
	}
	switch action {
	case "commitMessage":
		diff("stagedFiles", "--cached", "--name-status")
		diff("stagedPatch", "--cached", "--patch")
		if err == nil && v["stagedFiles"] == "" {
			return nil, errors.New("没有已暂存的改动，请先在 Git 中暂存要提交的文件")
		}
	case "pullRequest":
		if base == "" {
			ref, _ := s.read("symbolic-ref", "--short", "refs/remotes/origin/HEAD")
			base = strings.TrimSpace(ref)
			if base == "" {
				base = "main"
			}
		}
		ref, e := s.read("rev-parse", "--verify", "--end-of-options", base+"^{commit}")
		if e != nil {
			return nil, errors.New("未找到目标分支，请填写本地可用的分支名或基线提交")
		}
		v["baseBranch"] = base
		hash := strings.TrimSpace(ref)
		get("commitSummary", "log", "--oneline", "-50", hash+"..HEAD", "--")
		diff("changedFiles", hash+"...HEAD", "--stat")
		diff("patch", hash+"...HEAD", "--patch")
		if err == nil && v["commitSummary"] == "" {
			return nil, errors.New("与目标分支相比没有新提交，请检查基线或先提交改动")
		}
	case "resolveConflicts":
		if len(s.Files) == 0 && s.Operation == "" {
			return nil, errors.New("没有待处理的冲突或暂停的 Git 操作")
		}
		var files strings.Builder
		for _, f := range s.Files {
			fmt.Fprintf(&files, "%q（当前侧存在 %t，引入侧存在 %t）\n", f.Path, f.Mine, f.Theirs)
		}
		v["conflicts"] = files.String()
		v["operation"] = s.Operation
	default:
		get("status", "--no-optional-locks", "status", "--short", "--branch")
	}
	return v, err
}

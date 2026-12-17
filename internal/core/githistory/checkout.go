package githistory

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Older Git says "already checked out at".
var heldBranchRe = regexp.MustCompile(`already (?:checked out|used by worktree) at '([^'\n]+)'`)

func checkoutGuard(ctx context.Context, dir string) error {
	if op := InProgressOperation(ctx, dir); op != "" {
		return fmt.Errorf("请先完成或中止正在进行的%s操作", operationLabelCN(op))
	}
	status, _, err := runGit(ctx, dir, []string{"status", "--porcelain=v1", "-z", "--ignore-submodules=none", "--untracked-files=normal"}, runOpts{})
	if err != nil {
		return errors.New("无法检查工作区状态，未切换分支")
	}
	if len(status) != 0 {
		return errors.New("工作区有未提交的改动，请先提交或储藏改动再检出")
	}
	if currentBranchName(ctx, dir) == "" {
		out, _, err := runGit(ctx, dir, []string{"rev-list", "-n1", "HEAD", "--not", "--branches", "--remotes", "--tags"}, runOpts{})
		if err != nil || len(out) != 0 {
			return errors.New("当前分离的提交没有分支或标签引用，请先为它创建分支")
		}
	}
	return nil
}

// Resolve the exact ref again after confirmation. A remote branch may
// already have a tracking branch under a different local name.
func branchTarget(ctx context.Context, dir string, ref Ref) (name string, create bool, err error) {
	stale := errors.New("分支已变化，请刷新历史后重新选择")
	if !IsValidRefName(ref.ID) {
		return "", false, stale
	}
	out, _, err := runGit(ctx, dir, []string{"for-each-ref", "--format=%(refname)%09%(upstream)%09%(symref)%09%(objectname)", "refs/heads/", ref.ID}, runOpts{})
	if err != nil {
		return "", false, err
	}
	found := false
	for _, line := range strings.Split(string(out), "\n") {
		row := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
		if len(row) != 4 || row[2] != "" {
			continue
		}
		if row[0] == ref.ID && (ref.Revision == "" || row[3] == ref.Revision) {
			found = true
		}
		if name == "" && strings.HasPrefix(row[0], "refs/heads/") && row[1] == ref.ID {
			name = strings.TrimPrefix(row[0], "refs/heads/")
		}
	}
	if !found {
		return "", false, stale
	}
	if local, ok := strings.CutPrefix(ref.ID, "refs/heads/"); ok {
		return local, false, nil
	}
	remote, ok := strings.CutPrefix(ref.ID, "refs/remotes/")
	if !ok {
		return "", false, errors.New("仅支持检出本地或远程分支")
	}
	if name != "" {
		return name, false, nil
	}
	remotes, _, err := runGit(ctx, dir, []string{"remote"}, runOpts{})
	if err != nil {
		return "", false, err
	}
	prefix := ""
	for _, r := range strings.Fields(string(remotes)) {
		if strings.HasPrefix(remote, r+"/") && len(r)+1 > len(prefix) {
			prefix = r + "/"
		}
	}
	if prefix == "" {
		return "", false, errors.New("未找到对应的远程仓库，请检查远程配置")
	}
	name = strings.TrimPrefix(remote, prefix)
	if err := ValidateBranchName(ctx, dir, name); err != nil {
		return "", false, err
	}
	return name, true, nil
}

// CheckoutCommit detaches HEAD at commitID.
func CheckoutCommit(ctx context.Context, dir, commitID string) (ActionResult, error) {
	if !IsFullOID(commitID) {
		return ActionResult{Outcome: OutcomeRefused, Message: "需要完整的提交哈希"}, nil
	}
	return checkout(ctx, dir, "", strings.ToLower(commitID), []string{"--detach", commitID + "^{commit}"}), nil
}

// CheckoutBranch checks out a local branch or the local tracker of a remote branch.
func CheckoutBranch(ctx context.Context, dir string, ref Ref) (ActionResult, error) {
	name, create, err := branchTarget(ctx, dir, ref)
	if err != nil {
		return ActionResult{Outcome: OutcomeRefused, Message: err.Error()}, nil
	}
	if !IsValidNewBranchName(name) {
		return ActionResult{Outcome: OutcomeRefused, Message: "无效的分支名"}, nil
	}
	args := []string{"--no-guess", name}
	if create {
		args = []string{"--track", "-b", name, ref.ID}
	}
	return checkout(ctx, dir, name, "", args), nil
}

func checkout(ctx context.Context, dir, branch, oid string, args []string) ActionResult {
	if err := checkoutGuard(ctx, dir); err != nil {
		return ActionResult{Outcome: OutcomeRefused, Message: err.Error()}
	}
	args = append([]string{"checkout", "--no-overwrite-ignore"}, args...)
	_, stderr, err := runGit(ctx, dir, append(args, "--"), writeOpts)
	if m := heldBranchRe.FindSubmatch(stderr); err != nil && m != nil {
		return ActionResult{Outcome: OutcomeRefused, Message: fmt.Sprintf("这个分支已在另一个文件夹中检出：%s", m[1])}
	}
	head, br := readHeadOID(ctx, dir), currentBranchName(ctx, dir)
	if head == "" || br != branch || (oid != "" && head != oid) {
		return ActionResult{Outcome: OutcomeRefused, Message: firstFailureLine(string(stderr), "检出失败，请刷新后检查工作区状态")}
	}
	res := ActionResult{Outcome: OutcomeLanded, CommitID: head, Branch: br}
	if err != nil {
		res.Outcome = OutcomeLandedWithWarning
		res.Message = fmt.Sprintf("已检出 %s，但 Git 报告了问题：%s", ShortHash(head), firstFailureLine(string(stderr), "请检查工作区状态"))
	} else if br == "" {
		res.Message = fmt.Sprintf("已检出提交 %s（分离头指针）", ShortHash(head))
	} else {
		res.Message = fmt.Sprintf("已切换到分支 %s（%s）", br, ShortHash(head))
	}
	return res
}

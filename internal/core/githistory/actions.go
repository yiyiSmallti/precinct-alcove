package githistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	nothingToCommitRe = regexp.MustCompile(`(?m)^(?:nothing (?:added )?to commit|no changes added to commit)\b`)
	dirtyTreeRe       = regexp.MustCompile(`(?i)would be overwritten|local changes.*would|commit your changes or stash`)
	unmergedStageRe   = regexp.MustCompile(`[0-7]{6} [0-9a-f]{40,64} [1-3]\t`)
)

func resolveGitDir(ctx context.Context, dir string) (string, error) {
	out, _, err := runGit(ctx, dir, []string{"rev-parse", "--git-dir"}, runOpts{})
	if err != nil {
		return "", err
	}
	gd := strings.TrimSpace(string(out))
	if gd == "" {
		return "", errors.New("无法定位 .git 目录")
	}
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	return filepath.Clean(gd), nil
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// InProgressOperation reports any ongoing merge, rebase, cherry-pick, revert, or am operation.
func InProgressOperation(ctx context.Context, dir string) string {
	gd, err := resolveGitDir(ctx, dir)
	if err != nil {
		return ""
	}
	switch {
	case pathExists(filepath.Join(gd, "CHERRY_PICK_HEAD")):
		return "cherry-pick"
	case pathExists(filepath.Join(gd, "REVERT_HEAD")):
		return "revert"
	case pathExists(filepath.Join(gd, "MERGE_HEAD")):
		return "merge"
	case pathExists(filepath.Join(gd, "rebase-merge")):
		return "rebase"
	case pathExists(filepath.Join(gd, "rebase-apply", "applying")):
		return "git am"
	case pathExists(filepath.Join(gd, "rebase-apply")):
		return "rebase"
	default:
		return ""
	}
}

func operationLabelCN(op string) string {
	switch op {
	case "merge":
		return "合并"
	case "rebase":
		return "变基"
	case "cherry-pick":
		return "cherry-pick"
	case "revert":
		return "revert"
	default:
		return op
	}
}

func hasUnmergedEntries(ctx context.Context, dir string) bool {
	out, _, err := runGit(ctx, dir, []string{"ls-files", "-u", "--", ":/"}, runOpts{})
	if err != nil {
		return false
	}
	return unmergedStageRe.Match(out)
}

func currentBranch(ctx context.Context, dir string) string {
	out, _, err := runGit(ctx, dir, []string{"branch", "--show-current"}, runOpts{})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func readHeadOID(ctx context.Context, dir string) string {
	out, _, err := runGit(ctx, dir, []string{"rev-parse", "--verify", "--quiet", "HEAD"}, runOpts{})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// IsValidNewBranchName checks basic branch naming rules before calling git.
func IsValidNewBranchName(name string) bool {
	if name == "" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") ||
		strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") ||
		name == "@" || name == "HEAD" {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "//") || strings.Contains(name, "@{") {
		return false
	}
	for _, r := range name {
		if r <= 32 || r == 127 || strings.ContainsRune("~^:?*[\\", r) {
			return false
		}
	}
	return true
}

// ValidateBranchName verifies that name is a valid new branch name in dir and does not already exist.
func ValidateBranchName(ctx context.Context, dir, name string) error {
	if !IsValidNewBranchName(name) {
		return errors.New("分支名不合法，请换一个名称")
	}
	if _, _, err := runGit(ctx, dir, []string{"check-ref-format", "--branch", name}, runOpts{}); err != nil {
		return errors.New("分支名不合法，请换一个名称")
	}
	if _, _, err := runGit(ctx, dir, []string{"show-ref", "--verify", "--quiet", "refs/heads/" + name}, runOpts{}); err == nil {
		return fmt.Errorf("分支 %s 已存在", name)
	}
	return nil
}

// CheckoutCommit detaches HEAD at commitID.
func CheckoutCommit(ctx context.Context, dir, commitID string) (ActionResult, error) {
	if !IsFullOID(commitID) {
		return ActionResult{Outcome: OutcomeRefused, Message: "需要完整的提交哈希"}, nil
	}
	if op := InProgressOperation(ctx, dir); op != "" {
		return ActionResult{
			Outcome: OutcomeRefused,
			Message: fmt.Sprintf("当前有进行中的%s操作，请先完成或中止后再试", operationLabelCN(op)),
		}, nil
	}
	_, stderr, err := runGit(ctx, dir, []string{"checkout", "--detach", commitID + "^{commit}", "--"}, runOpts{})
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if dirtyTreeRe.MatchString(msg) {
			return ActionResult{
				Outcome: OutcomeRefused,
				Message: "工作区有未提交的改动，请先提交或暂存后再检出",
			}, nil
		}
		return ActionResult{
			Outcome: OutcomeRefused,
			Message: firstFailureLine(msg, "无法检出该提交"),
		}, nil
	}
	head := readHeadOID(ctx, dir)
	return ActionResult{
		Outcome:  OutcomeLanded,
		CommitID: head,
		Message:  fmt.Sprintf("已检出提交 %s（分离头指针）", ShortHash(head)),
	}, nil
}

// CheckoutBranch checks out a local or remote branch reference.
func CheckoutBranch(ctx context.Context, dir string, ref Ref) (ActionResult, error) {
	if op := InProgressOperation(ctx, dir); op != "" {
		return ActionResult{
			Outcome: OutcomeRefused,
			Message: fmt.Sprintf("当前有进行中的%s操作，请先完成或中止后再试", operationLabelCN(op)),
		}, nil
	}
	var args []string
	switch {
	case strings.HasPrefix(ref.ID, "refs/heads/"):
		name := strings.TrimPrefix(ref.ID, "refs/heads/")
		if !IsSafeRef(name) {
			return ActionResult{Outcome: OutcomeRefused, Message: "无效的分支名"}, nil
		}
		args = []string{"checkout", name, "--"}
	case strings.HasPrefix(ref.ID, "refs/remotes/"):
		remoteBranch := strings.TrimPrefix(ref.ID, "refs/remotes/")
		slash := strings.IndexByte(remoteBranch, '/')
		if slash <= 0 || slash+1 >= len(remoteBranch) {
			return ActionResult{Outcome: OutcomeRefused, Message: "无效的远程分支名"}, nil
		}
		localName := remoteBranch[slash+1:]
		if !IsSafeRef(localName) || !IsSafeRef(remoteBranch) {
			return ActionResult{Outcome: OutcomeRefused, Message: "无效的远程分支名"}, nil
		}
		if _, _, err := runGit(ctx, dir, []string{"show-ref", "--verify", "--quiet", "refs/heads/" + localName}, runOpts{}); err == nil {
			args = []string{"checkout", localName, "--"}
		} else {
			args = []string{"checkout", "--track", "-b", localName, remoteBranch, "--"}
		}
	default:
		return ActionResult{Outcome: OutcomeRefused, Message: "仅支持检出本地或远程分支"}, nil
	}
	_, stderr, err := runGit(ctx, dir, args, runOpts{})
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if dirtyTreeRe.MatchString(msg) {
			return ActionResult{
				Outcome: OutcomeRefused,
				Message: "工作区有未提交的改动，请先提交或暂存后再切换分支",
			}, nil
		}
		return ActionResult{
			Outcome: OutcomeRefused,
			Message: firstFailureLine(msg, "切换分支失败"),
		}, nil
	}
	head := readHeadOID(ctx, dir)
	br := currentBranch(ctx, dir)
	return ActionResult{
		Outcome:  OutcomeLanded,
		CommitID: head,
		Branch:   br,
		Message:  fmt.Sprintf("已切换到分支 %s（%s）", br, ShortHash(head)),
	}, nil
}

// CreateBranch creates a new local branch pointing at commitID without switching HEAD.
func CreateBranch(ctx context.Context, dir, name, commitID string) (ActionResult, error) {
	name = strings.TrimSpace(name)
	if err := ValidateBranchName(ctx, dir, name); err != nil {
		return ActionResult{Outcome: OutcomeRefused, Message: err.Error()}, nil
	}
	if !IsFullOID(commitID) {
		return ActionResult{Outcome: OutcomeRefused, Message: "需要完整的提交哈希"}, nil
	}
	_, stderr, err := runGit(ctx, dir, []string{"branch", "--no-track", "--", name, commitID + "^{commit}"}, runOpts{})
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if strings.Contains(msg, "already exists") {
			return ActionResult{Outcome: OutcomeRefused, Message: fmt.Sprintf("分支 %s 已存在", name)}, nil
		}
		return ActionResult{Outcome: OutcomeRefused, Message: firstFailureLine(msg, "创建分支失败")}, nil
	}
	oid := strings.ToLower(commitID)
	return ActionResult{
		Outcome:  OutcomeLanded,
		Branch:   name,
		CommitID: oid,
		Message:  fmt.Sprintf("已在 %s 创建分支 %s", ShortHash(oid), name),
	}, nil
}

// CherryPick applies commitID onto current HEAD.
func CherryPick(ctx context.Context, dir, commitID string) (ActionResult, error) {
	return applyCommit(ctx, dir, "cherry-pick", commitID)
}

// Revert creates a new commit reverting commitID on current HEAD.
func Revert(ctx context.Context, dir, commitID string) (ActionResult, error) {
	return applyCommit(ctx, dir, "revert", commitID)
}

func applyCommit(ctx context.Context, dir, op, commitID string) (ActionResult, error) {
	if !IsFullOID(commitID) {
		return ActionResult{Outcome: OutcomeRefused, Message: "需要完整的提交哈希"}, nil
	}
	if inProg := InProgressOperation(ctx, dir); inProg != "" {
		return ActionResult{
			Outcome: OutcomeRefused,
			Message: fmt.Sprintf("当前有进行中的%s操作，请先完成或中止后再试", operationLabelCN(inProg)),
		}, nil
	}
	parentOut, _, err := runGit(ctx, dir, []string{"show", "--no-show-signature", "--no-patch", "--format=%P", commitID, "--"}, runOpts{})
	if err != nil {
		return ActionResult{Outcome: OutcomeRefused, Message: "找不到指定提交"}, nil
	}
	if len(strings.Fields(strings.TrimSpace(string(parentOut)))) > 1 {
		return ActionResult{
			Outcome: OutcomeRefused,
			Message: fmt.Sprintf("暂不支持在此处 %s 合并提交", op),
		}, nil
	}

	before := readHeadOID(ctx, dir)
	stdout, stderr, runErr := runGit(ctx, dir, []string{op, "--no-edit", commitID}, runOpts{})
	after := readHeadOID(ctx, dir)
	br := currentBranch(ctx, dir)

	if after != "" && after != before {
		where := br
		if where == "" {
			where = "分离头指针"
		}
		if runErr != nil {
			return ActionResult{
				Outcome:  OutcomeLandedWithWarning,
				CommitID: after,
				Branch:   br,
				Message:  firstFailureLine(string(stderr), fmt.Sprintf("操作已在 %s 完成，但 Git 报告了警告", ShortHash(after))),
			}, nil
		}
		return ActionResult{
			Outcome:  OutcomeLanded,
			CommitID: after,
			Branch:   br,
			Message:  fmt.Sprintf("已到达 %s（%s）", ShortHash(after), where),
		}, nil
	}

	combined := string(stdout) + "\n" + string(stderr)
	if runErr != nil {
		if empty, ok := finishEmptySequencer(ctx, dir, op, combined); ok {
			return empty, nil
		}
	}
	if hasUnmergedEntries(ctx, dir) && InProgressOperation(ctx, dir) == op {
		return ActionResult{
			Outcome: OutcomeConflicted,
			Message: fmt.Sprintf("%s 发生冲突，解决冲突后可继续或中止操作", op),
		}, nil
	}
	if dirtyTreeRe.MatchString(string(stderr)) {
		return ActionResult{
			Outcome: OutcomeRefused,
			Message: "工作区有未提交的改动，请先提交或暂存后再试",
		}, nil
	}
	return ActionResult{
		Outcome: OutcomeRefused,
		Message: firstFailureLine(string(stderr), "Git 未创建新提交，请检查工作区状态后再试"),
	}, nil
}

func finishEmptySequencer(ctx context.Context, dir, op, failureText string) (ActionResult, bool) {
	inProg := InProgressOperation(ctx, dir)
	gd, gdErr := resolveGitDir(ctx, dir)
	emptyWithoutState := inProg == "" &&
		nothingToCommitRe.MatchString(failureText) &&
		(gdErr != nil || !pathExists(filepath.Join(gd, "sequencer")))
	if inProg != op && !emptyWithoutState {
		return ActionResult{}, false
	}
	if hasUnmergedEntries(ctx, dir) {
		return ActionResult{}, false
	}
	if _, _, err := runGit(ctx, dir, []string{"diff-index", "--cached", "--quiet", "--ignore-submodules=none", "HEAD", "--"}, runOpts{}); err != nil {
		return ActionResult{}, false
	}
	if !emptyWithoutState {
		_, _, _ = runGit(ctx, dir, []string{op, "--skip"}, runOpts{extraEnv: []string{"GIT_EDITOR=true"}})
	}
	msg := "该提交的改动已存在，无需重复 cherry-pick"
	if op == "revert" {
		msg = "没有可回退的改动，变更已被撤销"
	}
	return ActionResult{Outcome: OutcomeEmpty, Message: msg}, true
}

// AbortOperation aborts an in-progress cherry-pick or revert operation.
func AbortOperation(ctx context.Context, dir, op string) error {
	if op != "cherry-pick" && op != "revert" {
		return errors.New("仅支持中止 cherry-pick 或 revert")
	}
	if InProgressOperation(ctx, dir) != op {
		return fmt.Errorf("当前没有进行中的 %s 操作", op)
	}
	_, stderr, err := runGit(ctx, dir, []string{op, "--abort"}, runOpts{})
	if err != nil {
		return errors.New(firstFailureLine(string(stderr), "中止操作失败"))
	}
	return nil
}

// ContinueOperation continues a conflicted cherry-pick or revert after conflicts are resolved.
func ContinueOperation(ctx context.Context, dir, op string) (ActionResult, error) {
	if op != "cherry-pick" && op != "revert" {
		return ActionResult{Outcome: OutcomeRefused, Message: "仅支持继续 cherry-pick 或 revert"}, nil
	}
	if InProgressOperation(ctx, dir) != op {
		return ActionResult{Outcome: OutcomeRefused, Message: fmt.Sprintf("当前没有进行中的 %s 操作", op)}, nil
	}
	stdout, stderr, err := runGit(ctx, dir, []string{op, "--continue"}, runOpts{extraEnv: []string{"GIT_EDITOR=true"}})
	if err != nil {
		if empty, ok := finishEmptySequencer(ctx, dir, op, string(stdout)+"\n"+string(stderr)); ok {
			return empty, nil
		}
		return ActionResult{
			Outcome: OutcomeRefused,
			Message: firstFailureLine(string(stderr), "继续操作失败，请确认所有冲突已解决"),
		}, nil
	}
	head := readHeadOID(ctx, dir)
	br := currentBranch(ctx, dir)
	return ActionResult{
		Outcome:  OutcomeLanded,
		CommitID: head,
		Branch:   br,
		Message:  fmt.Sprintf("已继续完成 %s（%s）", op, ShortHash(head)),
	}, nil
}

func firstFailureLine(stderr, fallback string) string {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "hint:") {
			continue
		}
		return line
	}
	return fallback
}

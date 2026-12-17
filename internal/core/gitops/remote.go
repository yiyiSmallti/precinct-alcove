package gitops

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// PushTarget names the exact same-name destination the panel may update.
// Never push a feature branch to its differently named base branch.
func (s *Snapshot) PushTarget() string {
	if s.Branch == "" || s.Head == "" || !s.remoteOK(s.PushRemote) {
		return ""
	}
	if s.remote == s.PushRemote && s.merge != "" && s.merge != "refs/heads/"+s.Branch {
		return ""
	}
	return s.PushRemote + "/" + s.Branch
}

func (s *Snapshot) remoteOK(remote string) bool {
	return remote != "" && remote != "." && !strings.HasPrefix(remote, "-") && slices.Contains(s.Remotes, remote)
}

func (s *Snapshot) network(ctx context.Context, live *Snapshot, q Request) error {
	if q.Action == Fetch {
		return s.do(ctx, "fetch", "--all", "--prune")
	}
	if s.Branch == "" || s.Head == "" {
		return errors.New("请先切换到有提交的本地分支")
	}
	ref := "refs/heads/" + s.Branch
	switch q.Action {
	case Rebase:
		if !slices.Contains(live.RemoteBranches, q.Name) {
			return errChanged
		}
		// A remote name may itself contain slashes.
		remote := ""
		for _, r := range live.Remotes {
			if len(r) > len(remote) && strings.HasPrefix(q.Name, r+"/") && live.remoteOK(r) {
				remote = r
			}
		}
		if remote == "" {
			return errChanged
		}
		source := "refs/heads/" + strings.TrimPrefix(q.Name, remote+"/")
		dst := "refs/remotes/" + q.Name
		if err := s.do(ctx, "fetch", "--no-write-fetch-head", "--", remote, "+"+source+":"+dst); err != nil {
			return err
		}
		oid, err := s.git(ctx, "rev-parse", "--verify", dst+"^{commit}")
		if err != nil {
			return err
		}
		if err = s.do(ctx, "rebase", "--autostash", strings.TrimSpace(oid)); err != nil {
			return err
		}
		return s.checkConflicts(ctx)
	case Publish:
		if !live.remoteOK(q.Name) {
			return errors.New("请选择已有远程仓库")
		}
		if err := s.backupConfig(); err != nil {
			return err
		}
		return s.do(ctx, "push", "--no-follow-tags", "--set-upstream", "--", q.Name, ref+":"+ref)
	}
	if s.Upstream == "" || s.Upstream != live.Upstream || !live.remoteOK(s.remote) {
		return errors.New("请先发布分支或检查上游设置")
	}
	if q.Action != Pull && (s.PushTarget() == "" || s.PushTarget() != live.PushTarget()) {
		return errors.New("推送目标与本地分支不匹配，请明确发布同名分支")
	}
	if q.Action == Sync || q.Action == Pull {
		if q.Action == Sync {
			if err := s.do(ctx, "fetch", "--", s.remote); err != nil {
				return err
			}
		}
		err := s.do(ctx, "pull", "--no-edit")
		if err != nil && strings.Contains(err.Error(), "Need to specify how to reconcile divergent branches") {
			err = s.do(ctx, "pull", "--no-edit", "--no-rebase")
		}
		if err != nil {
			return err
		}
		if err = s.checkConflicts(ctx); err != nil {
			return err
		}
		if q.Action == Pull {
			return nil
		}
		// The pull may have invoked hooks or paused. Never publish a different branch.
		after, err := Load(ctx, s.Root)
		if err != nil {
			return err
		}
		if after.Operation != "" || after.PushTarget() != s.PushTarget() {
			return errChanged
		}
	}
	args := []string{"push", "--no-follow-tags"}
	if q.Action == ForcePush {
		// Pin the lease to what the user reviewed, even if a background fetch
		// advanced the tracking ref between confirmation and execution.
		expected := s.tips["refs/remotes/"+s.PushTarget()]
		if expected == "" {
			return errors.New("请先抓取远程分支再强推")
		}
		args = append(args, "--force-with-lease="+ref+":"+expected)
	}
	return s.do(ctx, append(args, "--", s.PushRemote, ref+":"+ref)...)
}

func (s *Snapshot) checkConflicts(ctx context.Context) error {
	raw, err := s.git(ctx, "ls-files", "--unmerged", "-z")
	if err == nil && raw != "" {
		return errors.New("恢复本地改动时出现冲突，请检查文件和储藏列表")
	}
	return err
}

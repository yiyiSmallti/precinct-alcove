package gitops

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Action identifies a single panel command.
type Action string

const (
	Stage         Action = "stage"
	Unstage       Action = "unstage"
	Discard       Action = "discard"
	DiscardStaged Action = "discard-staged"
	Commit        Action = "commit"
	Amend         Action = "amend"
	Switch        Action = "switch"
	Track         Action = "track"
	Create        Action = "create"
	Rename        Action = "rename"
	Delete        Action = "delete"
	ForceDelete   Action = "force-delete"
	Fetch         Action = "fetch"
	Pull          Action = "pull"
	Push          Action = "push"
	Sync          Action = "sync"
	Publish       Action = "publish"
	ForcePush     Action = "force-push"
	Rebase        Action = "rebase"
	Continue      Action = "continue"
	Abort         Action = "abort"
	SaveStash     Action = "stash"
	ApplyStash    Action = "apply"
	PopStash      Action = "pop"
	DropStash     Action = "drop"
)

// Request selects changes by their exact Path (never globs or directories).
// Use Name for an existing branch, remote/name for Track or Rebase, remote
// for Publish, or stash selector. NewName is for Create and Rename. Message
// is commit or stash text. Confirmed must reflect explicit user consent.
type Request struct {
	Action                 Action
	Paths                  []string
	Name, NewName, Message string
	Confirmed              bool
}

// NeedsConfirmation is also enforced in Execute, including CLI callers.
func (a Action) NeedsConfirmation() bool {
	switch a {
	case Discard, DiscardStaged, ForcePush, Delete, ForceDelete, Amend, Abort, PopStash, DropStash, Rebase, Publish, Rename, Track:
		return true
	}
	return false
}

var (
	busy       sync.Map
	errChanged = errors.New("仓库状态已变化，请刷新并重新选择")
)

// Execute serializes writers per common Git directory, checks the selection
// against live Git state and runs Git without a shell. A busy repo is refused.
func (s *Snapshot) Execute(ctx context.Context, q Request) error {
	if q.Action.NeedsConfirmation() && !q.Confirmed {
		return errors.New("请先确认此操作")
	}
	if _, loaded := busy.LoadOrStore(s.common, true); loaded {
		return errors.New("仓库中还有操作在进行")
	}
	defer busy.Delete(s.common)
	live, err := s.reload(ctx)
	if err != nil {
		return err
	}
	if live.Scope != s.Scope || live.Root != s.Root || live.gitDir != s.gitDir || live.common != s.common || live.Head != s.Head || live.Branch != s.Branch || live.Operation != s.Operation || live.configID != s.configID || live.operationID != s.operationID {
		return errChanged
	}
	if q.Action == Commit || q.Action == Amend || q.Action == SaveStash {
		if err := s.checkIndexScope(ctx); err != nil {
			return err
		}
	}
	if s.Operation != "" {
		switch q.Action {
		case Stage, Unstage, Fetch:
		case Continue, Abort:
			if !slices.Equal(s.Changes, live.Changes) {
				return errChanged
			}
			if s.Operation != "merge" && s.Operation != "rebase" {
				return errors.New("请先在终端完成当前 Git 操作")
			}
			if q.Action == Abort {
				return s.do(ctx, s.Operation, "--abort")
			}
			if err := s.checkUnmerged(ctx); err != nil {
				return err
			}
			if s.Operation == "merge" {
				return s.do(ctx, "commit", "--no-edit", "--cleanup=strip")
			}
			return s.do(ctx, "rebase", "--continue")
		default:
			return fmt.Errorf("请先完成或中止 %s", s.Operation)
		}
	}
	switch q.Action {
	case Stage, Unstage, Discard, DiscardStaged:
		return s.change(ctx, live, q)
	case Commit, Amend, SaveStash:
		if !slices.Equal(s.Changes, live.Changes) {
			return errChanged
		}
		if q.Action == SaveStash {
			if len(s.Changes) == 0 {
				return errors.New("没有可储藏的改动")
			}
			args := []string{"stash", "push", "--include-untracked"}
			if q.Message != "" {
				args = append(args, "-m", q.Message)
			}
			if s.Scope != "." {
				args = append(args, "--", ":(top,literal)"+s.Scope)
			}
			return s.do(ctx, args...)
		}
		args := []string{"commit"}
		if q.Action == Amend {
			args = append(args, "--amend")
			if strings.TrimSpace(q.Message) == "" {
				return s.do(ctx, append(args, "--no-edit")...)
			}
		}
		if strings.TrimSpace(q.Message) == "" {
			return errors.New("请填写提交说明")
		}
		_, err = s.run(ctx, q.Message, append(args, "-F", "-")...)
		return err
	case ApplyStash, PopStash, DropStash:
		for _, item := range s.Stashes {
			if item.Ref == q.Name && slices.Contains(live.Stashes, item) {
				if q.Action == DropStash {
					return s.do(ctx, "stash", "drop", item.Ref)
				}
				// Quiet skips the closing status, which may inspect submodules.
				err := s.do(ctx, "stash", string(q.Action), "--quiet", item.Ref)
				if err != nil {
					if conflict := s.checkConflicts(ctx); conflict != nil {
						return conflict
					}
				}
				return err
			}
		}
		return errChanged
	case Switch, Track, Create, Rename, Delete, ForceDelete:
		return s.branch(ctx, live, q)
	case Fetch, Pull, Sync, Push, ForcePush, Publish, Rebase:
		return s.network(ctx, live, q)
	}
	return errors.New("当前没有可执行的操作")
}

func (s *Snapshot) do(ctx context.Context, args ...string) error {
	_, err := s.git(ctx, args...)
	return err
}

func (s *Snapshot) branch(ctx context.Context, live *Snapshot, q Request) error {
	if q.Action == Create || q.Action == Rename {
		if q.NewName == "" || strings.HasPrefix(q.NewName, "-") || strings.HasPrefix(q.NewName, "@{") {
			return errors.New("分支名无效")
		}
		if err := s.do(ctx, "check-ref-format", "--branch", q.NewName); err != nil {
			return err
		}
	}
	if q.Action != Create {
		ref := "refs/heads/" + q.Name
		if q.Action == Track {
			ref = "refs/remotes/" + q.Name
		}
		if strings.HasPrefix(q.Name, "-") || s.tips[ref] == "" || s.tips[ref] != live.tips[ref] {
			return errChanged
		}
	}
	switch q.Action {
	case Switch:
		return s.do(ctx, "switch", "--quiet", "--no-guess", "--no-overwrite-ignore", q.Name)
	case Create:
		return s.do(ctx, "switch", "--quiet", "--no-track", "-c", q.NewName)
	}
	if err := s.backupConfig(); err != nil {
		return err
	}
	switch q.Action {
	case Track:
		return s.do(ctx, "switch", "--quiet", "--no-overwrite-ignore", "--track", "refs/remotes/"+q.Name)
	case Rename:
		return s.do(ctx, "branch", "-m", q.Name, q.NewName)
	case Delete:
		return s.do(ctx, "branch", "-d", "--", q.Name)
	default:
		return s.do(ctx, "branch", "-D", "--", q.Name)
	}
}

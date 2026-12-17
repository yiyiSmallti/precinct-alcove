package shell

import (
	"context"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// A long deletion reserves only its own keys. On failure, queued writes
// resume normally. On success, the tombstones reject earlier snapshots.
func (ts *transcriptSaves) lockAvailable(keys []string) {
	ts.mu.Lock()
	for {
		var wait chan struct{}
		for _, k := range keys {
			if wait = ts.removing[k]; wait != nil {
				break
			}
		}
		if wait == nil {
			return
		}
		ts.mu.Unlock()
		<-wait
		ts.mu.Lock()
	}
}

// pendingCopy is the copy a new task of v is to get, text its first message.
func (s *Shell) pendingCopy(v *wsView, text string) *app.WorktreeDraft {
	d := v.wtOptions.pending()
	if s.settings.Git.NameBranches && d.Branch == "" {
		d.Topic = app.BranchTopic(text)
	}
	return d
}

func (o *projectOptions) pending() *app.WorktreeDraft {
	d := o.take()
	if d.Base == "" {
		d.Base = o.defaultBase
	}
	if d.Base == "" {
		d.Base = "HEAD"
	}
	return &d
}

// beginCopy counts the checkout in the saves Alcove waits for before it
// quits: a cancelled setup is stopped and its checkout recorded first.
// done may be called more than once.
func (s *Shell) beginCopy(t *taskView) (ctx context.Context, done func()) {
	ctx = context.Background()
	if t.meta.PendingWorktree == nil {
		return ctx, func() {}
	}
	ctx, t.copyCancel = context.WithCancel(ctx)
	s.saves.pending.Add(1)
	return ctx, sync.OnceFunc(s.saves.pending.Done)
}

// Publish even a partially initialized checkout before allowing removal.
// The user can inspect its files and explicitly choose what to discard.
func (s *Shell) finishCopy(v *wsView, t *taskView, ctx context.Context, wt *worktree.Info, err error) error {
	s.now(func() {
		s.withLocalState(func() {
			if ctx.Err() != nil || v.tasks[t.meta.ID] != t || s.quitting.Load() {
				err = context.Canceled
			}
			if t.copyCancel != nil {
				t.copyCancel()
				t.copyCancel = nil
			}
			if wt != nil && v.tasks[t.meta.ID] == t {
				t.meta.Worktree, t.meta.PendingWorktree = wt, nil
				s.saveTask(v, t)
			}
		})
	})
	return err
}

func (s *Shell) finishCopyRemoval(v *wsView, t *taskView) {
	if t.removeOnStop {
		t.removeOnStop = false
		if !s.isRemote() && v.tasks[t.meta.ID] == t {
			s.removeTask(v, t)
		}
	}
}

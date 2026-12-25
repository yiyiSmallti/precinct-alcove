package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

// Bitbucket has no way to merge a request once its checks pass, so this
// Alcove does it: for a request the user asked it for, at the commit they
// saw. A new commit or another target branch ends it.

const (
	prMergeEvery = time.Minute
	// prMergeAgain is how long a refused merge rests before the next try.
	prMergeAgain = 10 * time.Minute
	// prMergeQuiet is how long a request without checks is given to show
	// some: they are reported only after the push.
	prMergeQuiet = 5 * time.Minute
)

// PRMerge is a request to merge once it can be.
type PRMerge struct {
	Workspace, Task, Dir string
	URL                  string
	Head, Base, Method   string
	// Approval waits for someone's approval too.
	Approval bool
	At       time.Time
	Turn     int
	// Listed is as in PRWatch.
	Listed bool
	// Waiting says what it waits for, and Tried is when a merge was last sent.
	Waiting string
	Tried   time.Time
}

func (a *App) prMergeFile() string { return filepath.Join(a.cfg.DataDir, "pr-merges.json") }

func (a *App) prMerges() (map[string]PRMerge, error) {
	m := map[string]PRMerge{}
	b, err := os.ReadFile(a.prMergeFile())
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if m == nil {
		m = map[string]PRMerge{}
	}
	return m, err
}

// lockPRMerges keeps the list for one change, across processes: what the
// user cancelled must not come back, nor be merged twice.
func (a *App) lockPRMerges(ctx context.Context) (func(), error) {
	if err := os.MkdirAll(a.cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	for {
		f, err := sched.LockFile(a.prMergeFile())
		if err == nil {
			return func() { f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("正在处理另一次自动合并，请稍后再试")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// changePRMerges changes the list under its lock; change reports whether it
// did.
func (a *App) changePRMerges(ctx context.Context, change func(map[string]PRMerge) (bool, error)) error {
	unlock, err := a.lockPRMerges(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := a.prMerges()
	if err != nil {
		return err
	}
	if changed, err := change(m); err != nil || !changed {
		return err
	}
	return a.savePRMerges(m)
}

func (a *App) savePRMerges(m map[string]PRMerge) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(a.prMergeFile(), b, 0o600)
}

// SetPRMerge has Alcove merge q's request once its checks pass, or, with
// the action cancelAuto, no longer do so.
func (a *App) SetPRMerge(ctx context.Context, ws, task, dir string, turn int, approval bool, q forge.Request) error {
	p := q.PR
	if p == nil || p.URL == "" || p.Forge != "bitbucket" || q.Repo.Provider != "bitbucket" {
		return errors.New("此请求不由 Alcove 自动合并")
	}
	if q.Action == "cancelAuto" {
		return a.changePRMerges(ctx, func(m map[string]PRMerge) (bool, error) {
			if _, ok := m[p.URL]; !ok {
				return false, errors.New("自动合并已经完成或已取消，请刷新")
			}
			delete(m, p.URL)
			return true, nil
		})
	}
	if q.Action != "auto" || !slices.Contains(q.Repo.Methods(), q.Method) {
		return errors.New("请检查合并方式")
	}
	access, err := a.forgeCredentials(q.Repo.Web)
	if err != nil {
		return err
	}
	if access.Token == "" {
		return errors.New("请先在工作台填写访问令牌")
	}
	now, err := a.SessionPullRequest(ctx, ws, dir, p.URL)
	if err != nil {
		return err
	}
	if now == nil || now.State != "open" || now.Draft || now.Head == "" || now.Head != p.Head || now.Base != p.Base {
		return errors.New("请求已变化，请刷新后重新确认")
	}
	listed, _ := a.sessionListed(ws, task)
	return a.changePRMerges(ctx, func(m map[string]PRMerge) (bool, error) {
		m[p.URL] = PRMerge{Workspace: ws, Task: task, Dir: dir, URL: p.URL, Head: p.Head, Base: p.Base, Method: q.Method, Approval: approval, At: a.now(), Turn: turn, Listed: listed}
		return true, nil
	})
}

// markPRMerge says on a request that Alcove is to merge it, and what that
// still waits for.
func (a *App) markPRMerge(p *forge.PR) {
	if p == nil || p.Forge != "bitbucket" || p.State != "open" {
		return
	}
	list, err := a.prMerges()
	if err != nil {
		p.AutoWait = "读取自动合并记录失败"
		return
	}
	if m, ok := list[p.URL]; ok {
		p.Auto, p.AutoWait = true, m.Waiting
	}
}

func (a *App) runPRMerges(ctx context.Context) {
	t := time.NewTicker(prMergeEvery)
	defer t.Stop()
	for {
		a.pollPRMerges(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// runPRMerge sends the merge; tests stand in for it.
var runPRMerge = func(a *App, ctx context.Context, m PRMerge, p *forge.PR) error {
	repo, err := a.PRRepository(ctx, m.Dir)
	if err != nil {
		return err
	}
	_, err = a.RunPRAction(ctx, m.Workspace, m.Dir, forge.Request{Repo: repo, PR: p, Action: "merge", Method: m.Method})
	return err
}

func (a *App) pollPRMerges(ctx context.Context) {
	list, err := a.prMerges()
	if err != nil {
		return
	}
	for _, m := range list {
		one, cancel := context.WithTimeout(ctx, 2*time.Minute)
		a.pollPRMerge(one, m)
		cancel()
		if ctx.Err() != nil {
			return
		}
	}
}

func (a *App) pollPRMerge(ctx context.Context, m PRMerge) {
	if m.Listed {
		// Nobody could see or stop it any more.
		if listed, err := a.sessionListed(m.Workspace, m.Task); err == nil && !listed {
			a.endPRMerge(ctx, m, "")
			return
		}
	}
	if d, err := os.Stat(m.Dir); err != nil || !d.IsDir() {
		a.prMergeWaits(ctx, m, "找不到会话的文件夹")
		return
	}
	p, err := a.SessionPullRequest(ctx, m.Workspace, m.Dir, m.URL)
	switch {
	case err != nil || p == nil:
		a.prMergeWaits(ctx, m, "没能读取请求")
		return
	case p.State == "merged":
		a.endPRMerge(ctx, m, "")
		return
	case p.State != "open":
		a.endPRMerge(ctx, m, "自动合并已取消：请求已关闭")
		return
	case p.Head != m.Head:
		a.endPRMerge(ctx, m, "自动合并已取消：请求有了新提交")
		return
	case p.Base != m.Base:
		a.endPRMerge(ctx, m, "自动合并已取消：目标分支变了")
		return
	}
	if ok, why := p.ReadyToMerge(m.Approval); !ok {
		a.prMergeWaits(ctx, m, why)
		return
	}
	if len(p.Checks) == 0 && a.now().Sub(m.At) < prMergeQuiet {
		a.prMergeWaits(ctx, m, "还没有检查，稍后再确认")
		return
	}
	if !m.Tried.IsZero() && a.now().Sub(m.Tried) < prMergeAgain {
		return
	}
	a.mergePR(ctx, m, p)
}

// samePRMerge reports that the list still has m: neither cancelled nor asked
// for anew.
func samePRMerge(list map[string]PRMerge, m PRMerge) bool {
	now, ok := list[m.URL]
	return ok && now.At.Equal(m.At) && now.Head == m.Head
}

// mergePR sends the merge while it holds the list, so that a cancellation
// either comes first or finds it done.
func (a *App) mergePR(ctx context.Context, m PRMerge, p *forge.PR) {
	done := false
	a.changePRMerges(ctx, func(list map[string]PRMerge) (bool, error) {
		if !samePRMerge(list, m) {
			return false, nil
		}
		// Kept before it is sent: a crash now does not have it sent at once
		// again.
		m = list[m.URL]
		m.Tried, m.Waiting = a.now(), "正在合并"
		list[m.URL] = m
		if err := a.savePRMerges(list); err != nil {
			return false, err
		}
		if err := runPRMerge(a, ctx, m, p); err != nil {
			m.Waiting = "平台没有接受合并：" + clipLine(err.Error(), 200)
			list[m.URL] = m
			return true, nil
		}
		// A large merge is accepted first and done later.
		if after, err := a.SessionPullRequest(ctx, m.Workspace, m.Dir, m.URL); err == nil && after != nil && after.State == "merged" {
			delete(list, m.URL)
			done = true
		}
		return true, nil
	})
	if done {
		a.tellPR(m, p.Number, "已由 Alcove 自动合并")
		a.alertIn(m.Workspace, "", m.Task, "PR 已自动合并")
	}
}

func clipLine(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func (a *App) prMergeWaits(ctx context.Context, m PRMerge, why string) {
	if m.Waiting == why {
		return
	}
	a.changePRMerges(ctx, func(list map[string]PRMerge) (bool, error) {
		if !samePRMerge(list, m) {
			return false, nil
		}
		now := list[m.URL]
		now.Waiting = why
		list[m.URL] = now
		return true, nil
	})
}

// endPRMerge forgets m; why, when there is one, is told in the conversation.
func (a *App) endPRMerge(ctx context.Context, m PRMerge, why string) {
	ended := false
	err := a.changePRMerges(ctx, func(list map[string]PRMerge) (bool, error) {
		ended = samePRMerge(list, m)
		if ended {
			delete(list, m.URL)
		}
		return ended, nil
	})
	if err == nil && ended && why != "" {
		a.tellPR(m, forge.NumberOf(m.URL), why)
		a.alertIn(m.Workspace, "", m.Task, "PR 自动合并已取消")
	}
}

// keepPRMerges is KeepPRWatchesUnreadable for requests to merge.
func (a *App) keepPRMerges(have, unreadable map[string]bool) {
	gone := func(m PRMerge) bool {
		return !m.Listed && !have[m.Workspace+"\x00"+m.Task] && !unreadable[m.Workspace]
	}
	list, err := a.prMerges()
	if err != nil {
		return
	}
	for _, m := range list {
		if gone(m) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			a.endPRMerge(ctx, m, "")
			cancel()
		}
	}
}

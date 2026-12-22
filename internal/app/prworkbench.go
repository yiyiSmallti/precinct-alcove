package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

func forgeKey(web string) string { return fmt.Sprintf("forge/%x", sha256.Sum256([]byte(web))) }

func (a *App) forgeCredentials(web string) (forge.Access, error) {
	var access forge.Access
	b, err := a.cfg.Secrets.Get(forgeKey(web))
	if errors.Is(err, credentials.ErrNotFound) {
		return access, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &access)
	}
	return access, err
}

func (a *App) PRRepository(ctx context.Context, dir string) (forge.Repository, error) {
	return forge.Identify(ctx, dir, forge.Options{Credentials: a.forgeCredentials})
}

func (a *App) SavePRAccess(ctx context.Context, dir, web string, access forge.Access) error {
	repo, err := forge.Identify(ctx, dir, forge.Options{Credentials: func(string) (forge.Access, error) { return access, nil }})
	if err != nil {
		return err
	}
	if repo.Web != web || strings.TrimSpace(access.Token) == "" || strings.ContainsAny(access.Token, "\r\n") {
		return errors.New("请检查仓库地址与访问令牌")
	}
	data, err := json.Marshal(access)
	if err != nil {
		return err
	}
	return a.cfg.Secrets.Set(forgeKey(web), data)
}

func (a *App) RunPRAction(ctx context.Context, ws, dir string, q forge.Request) (forge.Result, error) {
	return forge.Execute(ctx, dir, a.forgeOptions(ws, dir), q)
}

// Keep local notices separate from the runtime transcript. They have no
// runtime sequence number, never start a turn and never enter a model prompt.
type PRNotice struct {
	Turn int
	At   time.Time
	Text string
}
type PRWatch struct {
	Enabled                              bool
	URL, Review, Checks, Conflict, State string
	Notices                              []PRNotice
	// Whose watch it is, the folder its request is read from, and the turn
	// its conversation was last seen at: what a read in the background needs.
	Workspace, Task, Dir string
	Turn                 int
	// Listed is set once the session was seen in this Alcove's own task
	// list: one gone from there since was deleted, and its watch goes too. A
	// session of the resident host never is.
	Listed bool
}

// observe records what changed since the last read. What could not be read in
// full (Warning) is no change: the verdict and the checks stay as they were
// known, while the request's state and conflicts are still told.
func (w *PRWatch) observe(p *forge.PR, turn int) {
	changed := []string{}
	same := w.URL == p.URL && p.URL != ""
	if !same {
		w.Review, w.Checks = "", ""
	}
	// Until one read was whole there is nothing to compare the next with.
	whole, known := p.Warning == "", w.Review != ""
	review := map[string]string{"approved": "已批准", "changes_requested": "要求修改"}[p.Review]
	if review == "" {
		review = "待评审"
	}
	if !whole {
		review = w.Review
	}
	if known && w.Review != review {
		changed = append(changed, review)
	}
	if p.Mergeable != "" {
		conflict := p.Mergeable == "conflicting"
		if same && w.Conflict != p.Mergeable {
			if conflict {
				changed = append(changed, "有合并冲突")
			} else if w.Conflict == "conflicting" {
				changed = append(changed, "合并冲突已解决")
			}
		}
		w.Conflict = p.Mergeable
	} else if !same {
		w.Conflict = ""
	}
	var failed []string
	for _, ck := range p.Checks {
		if ck.State == "failure" {
			failed = append(failed, ck.Name)
		}
	}
	sort.Strings(failed)
	checks := map[string]string{"pending": "检查中", "failure": "检查失败", "success": "检查通过"}[p.ChecksState()]
	if len(failed) > 0 {
		names := []rune(strings.Join(failed, "、"))
		checks += " · " + string(names[:min(160, len(names))])
	}
	if !whole {
		checks = w.Checks
	}
	if known && checks != "" && w.Checks != checks {
		changed = append(changed, checks)
	}
	if same && w.State != p.State {
		changed = append(changed, map[string]string{"merged": "已合并", "closed": "已关闭", "open": "已重开"}[p.State])
	}
	w.URL, w.Review, w.Checks, w.State = p.URL, review, checks, p.State
	if len(changed) > 0 {
		w.Notices = append(w.Notices, PRNotice{turn, time.Now(), fmt.Sprintf("PR #%d · %s", p.Number, strings.Join(changed, " · "))})
		if len(w.Notices) > 100 {
			w.Notices = w.Notices[len(w.Notices)-100:]
		}
	}
}

// tellPR puts what Alcove did with a request into its session's conversation,
// whether or not the session watches it.
func (a *App) tellPR(m PRMerge, number int, text string) {
	sessionPRsMu.Lock()
	defer sessionPRsMu.Unlock()
	path := a.prWatchFile(m.Workspace, m.Task)
	var w PRWatch
	if old, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(old, &w) != nil {
			return
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return
	}
	w.Workspace, w.Task, w.Listed = m.Workspace, m.Task, w.Listed || m.Listed
	w.Notices = append(w.Notices, PRNotice{max(w.Turn, m.Turn), time.Now(), fmt.Sprintf("PR #%d · %s", number, text)})
	w.Notices = w.Notices[max(0, len(w.Notices)-100):]
	if data, err := json.Marshal(w); err == nil {
		fsutil.WriteFile(path, data, 0o600)
	}
}

// UpdatePRWatch serializes reads and updates across windows. A failed or
// incomplete lookup must not be mistaken for the withdrawal of a verdict.
func (a *App) UpdatePRWatch(ws, id string, p *forge.PR, turn int, enable *bool) (PRWatch, error) {
	return a.updatePRWatch(ws, id, "", p, turn, enable)
}

func (a *App) updatePRWatch(ws, id, dir string, p *forge.PR, turn int, enable *bool) (PRWatch, error) {
	sessionPRsMu.Lock()
	defer sessionPRsMu.Unlock()
	path := a.prWatchFile(ws, id)
	var w PRWatch
	old, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(old, &w)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return w, err
	}
	if enable != nil {
		w.Enabled = *enable
		w.URL = ""
	}
	if !w.Enabled && enable == nil {
		return w, nil
	}
	w.Workspace, w.Task = ws, id
	if dir != "" {
		w.Dir = dir
	}
	if listed, err := a.sessionListed(ws, id); err == nil && listed {
		w.Listed = true
	}
	if w.Enabled && p != nil {
		w.observe(p, turn)
		w.Turn = turn
	}
	data, err := json.Marshal(w)
	if err != nil || string(data) == string(old) {
		return w, err
	}
	return w, fsutil.WriteFile(path, data, 0o600)
}

// ReadPRTargets reads where a new request of dir's branch can go; tests
// stand in for it.
var ReadPRTargets = func(a *App, ctx context.Context, ws, dir string, repo forge.Repository) (forge.Result, error) {
	return a.RunPRAction(ctx, ws, dir, forge.Request{Repo: repo, Action: "targets"})
}

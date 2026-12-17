package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// ---- the folder a rule was confirmed for

// needsFolder is whether the rule itself runs or reads something in its
// workspace's folder, rather than handing a card to a bot.
func (r localRule) needsFolder() bool {
	return r.direct() || r.Precheck != "" || r.Event == "file"
}

// ruleFolder is the rule's workspace, still in the folder it had when the
// rule was saved. The workspace of tasks outside a project keeps its id when
// it moves; a command confirmed for the old folder must not run in the new.
func (a *App) ruleFolder(r localRule) (*workspace.Workspace, error) {
	w, err := a.autoFolder(r.Trigger.Workspace)
	if err != nil {
		return nil, err
	}
	if w.Dir != r.Dir {
		return nil, errors.New("工作区文件夹已更换，请编辑并重新保存这条自动化")
	}
	return w, nil
}

// ---- what a run ran with

// autoRun is the rule a run was started under, kept for running it again:
// the owner may have pointed the automation somewhere else since.
type autoRun struct{ Rule localRule }

func (a *App) autoRunsDir(bot, id string) string {
	return filepath.Join(a.Layout.Root, "board", "automation", "history", fmt.Sprintf("%x", sha256.Sum256([]byte(bot+"\x00"+id))))
}

func (a *App) autoRunPath(c board.Card) string {
	return filepath.Join(a.autoRunsDir(c.Assignee, c.Automation), fmt.Sprintf("%x.json", sha256.Sum256([]byte(c.ID))))
}

func (a *App) saveAutoRun(r localRule, c board.Card) error {
	if c.Automation == "" {
		return nil // a trial of a form that was never saved has no history
	}
	return fsutil.WriteJSON(a.autoRunPath(c), autoRun{Rule: r}, 0600)
}

// autoRunRule is the rule c ran under. A card from before rules were kept was
// the bot's alone, in the card's workspace.
func (a *App) autoRunRule(c board.Card) (localRule, error) {
	var run autoRun
	if err := fsutil.ReadJSON(a.autoRunPath(c), &run); err != nil {
		return localRule{}, errors.New("这次运行的设置读不出来，请按当前设置重新试跑")
	}
	r := run.Rule
	if r.Bot == "" {
		r = localRule{Bot: c.Assignee, Trigger: bots.Trigger{Kind: "schedule", ID: c.Automation, Card: c.Title, Workspace: c.WorkspaceID}}
	}
	if r.Results == "webhook" {
		if _, err := a.Creds.Secrets.Get(r.URLKey); err != nil {
			return r, errors.New("这次运行的结果地址已移除，请按当前设置重新试跑")
		}
	}
	if r.needsFolder() {
		if _, err := a.ruleFolder(r); err != nil {
			return r, err
		}
	}
	return r, nil
}

// ---- rules nothing points at any more

func (a *App) sweepAutomations() {
	a.bots.auto.edit.Lock()
	defer a.bots.auto.edit.Unlock()
	a.sweepRules()
}

// sweepRules deletes the rules no trigger points at (edited, removed, or
// saved half way), with their secrets, cursors and run settings. It works
// from the rule files, which are written before their secrets, so whatever an
// exit cut short is found at the next start. The caller holds the edit lock.
func (a *App) sweepRules() {
	index := map[string][]bots.Trigger{}
	if fsutil.ReadJSON(a.automationsPath(), &index) != nil {
		return
	}
	list, err := a.Bots.List()
	if err != nil {
		return
	}
	list = append(list, bots.Bot{Def: bots.Def{ID: bots.IndexID, Triggers: index[bots.IndexID]}})
	liveRules, liveKeys, liveRuns := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, b := range list {
		n := 0
		for _, tr := range b.Triggers {
			if tr.Kind != "schedule" {
				continue
			}
			liveRules[tr.LocalRule] = true
			liveRuns[a.autoRunsDir(b.ID, triggerID(b.ID, tr, n))] = true
			n++
		}
	}
	// A folder whose bot.json cannot be read is not a removed bot.
	unreadable := func(bot string) bool {
		if bot == bots.IndexID {
			return false
		}
		_, err := a.Bots.Get(bot)
		return err != nil && !errors.Is(err, bots.ErrNotFound)
	}
	st := &a.bots.auto
	st.mu.Lock()
	if a.pendingLocked() != nil {
		st.mu.Unlock()
		return
	}
	awaited := map[string]bool{} // by results on their way
	for _, d := range st.pending {
		awaited[d.URLKey] = true
	}
	st.mu.Unlock()

	dir := filepath.Dir(a.autoPath("rules", ""))
	entries, _ := os.ReadDir(dir)
	dead := map[string]localRule{}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		var r localRule
		if filepath.Ext(path) != ".json" {
			continue
		}
		if fsutil.ReadJSON(path, &r) != nil {
			return // whose keys it names is not known
		}
		if r.Revision == "" {
			continue
		}
		if liveRules[r.Revision] || unreadable(r.Bot) {
			liveRules[r.Revision] = true
			liveKeys[r.TokenKey], liveKeys[r.URLKey] = true, true
			liveRuns[a.autoRunsDir(r.Bot, r.Trigger.ID)] = true
			continue
		}
		dead[path] = r
	}
	for path, r := range dead {
		gone := true
		for _, key := range []string{r.TokenKey, r.URLKey} {
			if key == "" || liveKeys[key] {
				continue
			}
			if awaited[key] {
				gone = false // a later sweep needs the rule to find the key
				continue
			}
			if err := a.Creds.Secrets.Delete(key); err != nil && !errors.Is(err, credentials.ErrNotFound) {
				gone = false
				continue
			}
			_ = os.Remove(a.autoPath("events", key))
		}
		_ = os.Remove(a.autoPath("events", r.Revision))
		if gone {
			_ = os.Remove(path)
		}
		st.mu.Lock()
		delete(st.problems, r.Revision)
		delete(st.next, r.Revision)
		delete(st.watch, r.Revision)
		st.mu.Unlock()
	}
	runs := filepath.Join(a.Layout.Root, "board", "automation", "history")
	entries, _ = os.ReadDir(runs)
	for _, e := range entries {
		if path := filepath.Join(runs, e.Name()); !liveRuns[path] {
			_ = os.RemoveAll(path)
		}
	}
}

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// prWatchEvery is how often watched pull requests are read in the
// background; a closed one, which may be opened again, is read seldom.
const (
	prWatchEvery       = time.Minute
	prWatchEveryClosed = 10 * time.Minute
)

// WatchPR turns the session's watch on or off; dir is the folder its request
// is read from while no window shows the session.
func (a *App) WatchPR(ws, id, dir string, p *forge.PR, turn int, on bool) (PRWatch, error) {
	return a.updatePRWatch(ws, id, dir, p, turn, &on)
}

// runPRWatches reads the watched pull requests of sessions nobody is looking
// at, so what happened to one stands in its conversation, with the time it
// happened, when the user comes back.
func (a *App) runPRWatches(ctx context.Context) {
	t := time.NewTicker(prWatchEvery)
	defer t.Stop()
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if a.prWatchDue(last, now) {
				last = now
				a.pollPRWatches(ctx)
			}
		}
	}
}

// prWatchDue reports whether the settings have the watched requests read now.
func (a *App) prWatchDue(last, now time.Time) bool {
	s, _ := a.Settings()
	every := s.Git.PREvery(prWatchEvery)
	// The ticker is not exact: half of its own step is not another round.
	return every > 0 && now.Sub(last) > every-prWatchEvery/2
}

// prClosedRead is when each closed request was last read, by its watch's file.
var prClosedRead sync.Map

func (a *App) prWatchFile(ws, id string) string {
	return filepath.Join(a.cfg.DataDir, fmt.Sprintf("pr-watch-%x.json", sha256.Sum256([]byte(ws+"\x00"+id))))
}

// prWatches are the watches on disk, by file.
func (a *App) prWatches() map[string]PRWatch {
	out := map[string]PRWatch{}
	files, _ := filepath.Glob(filepath.Join(a.cfg.DataDir, "pr-watch-*.json"))
	for _, f := range files {
		var w PRWatch
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &w) == nil {
			out[f] = w
		}
	}
	return out
}

// sessionListed reports whether the session is in this Alcove's task list.
func (a *App) sessionListed(ws, id string) (bool, error) {
	if a.Tasks == nil {
		return false, nil
	}
	list, err := a.Tasks.List(ws)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(list, func(t tasks.Task) bool { return t.ID == id }), nil
}

func (a *App) dropPRWatch(file string) {
	sessionPRsMu.Lock()
	defer sessionPRsMu.Unlock()
	os.Remove(file)
}

// KeepPRWatches drops the watches of the resident host's sessions that are
// no longer in its task list; have holds the ones that are, as workspace and
// task joined by a NUL. Its window holds the watches, so the host's own
// delete does not reach them.
func (a *App) KeepPRWatches(have map[string]bool) {
	a.KeepPRWatchesUnreadable(have, nil)
}

// KeepPRWatchesUnreadable is KeepPRWatches with the workspaces whose task
// list could not be read: their watches are kept even though their tasks are
// not in have.
func (a *App) KeepPRWatchesUnreadable(have map[string]bool, unreadable map[string]bool) {
	a.keepPRMerges(have, unreadable)
	for f, w := range a.prWatches() {
		if !w.Listed && !have[w.Workspace+"\x00"+w.Task] && !unreadable[w.Workspace] {
			a.dropPRWatch(f)
		}
	}
}

// pollPRWatches reads every watched request that is not merged, and drops
// the watches of deleted sessions. A session on screen is read here too: a
// change is told once, whoever sees it first.
func (a *App) pollPRWatches(ctx context.Context) {
	for f, w := range a.prWatches() {
		if w.Listed {
			if listed, err := a.sessionListed(w.Workspace, w.Task); err == nil && !listed {
				a.dropPRWatch(f)
				continue
			}
		}
		if !w.Enabled || w.URL == "" || w.Dir == "" || w.State == "merged" {
			continue
		}
		if w.State == "closed" {
			if at, ok := prClosedRead.Load(f); ok && time.Since(at.(time.Time)) < prWatchEveryClosed {
				continue
			}
			prClosedRead.Store(f, time.Now())
		}
		if d, err := os.Stat(w.Dir); err != nil || !d.IsDir() {
			continue
		}
		one, cancel := context.WithTimeout(ctx, 2*time.Minute)
		p, err := a.SessionPullRequest(one, w.Workspace, w.Dir, w.URL)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil || p == nil {
			continue // the next round reads it again
		}
		// What is new goes after the turn the conversation was last seen at.
		a.UpdatePRWatch(w.Workspace, w.Task, p, w.Turn, nil)
	}
}

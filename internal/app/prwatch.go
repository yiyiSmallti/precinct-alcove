package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

// prWatchEvery is how often watched pull requests are read in the background.
const prWatchEvery = time.Minute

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
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.pollPRWatches(ctx)
		}
	}
}

// pollPRWatches reads every watched request that was open when last read. A
// session on screen is read here too: a change is told once, whoever sees it
// first. A watch whose folder is gone is passed over: its session is
// archived or deleted.
func (a *App) pollPRWatches(ctx context.Context) {
	files, _ := filepath.Glob(filepath.Join(a.cfg.DataDir, "pr-watch-*.json"))
	for _, f := range files {
		var w PRWatch
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &w) != nil {
			continue
		}
		if !w.Enabled || w.URL == "" || w.Dir == "" || w.State != "open" {
			continue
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

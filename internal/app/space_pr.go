package app

import (
	"context"
	"errors"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

func (a *App) checkSpacePR(row SpaceRow) error {
	options, err := a.SpaceOptions()
	if err != nil {
		return err
	}
	if !row.Automatic(options.SpaceRules, time.Now()) {
		return errors.New("已不符合自动清理条件")
	}
	w, err := a.Workspaces.Find(row.Ref.Workspace)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	unknown := errors.New("无法核实 PR 状态，已保留副本")
	active := errors.New("有开放的 PR，已保留副本")
	if url, _ := a.SessionPRLink(w.ID, row.Ref.ID); url != "" {
		pr, err := a.SessionPullRequest(ctx, w.ID, w.Dir, url)
		if err != nil || pr == nil {
			return unknown
		}
		switch pr.State {
		case "open":
			return active
		case "merged", "closed":
		default:
			return unknown
		}
	}
	// A linked PR can already have closed while a new one uses this branch.
	open, err := forge.OpenBranchPR(ctx, w.Dir, row.Info.Branch, a.sessionForgeOptions(w.ID, w.Dir))
	if err != nil {
		return unknown
	}
	if open {
		return active
	}
	return nil
}

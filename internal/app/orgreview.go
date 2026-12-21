package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// OrgCodeReview is an organisation code Issue's pull request as the bot's
// conversation reviews it, so the member does not leave Alcove for Gitea
// (2026-12-21): its diff, merged with the member's own Gitea account, or
// sent back with what to change. The 连廊 plugin does each through
// onCodeDelivery op review; Cloister completes the Issue on the merge, and
// the changes go to the bot as a person's rework. Detail is why not when
// OK is false.
type OrgCodeReview struct {
	// Op is "review" from a 连廊 plugin that knows op review: an older one
	// takes the request for a push it refuses (no workspace, nothing
	// pushed) and says nothing of a review.
	Op     string `json:"op"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
	URL    string `json:"url,omitempty"`
	Number int    `json:"number,omitempty"`
	// State is the delivery's: open, approved, changes_requested, merged
	// or closed.
	State     string `json:"state,omitempty"`
	CI        string `json:"ci,omitempty"`
	Head      string `json:"head,omitempty"`
	Diff      string `json:"diff,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

var errOldReviewPlugin = errors.New("连廊插件不支持在对话里评审，请在插件页更新它")

// Review actions on an organisation code Issue's pull request.
const (
	OrgReviewDiff    = "diff"
	OrgReviewMerge   = "merge"
	OrgReviewChanges = "changes"
)

// OrgCodeReview does action (OrgReviewDiff, OrgReviewMerge or
// OrgReviewChanges, with text) on the pull request of the organisation
// Issue p names.
func (a *App) OrgCodeReview(ctx context.Context, p *board.Project, action, text string) (OrgCodeReview, error) {
	if p == nil || p.ProjectID == "" || p.IssueID == "" {
		return OrgCodeReview{}, errors.New("这张卡片不是组织的 Issue")
	}
	if !a.pluginHas(CloisterOwner, codeDeliveryCap) {
		return OrgCodeReview{}, errors.New("连廊插件没有装或不支持代码交付，请在插件页更新它")
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var out OrgCodeReview
	err := a.Sidecars.CodeDelivery(cctx, CloisterOwner, orgDeliveryParams{Op: "review", Action: action, Text: text, Project: p}, &out)
	switch {
	case errors.Is(err, sidecar.ErrNotRunning):
		return OrgCodeReview{}, errors.New("连廊插件没在运行")
	case err != nil && strings.Contains(err.Error(), "onCodeDelivery op must be"):
		// A 连廊 plugin from before op review: its SDK refuses the op.
		return OrgCodeReview{}, errOldReviewPlugin
	case err != nil:
		return OrgCodeReview{}, err
	case out.Op != "review":
		return OrgCodeReview{}, errOldReviewPlugin
	case !out.OK && out.Detail == "":
		out.Detail = "连廊插件没有说原因"
	}
	return out, nil
}

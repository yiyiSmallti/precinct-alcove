package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Organisation code Issues (ADR 0011 C5). The organisation's Index hands a
// code Issue on to the coding bot's organisation instance as a card naming
// the Issue (board.Project); the card's executors run here, in the
// organisation workspace that holds a clone of the Issue's repository. The
// host still commits; the push goes to the workspace's owner plugin
// (cloister, code_delivery), which pushes the Issue's generation branch
// (issue-<id>[-gN]) with the member's own git credentials, then opens the
// pull request with the member's own Gitea account (or keeps the one open
// on the branch) and answers with it; when it cannot, with the compare page
// and why. Cloister claims the pull request by the branch name. Its state
// is the Issue's delivery, read through the same plugin. Each push is a
// line of decisions.jsonl and, as the conversation is the organisation's,
// an approval event of the lead's session; the pushed branch and the pull
// request are artifact events (ADR 0013 S5).

const codeDeliveryCap = "code_delivery"

// orgRepoWorkspace is the organisation workspace here whose folder is a
// clone of repo (owner/name): the one its code Issues run in.
func (a *App) orgRepoWorkspace(repo string) (string, error) {
	all, err := a.Workspaces.All()
	if err != nil {
		return "", err
	}
	for _, w := range all {
		if w.OwnerName() == workspace.Personal {
			continue
		}
		out, err := exec.Command("git", "-C", w.Dir, "remote", "-v").Output()
		if err == nil && remotesInclude(string(out), repo) {
			return w.ID, nil
		}
	}
	return "", errCard("仓库 %s 在这台设备上还没有组织工作区：请在连廊设置里把它的一份 clone 设为这个仓库的代码工作区", repo)
}

// orgWorkspaceHere reports whether id is a workspace on this device that
// an organisation's plugin owns.
func (a *App) orgWorkspaceHere(id string) bool {
	all, err := a.Workspaces.All()
	if err != nil {
		return false
	}
	for _, w := range all {
		if w.ID == id {
			return w.OwnerName() != workspace.Personal
		}
	}
	return false
}

// remotesInclude reports whether `git remote -v` output has a remote for
// owner/name, over https, ssh or a path, with or without .git.
func remotesInclude(remotes, repo string) bool {
	for _, line := range strings.Split(remotes, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		u := strings.TrimSuffix(strings.TrimSuffix(f[1], "/"), ".git")
		if strings.HasSuffix(u, "/"+repo) || strings.HasSuffix(u, ":"+repo) {
			return true
		}
	}
	return false
}

// orgCardOf is the organisation Issue card whose hand runs worktree name of
// plugin (a hand plugin) in workspace ws: an organisation bot's, or a
// member's own bot's while the card lasts (orgissues.go).
func (a *App) orgCardOf(plugin, ws, name string) (board.Card, bool) {
	home, bot, ok := splitHandPlugin(plugin)
	if !ok || !isOrgBot(bot) && !a.orgIssueHand(plugin, ws) {
		return board.Card{}, false
	}
	a.hands.mu.Lock()
	a.handsLoad()
	var cards []string
	for id, h := range a.hands.hosted {
		if h.Home != home || h.BotID != bot {
			continue
		}
		for _, e := range h.Executors {
			if e.WorkspaceID != ws {
				continue
			}
			if g, ok := a.grantFor(plugin, e.SessionID); ok && g.Worktree == name {
				cards = append(cards, id)
				break
			}
		}
	}
	a.hands.mu.Unlock()
	for _, id := range cards {
		if c, err := a.homeCardGet(id); err == nil && c.Project != nil && (isOrgBot(bot) || a.memberIssueCard(c) && c.WorkspaceID == ws) {
			return c, true
		}
	}
	return board.Card{}, false
}

// leadSession is the coding task's lead executor session of worktree name:
// the conversation the delivery's approvals and artifacts belong to.
func (a *App) leadSession(plugin, ws, name string) string {
	a.loadGrants()
	a.grantsMu.Lock()
	defer a.grantsMu.Unlock()
	for _, g := range a.grants {
		if g.Plugin == plugin && g.Workspace == ws && g.Worktree == name && strings.HasSuffix(g.Session, "-owner") {
			return g.Session
		}
	}
	return ""
}

// orgDeliveryParams is onCodeDelivery's request.
type orgDeliveryParams struct {
	Op          string         `json:"op"` // fetch | publish | status | review
	WorkspaceID string         `json:"workspaceId"`
	Worktree    string         `json:"worktree"` // the worktree's folder
	Branch      string         `json:"branch"`   // its local branch
	Head        string         `json:"head,omitempty"`
	Update      bool           `json:"update,omitempty"`
	Title       string         `json:"title,omitempty"`
	Body        string         `json:"body,omitempty"`
	Action      string         `json:"action,omitempty"` // review: diff | merge | changes
	Text        string         `json:"text,omitempty"`   // review changes: what to change
	Project     *board.Project `json:"project"`
}

func (d *codeDelivery) orgPublish(ctx context.Context, plugin string, c board.Card, req sidecar.PublishRequest) (sidecar.PublishResult, error) {
	w, _, info, err := d.target(plugin, req.WorkspaceID, req.Worktree)
	if err != nil {
		return sidecar.PublishResult{}, err
	}
	owner := w.OwnerName()
	rec := map[string]any{"kind": "code.publish", "plugin": plugin, "workspace": req.WorkspaceID, "workspaceId": req.WorkspaceID, "worktree": req.Worktree,
		"update": req.Update, "authorization": req.Authorization, "via": owner, "project": c.Project.ProjectID, "issue": c.Project.IssueID,
		"generation": c.Project.Generation}
	lead := d.a.leadSession(plugin, req.WorkspaceID, req.Worktree)
	if lead != "" {
		if r, ok := d.a.Export.Lookup(req.WorkspaceID, lead, ""); ok {
			rec["sessionId"] = r.SessionID
		}
	}
	finish := func(out sidecar.PublishResult) (sidecar.PublishResult, error) {
		if out.OK {
			rec["outcome"], rec["remoteBranch"], rec["url"], rec["head"] = "pushed", out.RemoteBranch, out.URL, out.Head
		} else {
			rec["outcome"], rec["detail"] = "refused:"+out.Reason, out.Detail
		}
		d.decide(rec)
		d.a.exportDelivery(w, lead, req, out, c.Project)
		return out, nil
	}
	if req.Force {
		return finish(sidecar.PublishResult{Reason: "force", Detail: "宿主不强推"})
	}
	if !d.a.pluginHas(owner, codeDeliveryCap) {
		return finish(sidecar.PublishResult{Reason: "org", Detail: "认领这个组织工作区的插件 " + owner + " 不支持推送组织 Issue 的分支（code_delivery），请更新它"})
	}
	prev, published := d.published(plugin, req.WorkspaceID, req.Worktree)
	if req.Update && !published {
		return finish(sidecar.PublishResult{Reason: "not_published", Detail: "这个任务的分支还没推过，先交付再跟进"})
	}
	// Held across the push, as the personal path does: a commit landing
	// meanwhile would move the head the record names.
	d.a.wtMu.Lock()
	defer d.a.wtMu.Unlock()
	if err := d.takeBack(plugin, req.WorkspaceID, req.Worktree, info); err != nil {
		var off *worktree.OffBranchError
		if errors.As(err, &off) {
			return finish(sidecar.PublishResult{Reason: "off_branch", Detail: err.Error()})
		}
		return sidecar.PublishResult{}, err
	}
	head, err := worktree.Head(info)
	if err != nil {
		return sidecar.PublishResult{}, err
	}
	var out sidecar.PublishResult
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	err = d.a.Sidecars.CodeDelivery(cctx, owner, orgDeliveryParams{Op: "publish", WorkspaceID: req.WorkspaceID, Worktree: info.Path, Branch: info.Branch,
		Head: head, Update: req.Update, Title: req.Title, Body: req.Body, Project: c.Project}, &out)
	if err != nil {
		if errors.Is(err, sidecar.ErrNotRunning) {
			return finish(sidecar.PublishResult{Reason: "push_failed", Detail: "认领这个工作区的插件 " + owner + " 没在运行，没推送"})
		}
		return finish(sidecar.PublishResult{Reason: "push_failed", Detail: err.Error()})
	}
	if out.OK {
		if out.Head == "" {
			out.Head = head
		}
		next := publishedBranch{RemoteBranch: out.RemoteBranch, URL: prev.URL, Number: prev.Number, Head: out.Head, At: time.Now().UTC()}
		if err := d.record(plugin, req.WorkspaceID, req.Worktree, next); err != nil {
			d.a.pluginLog("host", "warn", "recording the published branch: "+err.Error())
		}
	}
	res, _ := finish(out)
	if out.OK {
		// Nothing polls an organisation Issue's pull request: a push is when
		// the conversation learns that Cloister claimed it, once (orgStatus).
		if _, err := d.orgStatus(ctx, plugin, c, sidecar.CommitRequest{WorkspaceID: req.WorkspaceID, Worktree: req.Worktree}); err != nil {
			d.a.pluginLog("host", "warn", "reading the Issue's delivery: "+err.Error())
		}
	}
	return res, nil
}

func (d *codeDelivery) orgStatus(ctx context.Context, plugin string, c board.Card, req sidecar.CommitRequest) (sidecar.PRStatus, error) {
	w, _, info, err := d.target(plugin, req.WorkspaceID, req.Worktree)
	if err != nil {
		return sidecar.PRStatus{}, err
	}
	none := sidecar.PRStatus{State: "none", Checks: []sidecar.PRCheck{}, Threads: []sidecar.PRThread{}}
	if _, ok := d.published(plugin, req.WorkspaceID, req.Worktree); !ok {
		return none, nil
	}
	owner := w.OwnerName()
	var out sidecar.PRStatus
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := d.a.Sidecars.CodeDelivery(cctx, owner, orgDeliveryParams{Op: "status", WorkspaceID: req.WorkspaceID, Worktree: info.Path, Branch: info.Branch,
		Project: c.Project}, &out); err != nil {
		return sidecar.PRStatus{}, fmt.Errorf("%s onCodeDelivery status: %w", owner, err)
	}
	if out.Checks == nil {
		out.Checks = []sidecar.PRCheck{}
	}
	if out.Threads == nil {
		out.Threads = []sidecar.PRThread{}
	}
	if out.URL != "" && out.State != "none" {
		prev, _ := d.published(plugin, req.WorkspaceID, req.Worktree)
		if prev.URL != out.URL {
			// The member opened the pull request: it is the conversation's artifact once.
			prev.URL = out.URL
			if err := d.record(plugin, req.WorkspaceID, req.Worktree, prev); err != nil {
				d.a.pluginLog("host", "warn", "recording the pull request: "+err.Error())
			}
			d.a.exportArtifact(w, d.a.leadSession(plugin, req.WorkspaceID, req.Worktree), map[string]any{"type": "artifact", "kind": "pr", "url": out.URL,
				"state": out.State, "head": out.Head, "branch": prev.RemoteBranch, "issue": c.Project.IssueID, "project": c.Project.ProjectID})
		}
	}
	return out, nil
}

// exportDelivery puts a push of an organisation Issue's branch into the lead
// executor's conversation: the approval it ran on (the start gate's click
// authorized it, 待拍板 2) and, when it went through, the pushed branch.
func (a *App) exportDelivery(w *workspace.Workspace, lead string, req sidecar.PublishRequest, out sidecar.PublishResult, p *board.Project) {
	if lead == "" {
		return
	}
	outcome := "allow"
	if !out.OK {
		outcome = "deny"
	}
	action := "推送到组织 Issue 的分支"
	if req.Update {
		action = "把修正推到同一分支"
	}
	reason := out.Detail
	if out.OK {
		reason = "推到 " + out.RemoteBranch
	}
	a.exportArtifact(w, lead, map[string]any{"type": "approval", "action": action, "tool": "worktree.publish", "reason": reason, "outcome": outcome,
		"answeredIn": "alcove", "device": a.Identity.ID, "authorization": req.Authorization})
	if out.OK {
		a.exportArtifact(w, lead, map[string]any{"type": "artifact", "kind": "pr", "state": "pushed", "branch": out.RemoteBranch, "head": out.Head,
			"url": out.URL, "issue": p.IssueID, "project": p.ProjectID})
	}
}

// exportArtifact appends one event to a conversation of an organisation
// workspace and tells the owner.
func (a *App) exportArtifact(w *workspace.Workspace, task string, ev map[string]any) {
	if task == "" || w.OwnerName() == workspace.Personal || !a.pluginHas(w.OwnerName(), sessionExportCap) {
		return
	}
	a.exportWrite(w.ID, w.OwnerName(), func() {
		rec, err := a.Export.AppendEvent(w.ID, task, ev, a.exportMeta(w.ID, task, ""))
		if err != nil {
			a.pluginLog("host", "warn", "session export: "+err.Error())
			return
		}
		reason := "turn"
		if ev["type"] == "approval" {
			reason = "approval"
		}
		a.notifySession(w.OwnerName(), rec, reason)
	})
}

// orgTaskLink is what a conversation's manifest says of the organisation
// Issue it ran (sessions.read): the card's Issue, and whether the session
// is the coding task's lead or one of its reviewers.
func (a *App) orgTaskLink(ws, task string) (map[string]any, bool) {
	a.loadGrants()
	a.grantsMu.Lock()
	var g TaskGrant
	found := false
	for _, x := range a.grants {
		if x.Workspace == ws && x.Session == task && x.Worktree != "" {
			g, found = x, true
			break
		}
	}
	a.grantsMu.Unlock()
	if !found {
		return nil, false
	}
	c, ok := a.orgCardOf(g.Plugin, ws, g.Worktree)
	if !ok {
		return nil, false
	}
	p := c.Project
	out := map[string]any{"project": p.ProjectID, "issue": p.IssueID, "card": c.ID, "kind": "code-owner"}
	if p.Generation > 0 {
		out["generation"] = p.Generation
	}
	if p.TicketID != "" {
		out["ticket"] = p.TicketID
	}
	if p.Repo != "" {
		out["repo"] = p.Repo
	}
	if i := strings.LastIndex(task, "-review-"); i > 0 {
		out["kind"] = "code-review"
	}
	return out, true
}

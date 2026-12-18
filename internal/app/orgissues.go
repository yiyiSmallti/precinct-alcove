package app

import (
	"slices"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// The member's own bots and the organisation's code Issues (ADR 0012
// design 8, with ADR 0011 C5). Design 8 keeps personal bots out of the
// organisation's workspaces; the policy's switch
// alcove_bots.member_bots_take_code_issues (default off) lets a member's
// own bot whose home is this device, and whose bot.json declares
// orgIssues.repos, take the organisation's code Issues of matching
// repositories here instead of the coding bot's organisation instance. It
// runs them as that instance does (a card naming the Issue, in the
// workspace holding the repository's clone, pushed through the owner
// plugin's code_delivery), with its own executors; the Issue's text,
// comments, code and task records reach its personal store and memory.
//
// Alcove decides: orgIssueBot gates each new card; the bot's executors
// start in the organisation workspace only for that card (handWorkspace),
// and run, take the gateway route and deliver there only while it holds
// such a card there (orgIssueHand). Turning the switch off takes no new
// card; the ones running finish. Such a card is never reassigned and gets
// no child card: the bot does the Issue itself and cannot hand it on to
// the coding bot.

// orgIssueRepos are the repository patterns of the organisation's code
// Issues b may take here: none unless the policy's switch is on, b is the
// member's own (made or imported here) and its home is this device.
func (a *App) orgIssueRepos(pol botPolicy, b bots.Bot) []string {
	if !pol.MemberIssues || b.OrgIssues == nil || b.Home != a.Identity.ID || b.Source != bots.SourceSelf && b.Source != bots.SourceImported {
		return nil
	}
	return slices.Clone(b.OrgIssues.Repos)
}

// orgIssueBot reports whether bot may be given a new card of the
// organisation's code Issue of repo (owner/name) here: the coding bot's
// organisation instance on a member device, or a member's own bot the
// policy lets take it whose orgIssues.repos names repo.
func (a *App) orgIssueBot(bot, repo string) bool {
	pol := a.botPolicy()
	switch {
	case !pol.Member || pol.Broken:
		return false
	case bot == OrgCodeID:
		return true
	case isOrgBot(bot):
		return false
	}
	b, err := a.Bots.Get(bot)
	return err == nil && bots.MatchRepo(a.orgIssueRepos(pol, b), repo)
}

// memberIssueCard reports whether c is a live organisation code Issue card
// of a member's own bot here: one the organisation's Index gave it
// (CreateOrgCard), not yet ended.
func (a *App) memberIssueCard(c board.Card) bool {
	return c.Project != nil && c.Origin == orgIndex && !isOrgBot(c.Assignee) && c.Assignee != bots.IndexID &&
		c.Home == a.Identity.ID && !c.Pending && !c.FromPeer && !board.Terminal(c.State) && c.WorkspaceID != ""
}

// holdsOrgIssue reports whether the member's own bot holds a live
// organisation code Issue card in workspace ws here.
func (a *App) holdsOrgIssue(bot, ws string) bool {
	if isOrgBot(bot) {
		return false
	}
	list, _ := a.Board.List()
	return slices.ContainsFunc(list, func(c board.Card) bool {
		return c.Assignee == bot && c.WorkspaceID == ws && a.memberIssueCard(c)
	})
}

// orgIssueHand reports whether plugin is a hand here that may work in the
// organisation workspace ws: the coding bot's organisation instance's, or
// that of a member's own bot while it holds a live code Issue card there.
func (a *App) orgIssueHand(plugin, ws string) bool {
	home, bot, ok := splitHandPlugin(plugin)
	if !ok || home != a.Identity.ID {
		return false
	}
	return bot == OrgCodeID || a.holdsOrgIssue(bot, ws)
}

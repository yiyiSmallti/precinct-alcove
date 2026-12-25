package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// An organisation's Issue reaches the person from several sides at once:
// the bot working it (its receipt, its card), the organisation's Index (its
// replies, 连廊's 请评审 and 需要修改) and the Index's row on the task panel.
// The person is notified of each step once, by whoever is closest to it: the
// bot whose card it is, else Index. The others still show in their
// conversations and on the panel; only their notification is left out.
//
// The words of Index cannot be told apart by step, so next to a bot's card
// they are told by time: what comes around a step the card told is that step
// again. What the card never tells (Index needing the person for something
// of its own) is notified after IssueHold.

const (
	// issueStart is how long after an Issue's receipt its start belongs to
	// it: Index's 已接单, 主 Bot's 开工, the card it became.
	issueStart = 10 * time.Minute
	// issueEcho is how long after a step its card told Index's words about
	// the Issue are about that step.
	issueEcho = 2 * time.Minute
	// issueBurst is the same between notices of Index's own, for an Issue
	// no bot's card tells of, and between a card and the panel asking the
	// person something. It is short: each may be a step of its own.
	issueBurst = 30 * time.Second
	// IssueHold is how long Index's words wait for the bot's card to tell
	// the step: 连廊 often speaks first, and the bot may have to wake.
	IssueHold = time.Minute
)

// issueTold is the last notification about an Issue: when, and of which
// step (sidecar.IssueReceived, mesh.IssueCard and the like, "" for Index's
// words).
type issueTold struct {
	at   time.Time
	step string
}

// IssueTold records that the person was notified about an Issue.
func (a *App) IssueTold(issue, step string) {
	if issue == "" {
		return
	}
	now := a.now()
	a.alerts.Lock()
	defer a.alerts.Unlock()
	for id, t := range a.alerts.issues {
		if now.Sub(t.at) > issueStart {
			delete(a.alerts.issues, id)
		}
	}
	if a.alerts.issues == nil {
		a.alerts.issues = map[string]issueTold{}
	}
	a.alerts.issues[issue] = issueTold{now, step}
}

// IssueHeard reports whether the person was already notified of what a
// message about an Issue says.
func (a *App) IssueHeard(ref sidecar.IssueRef) bool {
	a.alerts.Lock()
	last, ok := a.alerts.issues[ref.ID]
	a.alerts.Unlock()
	if !ok {
		return false
	}
	ago := a.now().Sub(last.at)
	switch {
	case ref.Step == sidecar.IssueReceived:
		return false // a new hand-out of the Issue
	case ref.Step == sidecar.IssueAccepted:
		return ago < issueStart
	case ref.Step == mesh.IssueAsk:
		return last.step == mesh.IssueCardAsk && ago < issueBurst
	case ref.Step == mesh.IssueCardAsk:
		return last.step == mesh.IssueAsk && ago < issueBurst
	case last.step == mesh.IssueCard, last.step == mesh.IssueCardAsk, last.step == mesh.IssueAsk:
		return ago < issueEcho
	}
	return last.step == "" && ago < issueBurst
}

// issueCard reports whether a card of one of the owner's bots here works on
// the Issue: that card tells its steps.
func (a *App) issueCard(issue string) bool {
	if a.Board == nil || issue == "" {
		return false
	}
	cards, _ := a.Board.List()
	for _, c := range cards {
		if c.Project != nil && c.Project.IssueID == issue && !isOrgBot(c.Assignee) && !board.Terminal(c.State) {
			return true
		}
	}
	return false
}

// PanelIssue is the id of the organisation's Issue a task of plugin's on the
// panel is, and the step it tells when it waits on the person: the one its
// plugin names, else that of the card here that is the row or works the same
// Ticket (a plugin from before IssueRef); "" for any other task.
func (a *App) PanelIssue(plugin string, t sidecar.PanelTask) (issue, ask string) {
	if t.Issue != nil && t.Issue.ID != "" {
		return t.Issue.ID, mesh.IssueAsk
	}
	if a.Board == nil {
		return "", ""
	}
	cards, _ := a.Board.List()
	for _, c := range cards {
		switch {
		case c.Project == nil:
		case plugin == BoardPlugin && c.ID == t.ID:
			return c.Project.IssueID, mesh.IssueCardAsk
		case plugin != BoardPlugin && c.Project.TicketID != "" && c.Project.TicketID == t.ID:
			return c.Project.IssueID, mesh.IssueAsk
		}
	}
	return "", ""
}

// alertCard tells how a card of one of the owner's bots went from state
// before (alertTransition). A card an organisation's Issue became, with
// nothing to ask, is not news after the Issue's receipt.
func (a *App) alertCard(c board.Card, before string) {
	al, ok := transitionAlert(BoardPlugin, c.ID, before, c.State)
	if !ok {
		return
	}
	if c.Project != nil {
		al.Issue, al.IssueStep = c.Project.IssueID, mesh.IssueCard
		step := ""
		switch al.Kind {
		case mesh.AlertStarted:
			step = sidecar.IssueAccepted
		case mesh.AlertQuestion:
			step, al.IssueStep = mesh.IssueCardAsk, mesh.IssueCardAsk
		}
		if step != "" && a.IssueHeard(sidecar.IssueRef{ID: al.Issue, Step: step}) {
			return
		}
	}
	a.sendAlert(al)
}

// alertPanel tells how a plugin's task on the panel went from state before
// (alertTransition). The row of an Issue a bot's card works on tells only
// what waits on the person's click: its plan before there is a card, a push
// that failed.
func (a *App) alertPanel(plugin string, t sidecar.PanelTask, before string) {
	al, ok := transitionAlert(plugin, t.ID, before, t.State)
	if !ok {
		return
	}
	if issue, ask := a.PanelIssue(plugin, t); issue != "" {
		al.Issue = issue
		if al.Kind == mesh.AlertQuestion && len(t.Actions) > 0 {
			al.IssueStep = ask
		}
		if a.IssueHeard(sidecar.IssueRef{ID: al.Issue, Step: al.IssueStep}) || (al.IssueStep == "" && a.issueCard(al.Issue)) {
			return
		}
	}
	a.sendAlert(al)
}

// alertBotPost tells of a new line name's bot wrote in its conversation.
func (a *App) alertBotPost(bot, name, id string, issue *sidecar.IssueRef) {
	if a.cardStartNotice(bot, id) {
		return // the card told that it is at work
	}
	al := mesh.TaskAlert{Message: fmt.Sprintf(tx("%s发来新消息"), name), Push: "助手发来新消息", Bot: bot}
	if issue != nil && issue.ID != "" {
		if a.IssueHeard(*issue) {
			return
		}
		al.Issue, al.IssueStep = issue.ID, issue.Step
		if issue.Step == sidecar.IssueReceived {
			al.Message = fmt.Sprintf(tx("%s接到组织的新 Issue"), name)
			al.Push = "助手接到组织的新 Issue"
		}
		if issue.Title != "" {
			al.Title = name + " · " + clipText(issue.Title, 120)
		}
	}
	a.sendAlert(al)
}

// cardStartNotice reports whether message id of bot's conversation is the
// daily plugin's notice that an executor of one of its cards started
// (task-started-<run>).
func (a *App) cardStartNotice(bot, id string) bool {
	run, ok := strings.CutPrefix(id, "task-started-")
	if !ok || run == "" || a.Board == nil {
		return false
	}
	cards, _ := a.Board.List()
	for _, c := range cards {
		if c.Assignee != bot || c.Hand == nil {
			continue
		}
		for _, e := range c.Hand.Executors {
			if strings.HasPrefix(e.SessionID, "task-") && strings.HasSuffix(e.SessionID, "-"+run) {
				return true
			}
		}
	}
	return false
}

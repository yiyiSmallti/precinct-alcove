package app

import (
	"errors"
	"slices"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// A bot's page shows what the bot says of itself in its bot.json: what it
// is for, where it lives, who carries its work out, the skills and the
// plugins it uses, and its triggers. Only a bot whose home is this device
// has its bot.json here; a bot on a paired device is what its snapshot says
// and nothing more.

// BotProfile is a bot as its own page reads it.
type BotProfile struct {
	// Signature is the one line it gives of itself; HomeName is where it
	// lives.
	Signature string
	HomeName  string
	// Runtime is the executor it thinks with (brain.runtime), Executors the
	// ones its hands may use; both are "" when it declares none.
	Runtime   string
	Executors []string
	// Skills it brought and the plugins whose tools it uses.
	Skills  []string
	Plugins []string
	// Triggers are its ways of getting work, chat and card among them.
	Triggers []bots.Trigger
	// OrgIssues are the repositories of the organisation's code Issues its
	// bot.json asks to take (orgIssues.repos); OrgIssuesOn is whether the
	// organisation's policy lets it take them here now.
	OrgIssues   []string
	OrgIssuesOn bool
	// CanAutomate is set on a bot whose triggers this device may change:
	// its bot.json is here.
	CanAutomate bool
}

// BotProfile reads a bot's own page out of its bot.json. It reports false
// for a bot this device holds no folder of (Index, a paired device's bot).
func (a *App) BotProfile(id string) (BotProfile, bool) {
	if a.Bots == nil || id == bots.IndexID {
		return BotProfile{}, false
	}
	b, err := a.Bots.Get(id)
	if err != nil {
		return BotProfile{}, false
	}
	var orgIssues []string
	if b.OrgIssues != nil {
		orgIssues = append([]string{}, b.OrgIssues.Repos...)
	}
	return BotProfile{
		OrgIssues:   orgIssues,
		OrgIssuesOn: a.orgIssueRepos(a.botPolicy(), b) != nil,
		Signature:   b.Signature,
		HomeName:    a.Identity.Device,
		Runtime:     b.Brain.Runtime,
		Executors:   append([]string{}, b.Hands.Executors...),
		Skills:      append([]string{}, b.Skills...),
		Plugins:     append([]string{}, b.Requires.Plugins...),
		Triggers:    append([]bots.Trigger{}, b.Triggers...),
		CanAutomate: true,
	}, true
}

// AddBotTrigger adds a trigger to a bot whose bot.json is here, and writes
// it back: what a bot page's 给它加自动化 does until the 自动化 page (its own
// change) takes the job over.
func (a *App) AddBotTrigger(id string, tr bots.Trigger) (bots.Bot, error) {
	if a.Bots == nil || id == bots.IndexID {
		return bots.Bot{}, errors.New("这个 bot 的触发器不在本机")
	}
	b, err := a.Bots.Get(id)
	if err != nil {
		return bots.Bot{}, err
	}
	d := b.Def
	d.Triggers = append(append([]bots.Trigger{}, d.Triggers...), tr)
	return a.PutBot(d, "")
}

// SetBotExecutors sets which executors the hands of a bot whose bot.json is
// here may use (hands.executors), and writes it back: what ticking them on
// a bot's page does.
func (a *App) SetBotExecutors(id string, kinds []string) (bots.Bot, error) {
	if a.Bots == nil || id == bots.IndexID {
		return bots.Bot{}, errors.New("这个 bot 的设定不在本机")
	}
	b, err := a.Bots.Get(id)
	if err != nil {
		return bots.Bot{}, err
	}
	d := b.Def
	d.Hands.Executors = nil
	for _, k := range kinds {
		if k != "" && !slices.Contains(d.Hands.Executors, k) {
			d.Hands.Executors = append(d.Hands.Executors, k)
		}
	}
	return a.PutBot(d, "")
}

// SetBotAssignee changes one contact in permissions.assign. The brain gets
// local personal contacts by ID. A stale grant can always be removed.
func (a *App) SetBotAssignee(id, target string, allow bool) (bots.Bot, error) {
	if a.Bots == nil || id == bots.IndexID || isOrgBot(id) {
		return bots.Bot{}, errors.New("这个 bot 的设定不在本机")
	}
	b, err := a.Bots.Get(id)
	if err != nil {
		return bots.Bot{}, err
	}
	if allow {
		if target == id || target == bots.IndexID || isOrgBot(target) || target == "*" {
			return bots.Bot{}, errors.New("只能添加本机的其他个人 Bot")
		}
		if other, ok := a.localBot(target); !ok || other.Home != a.Identity.ID || other.Source == bots.SourceOrg {
			return bots.Bot{}, errors.New("这个 Bot 在本机不可用")
		}
		if b.CanAssign(target) {
			return b, nil
		}
		b.Permissions.Assign = append(b.Permissions.Assign, target)
	} else {
		b.Permissions.Assign = slices.DeleteFunc(b.Permissions.Assign, func(k string) bool { return k == target })
	}
	return a.PutBot(b.Def, "")
}

package app

// The 自动化 page: every bot's schedule triggers in one list. A schedule
// trigger is a bot.json entry (bots.Trigger with Kind "schedule"): it makes
// one card for its bot at each due time, and the bot's brain runs that card
// with the bot's skills, tools and credentials. Index has no bot folder, so
// her triggers live beside the board, in board/automations.json.
//
// What the page needs from the runs is the last few cards a trigger made:
// their state says whether the run got anywhere, and the note a failed card
// carries says why.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// autoRuns is how many of a trigger's last runs the page shows.
const autoRuns = 7

// Automation is one trigger as the page lists it.
type Automation struct {
	ID   string `json:"id"`
	Bot  string `json:"bot"`
	Name string `json:"name"`
	// BotName is the bot's name as its contact shows it; BotHome is where
	// that bot lives, for its picture.
	BotName string `json:"botName"`
	BotHome string `json:"botHome"`
	Prompt  string `json:"prompt"`
	// Workspace is the workspace a run works in ("" lets the bot pick);
	// WorkspaceName is its name, when it is still there.
	Workspace     string `json:"workspace,omitempty"`
	WorkspaceName string `json:"workspaceName,omitempty"`
	Cron          string `json:"cron"`
	TZ            string `json:"tz,omitempty"`
	Paused        bool   `json:"paused,omitempty"`
	// Next and Last are the next time it fires and the last time it made a
	// card; zero when neither is known.
	Next time.Time `json:"next,omitzero"`
	Last time.Time `json:"last,omitzero"`
	// Runs are its last runs, oldest first, at most autoRuns.
	Runs []AutoRun `json:"runs,omitempty"`
	// Failed is the newest run that failed, while it waits on the owner.
	Failed *AutoRun `json:"failed,omitempty"`
}

// AutoRun is one time a trigger made a card.
type AutoRun struct {
	CardID string    `json:"cardId"`
	At     time.Time `json:"at"`
	State  string    `json:"state"`
	OK     bool      `json:"ok"`
	// Remark is how far the run got and why it stopped (a failed card's
	// note or question).
	Remark string `json:"remark,omitempty"`
}

// AutomationInput is a form's answer: which bot, what to do, when, where.
type AutomationInput struct {
	// ID is the trigger being edited; "" makes a new one.
	ID        string
	Bot       string
	Name      string
	Prompt    string
	Workspace string
	Cron      string
	TZ        string
	Paused    bool
}

// ErrNoSuchAutomation is an edit of a trigger that is no longer there.
var ErrNoSuchAutomation = errors.New("这条自动化不在了")

// automationsPath is where the triggers of bots without a folder (Index)
// are kept.
func (a *App) automationsPath() string {
	return filepath.Join(a.Layout.Root, "board", "automations.json")
}

// folderlessTriggers reads the triggers of every bot that has no folder.
func (a *App) folderlessTriggers() map[string][]bots.Trigger {
	out := map[string][]bots.Trigger{}
	_ = fsutil.ReadJSON(a.automationsPath(), &out)
	return out
}

// folderless is whether the bot keeps no triggers file of its own.
func folderlessBot(id string) bool { return id == bots.IndexID }

// setFolderlessTriggers writes one folderless bot's triggers (none removes
// its entry).
func (a *App) setFolderlessTriggers(bot string, trs []bots.Trigger) error {
	all := a.folderlessTriggers()
	if len(trs) == 0 {
		delete(all, bot)
	} else {
		all[bot] = trs
	}
	if err := os.MkdirAll(filepath.Dir(a.automationsPath()), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSON(a.automationsPath(), all, 0o600)
}

// botTriggers are a bot's triggers, wherever they are kept.
func (a *App) botTriggers(bot string) ([]bots.Trigger, error) {
	if folderlessBot(bot) {
		return a.folderlessTriggers()[bot], nil
	}
	b, err := a.Bots.Get(bot)
	if err != nil {
		return nil, bots.ErrNotFound
	}
	return b.Triggers, nil
}

// setBotTriggers writes a bot's triggers back where they came from.
func (a *App) setBotTriggers(bot string, trs []bots.Trigger) error {
	if folderlessBot(bot) {
		return a.setFolderlessTriggers(bot, trs)
	}
	b, err := a.Bots.Get(bot)
	if err != nil {
		return bots.ErrNotFound
	}
	d := b.Def
	d.Triggers = trs
	// The SOUL stays as it is: Put only writes the one it is given.
	if _, err := a.Bots.Put(d, ""); err != nil {
		return err
	}
	return nil
}

// ScheduleTriggers are a bot's schedule triggers as they are kept, for the
// page and its checks.
func (a *App) ScheduleTriggers(bot string) ([]bots.Trigger, error) {
	if bot == "" {
		return nil, bots.ErrNotFound
	}
	trs, err := a.botTriggers(bot)
	if err != nil {
		return nil, err
	}
	var out []bots.Trigger
	for _, tr := range trs {
		if tr.Kind == "schedule" {
			out = append(out, tr)
		}
	}
	return out, nil
}

// scheduleTriggers are a bot's schedule triggers only, as the page lists them.
func (a *App) scheduleTriggers(bot string) []bots.Trigger {
	all, err := a.botTriggers(bot)
	if err != nil {
		return nil
	}
	var out []bots.Trigger
	for _, tr := range all {
		if tr.Kind == "schedule" {
			out = append(out, tr)
		}
	}
	return out
}

// automationBots are the bots the page may hand a trigger to: the owner's
// own bots here, and Index. An organisation's bots are left out: their
// definition belongs to the organisation.
func (a *App) automationBots() []Contact {
	var out []Contact
	for _, c := range a.Contacts() {
		if isOrgBot(c.ID) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// Automations lists every bot's schedule triggers with their last runs, the
// ones needing attention first (a failure, then the paused), each group by
// bot and name.
func (a *App) Automations() []Automation {
	list := a.automationBots()
	wsName := map[string]string{}
	if a.Workspaces != nil {
		if list, err := a.Workspaces.All(); err == nil {
			for _, w := range list {
				wsName[w.ID] = w.Name
			}
		}
	}
	now := a.now()
	runs := a.scheduleRuns()
	var out []Automation
	for _, b := range list {
		for i, tr := range a.scheduleTriggers(b.ID) {
			at := Automation{ID: triggerID(b.ID, tr, i), Bot: b.ID, BotName: b.Name, BotHome: b.Home,
				Name: tr.Card, Prompt: tr.Prompt, Workspace: tr.Workspace, Cron: tr.Cron, TZ: tr.TZ, Paused: tr.Paused}
			at.WorkspaceName = wsName[at.Workspace]
			if cr, err := bots.ParseCron(tr.Cron, tr.TZ); err == nil && !at.Paused {
				at.Next = cr.Next(now)
			}
			for _, c := range runs[b.ID] {
				if !cardOfTrigger(c, at.ID, at.Name) {
					continue
				}
				r := AutoRun{CardID: c.ID, At: c.CreatedAt, State: c.State, OK: c.State == board.Done, Remark: runRemark(c)}
				at.Runs = append(at.Runs, r)
			}
			if n := len(at.Runs); n > autoRuns {
				at.Runs = at.Runs[n-autoRuns:]
			}
			for j := len(at.Runs) - 1; j >= 0; j-- {
				if at.Runs[j].State == board.Failed {
					f := at.Runs[j]
					at.Failed = &f
					break
				}
			}
			if n := len(at.Runs); n > 0 {
				at.Last = at.Runs[n-1].At
			}
			out = append(out, at)
		}
	}
	return out
}

// triggerID is a trigger's id: its own, or one derived from the bot and its
// place in the list for a trigger made before the page existed.
func triggerID(bot string, tr bots.Trigger, i int) string {
	if tr.ID != "" {
		return tr.ID
	}
	return fmt.Sprintf("%s#%d", bot, i)
}

// cardOfTrigger is whether a card is one of the trigger's runs: run cards
// carry the trigger's id, and the cards of a trigger made before the page
// existed are told by their title, which was the trigger's name too.
func cardOfTrigger(c board.Card, id, name string) bool {
	if c.Origin != "schedule" {
		return false
	}
	if c.Automation != "" {
		return c.Automation == id
	}
	return name != "" && c.Title == name
}

// scheduleRuns are the local cards a schedule trigger made, by bot, oldest
// first.
func (a *App) scheduleRuns() map[string][]board.Card {
	out := map[string][]board.Card{}
	for _, c := range a.allLocalCards() {
		if c.Origin != "schedule" || c.Pending {
			continue
		}
		out[c.Assignee] = append(out[c.Assignee], c)
	}
	for _, list := range out {
		sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	}
	return out
}

// runRemark is why a run stopped where it did, in the bot's own words when
// there are any.
func runRemark(c board.Card) string {
	switch {
	case c.Note != "":
		return c.Note
	case c.Question != "":
		return c.Question
	case c.State == board.Cancelled:
		return "被取消了"
	case c.State == board.Failed:
		return "没跑成，任务里没有留下原因"
	}
	return ""
}

// SaveAutomation writes an automation to its bot's triggers: one new, or the
// one the input names, changed. The schedule is checked first, so a rule
// that would fire too often is refused with the interval still allowed.
func (a *App) SaveAutomation(in AutomationInput) (Automation, error) {
	in.Bot = strings.TrimSpace(in.Bot)
	in.Prompt = strings.TrimSpace(in.Prompt)
	in.Name = strings.TrimSpace(in.Name)
	if in.Bot == "" {
		return Automation{}, errors.New("先选交给哪个 bot")
	}
	if !foundBot(a.automationBots(), in.Bot) {
		return Automation{}, fmt.Errorf("bot %q 不在本机", in.Bot)
	}
	if in.Prompt == "" {
		return Automation{}, errors.New("写一句要它做什么")
	}
	if in.Name == "" {
		in.Name = autoName(in.Prompt)
	}
	cron := strings.TrimSpace(in.Cron)
	tz := strings.TrimSpace(in.TZ)
	if cron == "" {
		return Automation{}, errors.New("还没选什么时候跑")
	}
	if _, err := bots.ParseCron(cron, tz); err != nil {
		return Automation{}, scheduleError(err, cron)
	}
	if err := a.checkWorkspace(in.Workspace); err != nil {
		return Automation{}, err
	}
	trs, err := a.botTriggers(in.Bot)
	if err != nil {
		return Automation{}, err
	}
	next := bots.Trigger{Kind: "schedule", ID: in.ID, Cron: cron, TZ: tz, Card: in.Name,
		Prompt: in.Prompt, Workspace: in.Workspace, Paused: in.Paused}
	if next.ID == "" {
		next.ID = board.NewID()
	}
	replaced := false
	for i, tr := range trs {
		if tr.Kind != "schedule" {
			continue
		}
		if triggerID(in.Bot, tr, scheduleIndex(trs, i)) != next.ID {
			continue
		}
		trs[i], replaced = next, true
		break
	}
	if !replaced {
		if in.ID != "" {
			return Automation{}, ErrNoSuchAutomation
		}
		trs = append(trs, next)
	}
	if err := a.setBotTriggers(in.Bot, trs); err != nil {
		return Automation{}, err
	}
	a.botsChanged()
	for _, at := range a.Automations() {
		if at.ID == next.ID && at.Bot == in.Bot {
			return at, nil
		}
	}
	return Automation{Bot: in.Bot, ID: next.ID, Name: next.Card, Prompt: next.Prompt, Cron: cron, TZ: tz, Paused: in.Paused}, nil
}

// scheduleIndex is the place of the i-th trigger among the schedule ones.
func scheduleIndex(trs []bots.Trigger, i int) int {
	n := 0
	for j := 0; j < i; j++ {
		if trs[j].Kind == "schedule" {
			n++
		}
	}
	return n
}

// foundBot reports whether id is one of the contacts.
func foundBot(list []Contact, id string) bool {
	for _, c := range list {
		if c.ID == id {
			return true
		}
	}
	return false
}

// autoName is the name the page gives an automation the owner did not name:
// the first line of what it does, at most 24 runes.
func autoName(prompt string) string {
	line := strings.TrimSpace(strings.SplitN(prompt, "\n", 2)[0])
	line = strings.TrimSuffix(line, "。")
	r := []rune(line)
	if len(r) > 24 {
		line = string(r[:24])
	}
	if line == "" {
		return "自动化"
	}
	return line
}

// checkWorkspace refuses a workspace that is no longer there.
func (a *App) checkWorkspace(id string) error {
	if id == "" || a.Workspaces == nil {
		return nil
	}
	if _, err := a.Workspaces.Find(id); err != nil {
		return errors.New("这个工作区已经不在列表里了，换一个")
	}
	return nil
}

// scheduleError says in the owner's words why a rule was refused: too
// often, most of the time.
func scheduleError(err error, spec string) error {
	if strings.Contains(err.Error(), "the densest allowed") {
		return fmt.Errorf("太密了：%s 跑得比每 %d 分钟一次还勤，改慢一点", spec, int(bots.MinInterval.Minutes()))
	}
	return fmt.Errorf("时间规则看不懂：%s", strings.TrimPrefix(err.Error(), "cron \""+spec+"\": "))
}

// SetAutomationPaused turns one automation's schedule on or off.
func (a *App) SetAutomationPaused(bot, id string, paused bool) error {
	trs, err := a.botTriggers(bot)
	if err != nil {
		return err
	}
	changed := false
	for i, tr := range trs {
		if tr.Kind != "schedule" || triggerID(bot, tr, scheduleIndex(trs, i)) != id {
			continue
		}
		trs[i].Paused, changed = paused, true
		break
	}
	if !changed {
		return ErrNoSuchAutomation
	}
	if err := a.setBotTriggers(bot, trs); err != nil {
		return err
	}
	a.botsChanged()
	return nil
}

// RemoveAutomation deletes one automation from its bot's triggers; the
// cards it already made stay.
func (a *App) RemoveAutomation(bot, id string) error {
	trs, err := a.botTriggers(bot)
	if err != nil {
		return err
	}
	var out []bots.Trigger
	removed := false
	for i, tr := range trs {
		if tr.Kind == "schedule" && triggerID(bot, tr, scheduleIndex(trs, i)) == id {
			removed = true
			continue
		}
		out = append(out, tr)
	}
	if !removed {
		return ErrNoSuchAutomation
	}
	if err := a.setBotTriggers(bot, out); err != nil {
		return err
	}
	a.botsChanged()
	return nil
}

// TryAutomation runs an automation once now: the card it would have made at
// its next time, given to the bot straight away, so the owner can watch the
// first run before keeping the schedule. An empty ID is a form not saved
// yet: the run's card says so in its body, and stands apart from the
// schedule's runs.
func (a *App) TryAutomation(ctx context.Context, in AutomationInput) (board.Card, error) {
	in.Bot = strings.TrimSpace(in.Bot)
	in.Prompt = strings.TrimSpace(in.Prompt)
	in.Name = strings.TrimSpace(in.Name)
	if in.Bot == "" {
		return board.Card{}, errors.New("先选交给哪个 bot")
	}
	defer a.useBot(in.Bot)()
	if !foundBot(a.automationBots(), in.Bot) {
		return board.Card{}, fmt.Errorf("bot %q 不在本机", in.Bot)
	}
	if in.Prompt == "" {
		return board.Card{}, errors.New("写一句要它做什么")
	}
	if in.Name == "" {
		in.Name = autoName(in.Prompt)
	}
	if err := a.checkWorkspace(in.Workspace); err != nil {
		return board.Card{}, err
	}
	tr := bots.Trigger{Kind: "schedule", ID: in.ID, Cron: in.Cron, TZ: in.TZ, Card: in.Name, Prompt: in.Prompt, Workspace: in.Workspace}
	c := scheduleCard(in.Bot, tr, "试跑一次")
	return a.storeCard(ctx, c)
}

// scheduleCard is the card a trigger makes when it fires: the bot's own, in
// the workspace it names, carrying what to do.
func scheduleCard(bot string, tr bots.Trigger, when string) board.Card {
	body := tr.Prompt
	note := "定时触发：" + tr.Cron
	if tr.TZ != "" {
		note += " " + tr.TZ
	}
	if when != "" {
		note += "，" + when
	}
	if body == "" {
		body = note
	} else {
		body += "\n\n" + note
	}
	return board.Card{
		ID: board.NewID(), Title: tr.Card, Assignee: bot, Home: "", Origin: "schedule",
		State: board.Queued, Depth: 1, Device: "auto", Body: body,
		WorkspaceID: tr.Workspace, Automation: tr.ID,
	}
}

// indexTriggers are Index's schedule triggers, for the pump: she has no bot
// folder, so hers are kept beside the board.
func (a *App) indexTriggers() []bots.Trigger { return a.folderlessTriggers()[bots.IndexID] }

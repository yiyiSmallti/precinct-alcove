package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// LocalAgentAvatarPrefix marks a bot.json Avatar that renders the catalog
// agent's logo on desktop and mobile (e.g. "agent:claude").
const LocalAgentAvatarPrefix = "agent:"

// SyncLocalAgentBots registers every detected local coding agent as a bot
// contact on this device (SourceLocalAgent), and removes any previously
// registered local-agent bot whose CLI is no longer installed. Non-local-agent
// bots (first-party, self, imported, org) with the same ID are never modified
// or removed. Existing local-agent bots keep any user customizations.
func (a *App) SyncLocalAgentBots(installed []agents.Agent) (bool, error) {
	if a.Bots == nil {
		return false, nil
	}
	want := make(map[string]agents.Agent, len(installed))
	for _, ag := range installed {
		if ag.ID == "" || ag.ID == bots.IndexID {
			continue
		}
		want[ag.ID] = ag
	}

	changed := false
	for _, ag := range installed {
		if ag.ID == "" || ag.ID == bots.IndexID {
			continue
		}
		_, err := a.Bots.Get(ag.ID)
		if err == nil {
			// Already exists (either local-agent with user customizations or a
			// user/first-party bot with the same ID): leave untouched.
			continue
		}
		if !errors.Is(err, bots.ErrNotFound) {
			continue
		}
		def, soul := localAgentBotDef(ag, a.Identity.ID)
		if _, err := a.Bots.Put(def, soul); err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("register local agent bot %s: %v", ag.ID, err))
			continue
		}
		changed = true
	}

	existing, err := a.Bots.List()
	if err != nil {
		return changed, err
	}
	for _, b := range existing {
		if b.Source != bots.SourceLocalAgent {
			continue
		}
		if _, ok := want[b.ID]; ok {
			continue
		}
		// Disabling a CLI or changing its path is reversible. Keep its
		// customized contact and history even when detection omits it.
		if pref, err := a.AgentSettings().Read(b.ID); err != nil || pref.Disabled || pref.Path != "" {
			continue
		}
		if err := a.Bots.Remove(b.ID, false); err != nil && !errors.Is(err, bots.ErrNotFound) {
			a.pluginLog("host", "warn", fmt.Sprintf("remove uninstalled local agent bot %s: %v", b.ID, err))
			continue
		}
		changed = true
	}

	if changed {
		a.registryChanged()
	}
	return changed, nil
}

// detectLocalAgentBots runs local agent detection in the background and syncs
// the discovered agents into the bot registry.
func (a *App) detectLocalAgentBots(ctx context.Context) {
	detect := a.cfg.LocalAgentDetector
	if detect == nil {
		detect = func(ctx context.Context) []agents.Agent {
			return agents.ConfiguredInstalled(ctx, a.AgentSettings().List())
		}
	}
	installed := detect(ctx)
	if ctx.Err() != nil {
		return
	}
	if _, err := a.SyncLocalAgentBots(installed); err != nil {
		a.pluginLog("host", "warn", "sync local agent bots: "+err.Error())
	}
}

func localAgentBotDef(ag agents.Agent, home string) (bots.Def, string) {
	title := strings.TrimSpace(ag.Title)
	if title == "" {
		title = ag.ID
	}
	sig := "本机 " + title
	if v := strings.TrimSpace(ag.Vendor); v != "" {
		sig = fmt.Sprintf("本机 %s（%s）", title, v)
	}
	var executors []string
	switch ag.ID {
	case termsess.Claude:
		executors = []string{"claude-code"}
	case termsess.Codex:
		executors = []string{"codex"}
	}
	def := bots.Def{
		ID:        ag.ID,
		Version:   1,
		Name:      title,
		Avatar:    LocalAgentAvatarPrefix + ag.ID,
		Signature: sig,
		Source:    bots.SourceLocalAgent,
		Home:      home,
		Brain: bots.Brain{
			Runtime:    "index",
			Credential: "default",
			Model:      "default",
		},
		Tools: []string{"web_search", "web_fetch", "memory_*", "card_*", "code_task"},
		Triggers: []bots.Trigger{
			{Kind: "chat"},
			{Kind: "card"},
		},
		Hands: bots.Hands{
			Sandbox:     false,
			Executors:   executors,
			Devices:     "home",
			Workspaces:  "ask",
			Concurrency: 1,
		},
	}
	soul := fmt.Sprintf("---\nname: %s\n---\n\n你是 {{name}}，用户本机已安装的本地 Agent（命令行 `%s`）。\n\n- 说话简洁直接，优先帮助用户在本机完成开发、排查与自动化任务。\n- 接活前确认目标和工作目录，不清楚的地方先问一句。\n", title, ag.ID)
	return def, soul
}

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
)

// DiscoverExternalAgents scans standard locations under the user's home
// directory (~/.openclaw, ~/.hermes, ~/.claude/agents) and returns external
// agent candidates with non-colliding suggested bot IDs.
func (a *App) DiscoverExternalAgents() []bots.ExternalCandidate {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return a.DiscoverExternalAgentsIn(home)
}

// DiscoverExternalAgentsIn scans homeDir for external agent configurations.
func (a *App) DiscoverExternalAgentsIn(homeDir string) []bots.ExternalCandidate {
	cands := bots.DiscoverExternalAgents(homeDir)
	return a.dedupeCandidateIDs(cands)
}

// InspectExternalAgentPath parses a user-picked file or directory (OpenClaw,
// Hermes, Claude Code, generic agent folder/file, or .alcovebot) into import
// candidates.
func (a *App) InspectExternalAgentPath(target string) ([]bots.ExternalCandidate, error) {
	cands, err := bots.ParseExternalPath(target)
	if err != nil {
		return nil, err
	}
	return a.dedupeCandidateIDs(cands), nil
}

// InspectExternalAgentText parses pasted configuration text into import
// candidates.
func (a *App) InspectExternalAgentText(text, hintName string) ([]bots.ExternalCandidate, error) {
	cands, err := bots.ParseExternalText(text, hintName)
	if err != nil {
		return nil, err
	}
	return a.dedupeCandidateIDs(cands), nil
}

// ExternalImportOptions controls optional inheritance when importing an
// external agent (OpenClaw, Hermes, etc.).
type ExternalImportOptions struct {
	InheritMemory   bool
	InheritChannels bool
}

// ImportExternalAgent converts cand (with the owner's chosen id, name and
// signature) into an Alcove bot package, stages it under bots/.imports/<id>/,
// runs the standard safety check, stages any inherited memory and channel
// credentials, and returns the add-contact confirmation page for
// ConfirmBotImport.
func (a *App) ImportExternalAgent(ctx context.Context, cand bots.ExternalCandidate, id, name, signature string) (bots.Page, error) {
	return a.ImportExternalAgentWithOpts(ctx, cand, id, name, signature, ExternalImportOptions{
		InheritMemory:   true,
		InheritChannels: true,
	})
}

// ImportExternalAgentWithOptions is ImportExternalAgent with explicit control
// over whether existing memory files from the external agent are inherited.
func (a *App) ImportExternalAgentWithOptions(ctx context.Context, cand bots.ExternalCandidate, id, name, signature string, inheritMemory bool) (bots.Page, error) {
	return a.ImportExternalAgentWithOpts(ctx, cand, id, name, signature, ExternalImportOptions{
		InheritMemory:   inheritMemory,
		InheritChannels: true,
	})
}

// ImportExternalAgentWithOpts stages an external agent candidate with explicit
// memory and channel inheritance options.
func (a *App) ImportExternalAgentWithOpts(ctx context.Context, cand bots.ExternalCandidate, id, name, signature string, opts ExternalImportOptions) (bots.Page, error) {
	pol := a.botPolicy()
	switch {
	case pol.Broken:
		return bots.Page{}, errors.New("组织策略读不出来，先不导入 bot")
	case !pol.Import:
		return bots.Page{}, errors.New("组织策略不允许导入 bot（alcove_bots.import: deny）")
	}
	p, err := bots.FinalizeCandidate(cand, id, name, signature)
	if err != nil {
		return bots.Page{}, err
	}
	if p.Def.Source == bots.SourceFirstParty || slices.Contains(firstPartyIDs, p.Def.ID) {
		return bots.Page{}, fmt.Errorf("「%s」是随 Alcove 带的 bot，不能导入", p.Def.Name)
	}
	if cur, err := a.Bots.Get(p.Def.ID); err == nil {
		return bots.Page{}, fmt.Errorf("联系人里已经有「%s」（%s），请换一个 ID 或先删掉它再导入", cur.SoulName, cur.ID)
	}
	unlock, err := a.lockDraft(importKey + p.Def.ID)
	if err != nil {
		return bots.Page{}, err
	}
	defer unlock()

	origin := cand.KindLabel
	if cand.SourcePath != "" {
		origin = fmt.Sprintf("%s（%s）", cand.KindLabel, filepath.Base(cand.SourcePath))
	}
	st, err := a.imports.Stage(p, bots.SourceImported, origin, a.now())
	if err != nil {
		return bots.Page{}, err
	}
	check := a.imports.Check(st.ID, a.installedPlugins(), false, nil)
	st.Check = &check
	if err := a.imports.SaveState(st); err != nil {
		return bots.Page{}, err
	}
	if opts.InheritMemory && !cand.Memory.Empty() {
		if err := bots.SaveStagedMemory(a.imports.Dir(st.ID), cand.Memory); err != nil {
			return bots.Page{}, err
		}
	}
	if a.cfg.Secrets != nil {
		key := stagedChannelsSecretKey(st.ID)
		if opts.InheritChannels && len(cand.Channels) > 0 {
			raw, err := json.Marshal(cand.Channels)
			if err != nil {
				return bots.Page{}, err
			}
			if err := a.cfg.Secrets.Set(key, raw); err != nil {
				return bots.Page{}, fmt.Errorf("暂存通道凭据失败：%w", err)
			}
		} else {
			_ = a.cfg.Secrets.Delete(key)
		}
	}
	a.botsChanged()
	return a.sharedPage(a.imports, importKey, st, nil)
}

func stagedChannelsSecretKey(draftID string) string {
	return "imports/" + draftID + "/channels"
}

// BotChannelSecretKey is the Keychain key used to vault credentials of a
// channel platform (such as WeCom) that Alcove does not yet run as a native
// long-connection connector.
func BotChannelSecretKey(botID, platform string) string {
	return "bots/" + botID + "/channel/" + platform
}

func (a *App) applyStagedChannels(botID, draftID string) {
	if a.cfg.Secrets == nil {
		return
	}
	key := stagedChannelsSecretKey(draftID)
	raw, err := a.cfg.Secrets.Get(key)
	if err != nil || len(raw) == 0 {
		return
	}
	defer func() { _ = a.cfg.Secrets.Delete(key) }()

	var channels []bots.ImportedChannel
	if err := json.Unmarshal(raw, &channels); err != nil {
		a.pluginLog("host", "warn", fmt.Sprintf("解析暂存通道凭据失败（%s）：%v", botID, err))
		return
	}

	for _, ch := range channels {
		if ch.Native && a.ChatLinks.Manager != nil {
			cfg := connectors.Config{
				Platform: ch.Platform,
				Bot:      botID,
				AppID:    ch.AppID,
				Lark:     ch.Lark,
				Enabled:  ch.Enabled,
			}
			if ch.Owner != "" {
				cfg.Owner = ch.Owner
				cfg.Allow = ch.Allow
			}
			keys := connectors.Keys{Token: ch.Token, Aux: ch.Aux}
			if _, err := a.ChatLinks.Save(cfg, keys); err != nil {
				// If enabled account clashes with an existing connector, save disabled
				// so the credential is still preserved for the owner.
				if cfg.Enabled {
					cfg.Enabled = false
					if _, err2 := a.ChatLinks.Save(cfg, keys); err2 == nil {
						a.pluginLog("host", "info", fmt.Sprintf("通道 %s（%s）与已有连接冲突，已以停用状态保存", ch.Label, botID))
						continue
					}
				}
				a.pluginLog("host", "warn", fmt.Sprintf("导入通道 %s（%s）失败：%v", ch.Label, botID, err))
			}
			continue
		}

		// Non-native platforms (e.g. WeCom): vault credentials securely in Keychain.
		bundle, err := json.Marshal(ch)
		if err != nil {
			continue
		}
		if err := a.cfg.Secrets.Set(BotChannelSecretKey(botID, ch.Platform), bundle); err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("保存 %s 凭据到钥匙串失败（%s）：%v", ch.Label, botID, err))
		}
	}
}

func (a *App) dedupeCandidateIDs(cands []bots.ExternalCandidate) []bots.ExternalCandidate {
	taken := map[string]bool{bots.IndexID: true}
	for _, id := range firstPartyIDs {
		taken[id] = true
	}
	if a.Bots != nil {
		if existing, err := a.Bots.List(); err == nil {
			for _, b := range existing {
				taken[b.ID] = true
			}
		}
	}
	for i := range cands {
		base := strings.TrimSpace(cands[i].SuggestedID)
		if base == "" {
			base = cands[i].Name
		}
		uid := bots.UniqueBotID(base, taken)
		cands[i].SuggestedID = uid
		taken[uid] = true
	}
	return cands
}

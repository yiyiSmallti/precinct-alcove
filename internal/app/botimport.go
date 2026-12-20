package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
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

// ImportExternalAgent converts cand (with the owner's chosen id, name and
// signature) into an Alcove bot package, stages it under bots/.imports/<id>/,
// runs the standard safety check, stages any inherited memory, and returns the
// add-contact confirmation page for ConfirmBotImport.
func (a *App) ImportExternalAgent(ctx context.Context, cand bots.ExternalCandidate, id, name, signature string) (bots.Page, error) {
	return a.ImportExternalAgentWithOptions(ctx, cand, id, name, signature, true)
}

// ImportExternalAgentWithOptions is ImportExternalAgent with explicit control
// over whether existing memory files from the external agent are inherited.
func (a *App) ImportExternalAgentWithOptions(ctx context.Context, cand bots.ExternalCandidate, id, name, signature string, inheritMemory bool) (bots.Page, error) {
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
	if inheritMemory && !cand.Memory.Empty() {
		if err := bots.SaveStagedMemory(a.imports.Dir(st.ID), cand.Memory); err != nil {
			return bots.Page{}, err
		}
	}
	a.botsChanged()
	return a.sharedPage(a.imports, importKey, st, nil)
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

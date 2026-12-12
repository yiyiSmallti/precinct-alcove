package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// A bot's own model (ADR 0012): the owner picks, in the bot's conversation,
// which of this device's models its brain runs on. The pick is this
// device's, like the credentials it names, so only a bot whose home is here
// has one; the organisation's bots run on the organisation's route.

// BotModelOf is the model picked for a bot whose home is here; ok is false
// when it runs on the default.
func (a *App) BotModelOf(id string) (BotModel, bool) {
	s, err := a.Settings()
	if err != nil {
		return BotModel{}, false
	}
	m, ok := s.Bots.Models[id]
	return m, ok && m.Credential != ""
}

// BotRoute is the credential and model a bot's brain runs on now: its own
// pick while that credential is still there, else the default.
func (a *App) BotRoute(id string) (credentials.Credential, string, error) {
	var pick *BotModel
	if m, ok := a.BotModelOf(id); ok {
		pick = &m
	}
	cred, model, err := a.botRoute(pick)
	if err != nil {
		return credentials.Credential{}, "", err
	}
	cr, err := a.Creds.Get(cred)
	return cr, model, err
}

// SetBotModel picks the model of a bot whose home is here; nil goes back to
// the default. An idle brain restarts on it at once, a busy one before the
// owner's next message (refreshBotRuntime).
func (a *App) SetBotModel(id string, m *BotModel) error {
	if isOrgBot(id) {
		return errors.New("组织的 bot 用组织指定的模型")
	}
	if _, ok := a.localBot(id); !ok {
		return fmt.Errorf("「%s」不在这台设备上，模型要在它所在的设备上选", id)
	}
	if m != nil {
		cr, err := a.Creds.Get(m.Credential)
		if err != nil {
			return fmt.Errorf("没有这个模型服务：%w", err)
		}
		// A custom service serves the one model it is set to
		// (ALCOVE_CUSTOM_MODEL); another of its list cannot be run.
		if m.Model != "" && !slices.Contains(BotModelChoices(cr), m.Model) {
			return fmt.Errorf("「%s」没有启用模型 %s", cr.Label, m.Model)
		}
	}
	s, err := a.Settings()
	if err != nil {
		return err
	}
	if m == nil {
		delete(s.Bots.Models, id)
	} else {
		if s.Bots.Models == nil {
			s.Bots.Models = map[string]BotModel{}
		}
		s.Bots.Models[id] = *m
	}
	if err := a.SaveSettings(s); err != nil {
		return err
	}
	a.refreshBotRuntime(id)
	a.botsChanged()
	return nil
}

// BotModelChoices are the models a bot can run on with cr: those enabled,
// or for a custom service the one it is set to.
func BotModelChoices(cr credentials.Credential) []string {
	if cr.Provider == credentials.Custom {
		return []string{credentials.ModelOf(cr)}
	}
	return credentials.EnabledModels(cr)
}

// usableBotModel is a bot's pick as a launch can use it: nil without one or
// when its credential is gone, without the model when the credential no
// longer offers it (a custom service serves only the one it is set to).
func (a *App) usableBotModel(m *BotModel) *BotModel {
	if m == nil || m.Credential == "" || a.Creds == nil {
		return nil
	}
	cr, err := a.Creds.Get(m.Credential)
	if err != nil {
		return nil
	}
	out := *m
	if cr.Provider == credentials.Custom || !slices.Contains(credentials.EnabledModels(cr), out.Model) {
		out.Model = ""
	}
	return &out
}

// botRoute is the credential and model a launch with pick runs on, as
// launchWith chooses them.
func (a *App) botRoute(pick *BotModel) (string, string, error) {
	s, err := a.Settings()
	if err != nil {
		return "", "", err
	}
	id := s.DefaultCredential
	bm := a.usableBotModel(pick)
	if bm != nil {
		id = bm.Credential
	}
	if id == "" {
		list, err := a.Creds.List()
		if err != nil {
			return "", "", err
		}
		if len(list) == 0 {
			return "", "", errors.New("add a model API credential first")
		}
		id = list[0].ID
	}
	cr, err := a.Creds.Get(id)
	if err != nil {
		return "", "", err
	}
	model := credentials.ModelOf(cr)
	if bm != nil && bm.Model != "" {
		model = bm.Model
	}
	return id, model, nil
}

// botModelForDir is the pick of the bot whose folder dir is, for a runtime
// a plugin starts there; nil for any other directory.
func (a *App) botModelForDir(dir string) *BotModel {
	if a.Bots == nil {
		return nil
	}
	s, err := a.Settings()
	if err != nil || len(s.Bots.Models) == 0 {
		return nil
	}
	list, err := a.Bots.List()
	if err != nil {
		return nil
	}
	dir = filepath.Clean(dir)
	for _, b := range list {
		if b.Dir == "" || filepath.Clean(b.Dir) != dir {
			continue
		}
		if m, ok := s.Bots.Models[b.ID]; ok && m.Credential != "" {
			return &m
		}
	}
	return nil
}

// refreshBotRuntime stops a bot's idle brain runtime that runs on another
// model than the one picked now; its plugin starts it again on the next
// prompt. A busy one is left to finish its turn.
func (a *App) refreshBotRuntime(id string) {
	if a.Runtimes == nil || isOrgBot(id) {
		return
	}
	b, ok := a.localBot(id)
	if !ok || b.Dir == "" {
		return
	}
	var pick *BotModel
	if m, ok := a.BotModelOf(id); ok {
		pick = &m
	}
	cred, model, err := a.botRoute(pick)
	if err != nil {
		return
	}
	dir := filepath.Clean(b.Dir)
	for _, info := range a.Runtimes.List() {
		if filepath.Clean(info.Cwd) != dir || info.Worktree != "" {
			continue
		}
		p := a.Runtimes.ByID(info.ID)
		if p == nil || p.Spec.Owner != "" || (p.Spec.Credential == cred && p.Spec.Model == model) {
			continue
		}
		if p.Busy() || p.Held() {
			// Its turn goes on on the old model; it restarts once idle
			// (botLiveEvent).
			a.botLive.mu.Lock()
			if a.botLive.stale == nil {
				a.botLive.stale = map[string]string{}
			}
			a.botLive.stale[info.ID] = id
			a.botLive.mu.Unlock()
			continue
		}
		_ = a.Runtimes.Stop(info.Key)
	}
}

// staleIdle restarts a bot's brain runtime that was busy when its model
// changed, once it has gone idle.
func (a *App) staleIdle(runtimeID string) {
	a.botLive.mu.Lock()
	bot, ok := a.botLive.stale[runtimeID]
	if ok {
		delete(a.botLive.stale, runtimeID)
	}
	a.botLive.mu.Unlock()
	if !ok {
		return
	}
	// The idle notice comes before the process counts itself idle.
	go func() {
		for range 50 {
			if p := a.Runtimes.ByID(runtimeID); p == nil || !p.Busy() {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		a.refreshBotRuntime(bot)
	}()
}

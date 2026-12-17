package app

import "github.com/yiyiSmallti/precinct-alcove/internal/agents"

func (a *App) AgentSettings() agents.Settings {
	s := agents.Settings{Root: a.Layout.Root}
	if a.Creds != nil {
		s.Secrets = a.Creds.Secrets
	}
	return s
}

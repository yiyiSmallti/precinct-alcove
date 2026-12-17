package app

import (
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
)

// task41State holds the project secrets and artifact stores.
type task41State struct {
	ProjectSecrets *projectsecrets.Store
	SecretResolver *projectsecrets.Resolver
	Artifacts      *artifacts.Store
}

func (a *App) initTask41() {
	a.ProjectSecrets = projectsecrets.NewStore(a.Layout.Root, a.cfg.Secrets)
	a.SecretResolver = projectsecrets.NewResolver(projectsecrets.Options{Secrets: a.cfg.Secrets})
	a.Artifacts = artifacts.NewStore(a.Layout.Root, a.cfg.Secrets)
	a.Artifacts.Now = func() time.Time { return time.Now().UTC() }
	a.Artifacts.Redact = a.RedactProjectSecrets
}

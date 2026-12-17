package app

import (
	"context"
	"errors"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
)

// ArchiveArtifact stores agent output in the artifact library.
func (a *App) ArchiveArtifact(in artifacts.AddInput) (artifacts.Artifact, bool, error) {
	a.rememberProjectSecrets(in.WorkspaceID)
	return a.Artifacts.Add(in)
}

// ListArtifacts returns every archived artifact, newest first.
func (a *App) ListArtifacts() ([]artifacts.Artifact, error) {
	return a.Artifacts.List()
}

// GetArtifact returns one artifact.
func (a *App) GetArtifact(id string) (artifacts.Artifact, bool, error) {
	return a.Artifacts.Get(id)
}

// ArtifactVersionContent reads a version's source.
func (a *App) ArtifactVersionContent(id string, n int) ([]byte, error) {
	a2, ok, err := a.Artifacts.Get(id)
	if ok {
		a.rememberProjectSecrets(a2.WorkspaceID)
	}
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &artifacts.Error{Msg: "成果不存在"}
	}
	return a.Artifacts.VersionContent(a2, n)
}

// ArtifactPreviewFile writes the standalone preview HTML and returns its path.
func (a *App) ArtifactPreviewFile(id string, n int) (string, error) {
	if a2, ok, err := a.Artifacts.Get(id); err == nil && ok {
		a.rememberProjectSecrets(a2.WorkspaceID)
	}
	return a.Artifacts.EnsurePreviewFile(id, n)
}

// ExportArtifact returns a safe single-file name and its rendered HTML.
func (a *App) ExportArtifact(id string, n int) (string, []byte, error) {
	if a2, ok, err := a.Artifacts.Get(id); err == nil && ok {
		a.rememberProjectSecrets(a2.WorkspaceID)
	}
	return a.Artifacts.ExportFile(id, n)
}

// DeleteArtifact removes a local artifact and all versions. If any remote
// copies are still published, it retracts them first; when a retraction
// fails the artifact stays so the remote copy is not orphaned.
func (a *App) DeleteArtifact(id string) error {
	a2, ok, err := a.Artifacts.Get(id)
	if err != nil {
		return err
	}
	if !ok {
		return &artifacts.Error{Msg: "成果不存在"}
	}
	a.rememberProjectSecrets(a2.WorkspaceID)
	if len(a2.Publications) > 0 {
		if err := a.Artifacts.RetractAll(context.Background(), id); err != nil {
			return err
		}
	}
	return a.Artifacts.Delete(id)
}

// DeleteArtifactLocalOnly removes the local artifact while keeping any
// remote copies published (for example after S3 credentials changed and the
// old object can no longer be retracted). The UI confirms this explicitly
// and tells the user the online address stays reachable.
func (a *App) DeleteArtifactLocalOnly(id string) error {
	a2, ok, err := a.Artifacts.Get(id)
	if err != nil {
		return err
	}
	if !ok {
		return &artifacts.Error{Msg: "成果不存在"}
	}
	a.rememberProjectSecrets(a2.WorkspaceID)
	return a.Artifacts.DeleteLocalOnly(id)
}

// ArtifactPublishConfig reads the publishing target without credentials.
func (a *App) ArtifactPublishConfig() (artifacts.PublishConfig, error) {
	return a.Artifacts.PublishConfig()
}

// SaveArtifactPublishConfig stores the publishing target; credentials go to
// the system credential store.
func (a *App) SaveArtifactPublishConfig(cfg artifacts.PublishConfig, s3Secret, gistToken string) error {
	return a.Artifacts.SavePublishConfig(cfg, s3Secret, gistToken)
}

// ClearArtifactPublishConfig turns publishing off and deletes stored tokens.
func (a *App) ClearArtifactPublishConfig() error {
	return a.Artifacts.ClearPublishConfig()
}

// PublishArtifact publishes version n to the configured target.
func (a *App) PublishArtifact(ctx context.Context, id string, n int) (artifacts.Publication, error) {
	return a.PublishArtifactTo(ctx, id, n, "")
}

// PublishArtifactTo publishes only if the configured target still matches
// expectedTarget.
func (a *App) PublishArtifactTo(ctx context.Context, id string, n int, expectedTarget string) (artifacts.Publication, error) {
	if st, err := a.Settings(); err != nil {
		return artifacts.Publication{}, err
	} else if st.More.PublishOff {
		return artifacts.Publication{}, errors.New("发布成果已在设置里关闭")
	}
	if a2, ok, err := a.Artifacts.Get(id); err == nil && ok {
		a.rememberProjectSecrets(a2.WorkspaceID)
	}
	return a.Artifacts.PublishTo(ctx, id, n, expectedTarget)
}

// RetractArtifact deletes every live remote copy for target.
func (a *App) RetractArtifact(ctx context.Context, id, target string) error {
	if a2, ok, err := a.Artifacts.Get(id); err == nil && ok {
		a.rememberProjectSecrets(a2.WorkspaceID)
	}
	return a.Artifacts.Retract(ctx, id, target)
}

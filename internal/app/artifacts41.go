package app

import (
	"context"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
)

// ArchiveArtifact stores agent output in the artifact library.
func (a *App) ArchiveArtifact(in artifacts.AddInput) (artifacts.Artifact, bool, error) {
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
	return a.Artifacts.EnsurePreviewFile(id, n)
}

// ExportArtifact returns a safe single-file name and its rendered HTML.
func (a *App) ExportArtifact(id string, n int) (string, []byte, error) {
	return a.Artifacts.ExportFile(id, n)
}

// DeleteArtifact removes a local artifact and all versions.
func (a *App) DeleteArtifact(id string) error {
	return a.Artifacts.Delete(id)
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
	return a.Artifacts.Publish(ctx, id, n)
}

// RetractArtifact deletes the live remote copy for target.
func (a *App) RetractArtifact(ctx context.Context, id, target string) error {
	return a.Artifacts.Retract(ctx, id, target)
}

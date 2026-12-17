package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
)

func newTask41App(t *testing.T) (*App, *memSecrets) {
	t.Helper()
	sec := &memSecrets{m: map[string][]byte{}}
	a, err := New(Config{DataDir: t.TempDir(), Secrets: sec, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	return a, sec
}

func TestProjectSecretsLaunchInjectionAndRedaction(t *testing.T) {
	a, secrets := newTask41App(t)
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveProjectSecret(w.ID, projectsecrets.Entry{
		Name: "api_token", Provider: projectsecrets.ProviderVault, Required: true, Description: "API",
	}, "project-secret-value"); err != nil {
		t.Fatal(err)
	}
	list, err := a.ListProjectSecrets(w.ID)
	if err != nil || len(list) != 1 || list[0].Name != "API_TOKEN" || !list[0].HasValue {
		t.Fatalf("ListProjectSecrets = %+v err=%v", list, err)
	}
	res, err := a.ResolveProjectSecrets(context.Background(), w.ID, projectsecrets.StageRuntime, false)
	if err != nil || !res.Ready || res.Env["API_TOKEN"] != "project-secret-value" {
		t.Fatalf("ResolveProjectSecrets = %+v err=%v", res, err)
	}
	env, tuning, err := a.projectSecretLaunch(context.Background(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(env) != 1 || env[0] != "API_TOKEN=project-secret-value" || !strings.Contains(tuning, "project-secrets:") {
		t.Fatalf("launch env = %v tuning = %q", env, tuning)
	}
	// Redaction covers in-memory logs, persisted transcripts and exports.
	redacted := a.RedactProjectSecrets("calling API with project-secret-value")
	if strings.Contains(redacted, "project-secret-value") || !strings.Contains(redacted, "«secret:API_TOKEN»") {
		t.Errorf("RedactProjectSecrets = %q", redacted)
	}
	stored := a.RedactForStorage(map[string]any{"nested": map[string]any{"token": "project-secret-value"}})
	raw, ok := stored.(json.RawMessage)
	if !ok {
		t.Fatalf("RedactForStorage returned %T", stored)
	}
	if strings.Contains(string(raw), "project-secret-value") || !json.Valid(raw) {
		t.Errorf("RedactForStorage = %s", raw)
	}
	pairs := a.knownSecrets()
	found := false
	for _, p := range pairs {
		if p.Name == "API_TOKEN" && p.Value == "project-secret-value" {
			found = true
		}
	}
	if !found {
		t.Errorf("knownSecrets missing project secret: %+v", pairs)
	}
	diagSecrets, err := a.secretValues()
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, v := range diagSecrets {
		if string(v) == "project-secret-value" {
			found = true
		}
	}
	if !found {
		t.Error("secretValues missing the project vault literal")
	}

	// Terminal launch gets the same env, and a required failure blocks launch.
	termEnv, err := a.TerminalProjectEnv(context.Background(), w.ID)
	if err != nil || len(termEnv) != 1 || termEnv[0] != "API_TOKEN=project-secret-value" {
		t.Fatalf("TerminalProjectEnv = %v err=%v", termEnv, err)
	}
	// A required declaration whose value vanished blocks launch.
	if err := secrets.Delete(projectsecrets.SecretKey(w.ID, "API_TOKEN")); err != nil {
		t.Fatal(err)
	}
	a.SecretResolver.Invalidate(w.ID)
	if _, _, err := a.projectSecretLaunch(context.Background(), w.ID); err == nil {
		t.Error("launch should fail when a required secret cannot be resolved")
	}

	// Deleting the declaration removes it and lets launch proceed with no env.
	if err := a.DeleteProjectSecret(w.ID, "API_TOKEN"); err != nil {
		t.Fatal(err)
	}
	if env, _, err := a.projectSecretLaunch(context.Background(), w.ID); err != nil || len(env) != 0 {
		t.Errorf("launch after deleting the declaration = %v, err=%v", env, err)
	}
}

func TestProjectSecretsExportDiagnosticsRedactsValues(t *testing.T) {
	a, _ := newTask41App(t)
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveProjectSecret(w.ID, projectsecrets.Entry{Name: "TOKEN", Provider: projectsecrets.ProviderVault, Required: true}, "diag-secret-value-1234"); err != nil {
		t.Fatal(err)
	}
	// Put the secret in a log file directly, as a runtime might.
	if err := os.MkdirAll(a.Layout.Logs(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Layout.Logs(), "plugins.log"), []byte("token=diag-secret-value-1234\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := a.ExportDiagnostics(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		if bytes.Contains(b, []byte("diag-secret-value-1234")) {
			t.Errorf("diagnostics file %s leaked the project secret", f.Name)
		}
	}
}

func TestArtifactAppMethods(t *testing.T) {
	a, _ := newTask41App(t)
	art, changed, err := a.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "ws1", TaskID: "chat-1", SourceKey: "k", Title: "报告", Kind: artifacts.KindMarkdown, Content: []byte("# 标题"),
	})
	if err != nil || !changed || art.ID == "" {
		t.Fatalf("ArchiveArtifact = %+v changed=%v err=%v", art, changed, err)
	}
	list, err := a.ListArtifacts()
	if err != nil || len(list) != 1 || list[0].ID != art.ID {
		t.Fatalf("ListArtifacts = %+v err=%v", list, err)
	}
	if got, ok, err := a.GetArtifact(art.ID); err != nil || !ok || got.ID != art.ID {
		t.Fatalf("GetArtifact = %+v ok=%v err=%v", got, ok, err)
	}
	if b, err := a.ArtifactVersionContent(art.ID, 1); err != nil || string(b) != "# 标题" {
		t.Fatalf("ArtifactVersionContent = %q err=%v", b, err)
	}
	name, data, err := a.ExportArtifact(art.ID, 1)
	if err != nil || name != "报告.html" || !strings.Contains(string(data), "<h1>标题</h1>") {
		t.Fatalf("ExportArtifact = %q %s err=%v", name, data, err)
	}
	cfg, err := a.ArtifactPublishConfig()
	if err != nil || cfg.Target != artifacts.TargetNone {
		t.Fatalf("default ArtifactPublishConfig = %+v err=%v", cfg, err)
	}
	if err := a.SaveArtifactPublishConfig(artifacts.PublishConfig{
		Target: artifacts.TargetS3,
		S3:     artifacts.S3Config{Endpoint: "https://s3.example.test", Bucket: "b", AccessKeyID: "AKIA"},
	}, "secret-value", ""); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := a.ArtifactPublishConfig(); !cfg.HasS3Secret || cfg.Target != artifacts.TargetS3 {
		t.Errorf("saved config = %+v", cfg)
	}
	if err := a.ClearArtifactPublishConfig(); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteArtifact(art.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := a.ListArtifacts(); len(list) != 0 {
		t.Errorf("ListArtifacts after delete = %+v", list)
	}
}

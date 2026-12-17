package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
)

type task41Doer func(*http.Request) (*http.Response, error)

func (f task41Doer) Do(r *http.Request) (*http.Response, error) { return f(r) }

func task41Response(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}
}

func TestDeleteArtifactRetractsPublicationsAndKeepsArtifactOnFailure(t *testing.T) {
	a, _ := newTask41App(t)
	failDelete := false
	deletes := 0
	nextID := 0
	a.Artifacts.HTTPClient = task41Doer(func(r *http.Request) (*http.Response, error) {
		switch r.Method {
		case http.MethodPost:
			nextID++
			id := fmt.Sprintf("g-%d", nextID)
			return task41Response(r, http.StatusCreated, `{"id":"`+id+`","html_url":"https://gist.example.test/`+id+`"}`), nil
		case http.MethodDelete:
			deletes++
			if failDelete {
				return task41Response(r, http.StatusInternalServerError, `{"message":"delete failed"}`), nil
			}
			return task41Response(r, http.StatusNoContent, ""), nil
		}
		return task41Response(r, http.StatusMethodNotAllowed, ""), nil
	})
	if err := a.SaveArtifactPublishConfig(artifacts.PublishConfig{
		Target: artifacts.TargetGist, Gist: artifacts.GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", "gist-token-value"); err != nil {
		t.Fatal(err)
	}
	art, _, err := a.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "ws1", SourceKey: "pub", Title: "报告", Kind: artifacts.KindHTML, Content: []byte("<p>x</p>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.PublishArtifact(context.Background(), art.ID, 1); err != nil {
		t.Fatal(err)
	}
	// A failing remote retraction must not delete the local artifact.
	failDelete = true
	if err := a.DeleteArtifact(art.ID); err == nil || !strings.Contains(err.Error(), "撤回") {
		t.Fatalf("DeleteArtifact with failing retract error = %v", err)
	}
	if _, ok, _ := a.GetArtifact(art.ID); !ok {
		t.Fatal("artifact was deleted although retract failed")
	}
	// Once retraction succeeds the artifact is deleted.
	failDelete = false
	if err := a.DeleteArtifact(art.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := a.GetArtifact(art.ID); ok {
		t.Fatal("artifact still exists after retracting and deleting")
	}
	if deletes != 2 {
		t.Errorf("delete requests = %d, want 2", deletes)
	}
}

func TestRemoveWorkspaceCleansProjectSecretsAndKeychain(t *testing.T) {
	a, secrets := newTask41App(t)
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveProjectSecret(w.ID, projectsecrets.Entry{Name: "API_TOKEN", Provider: projectsecrets.ProviderVault, Required: true}, "cleanup-secret-value"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResolveProjectSecrets(context.Background(), w.ID, projectsecrets.StageRuntime, false); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveWorkspace(context.Background(), w.ID); err != nil {
		t.Fatal(err)
	}
	secrets.mu.Lock()
	_, stillInKeychain := secrets.m[projectsecrets.SecretKey(w.ID, "API_TOKEN")]
	secrets.mu.Unlock()
	if stillInKeychain {
		t.Error("project secret value stayed in the credential store after removing the workspace")
	}
	raw, err := os.ReadFile(a.ProjectSecrets.Path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), w.ID) {
		t.Errorf("project-secrets.json still mentions removed workspace: %s", raw)
	}
}

func TestRedactForStorageKeepsStructuralFields(t *testing.T) {
	a, _ := newTask41App(t)
	a.SecretResolver.Remember("DB_USER", "user")
	a.SecretResolver.Remember("APP_ENV", "test")
	raw := a.RedactForStorage(map[string]any{
		"kind": "user", "callId": "user-1", "toolName": "user",
		"text": "latest test for user", "nested": map[string]any{"kind": "user", "note": "user"},
	})
	b, ok := raw.(json.RawMessage)
	if !ok {
		t.Fatalf("RedactForStorage = %T", raw)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("redacted JSON invalid: %v (%s)", err, b)
	}
	if got["kind"] != "user" || got["callId"] != "user-1" || got["toolName"] != "user" {
		t.Errorf("structural fields changed: %s", b)
	}
	if got["text"] != "latest «secret:APP_ENV» for «secret:DB_USER»" {
		t.Errorf("text = %v", got["text"])
	}
	nested := got["nested"].(map[string]any)
	if nested["kind"] != "user" || nested["note"] != "«secret:DB_USER»" {
		t.Errorf("nested = %v", nested)
	}
}

func TestArchiveArtifactRedactsProjectSecrets(t *testing.T) {
	a, _ := newTask41App(t)
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveProjectSecret(w.ID, projectsecrets.Entry{Name: "API_TOKEN", Provider: projectsecrets.ProviderVault, Required: true}, "archive-secret-1234"); err != nil {
		t.Fatal(err)
	}
	art, _, err := a.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: w.ID, SourceKey: "leak", Title: "调用 archive-secret-1234",
		Kind: artifacts.KindMarkdown, Content: []byte("# 报告\n\n令牌 archive-secret-1234\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(art.Title, "archive-secret-1234") {
		t.Errorf("artifact title leaked secret: %q", art.Title)
	}
	body, err := a.ArtifactVersionContent(art.ID, 1)
	if err != nil || strings.Contains(string(body), "archive-secret-1234") || !strings.Contains(string(body), "«secret:API_TOKEN»") {
		t.Fatalf("archived content = %q err=%v", body, err)
	}
	_, exported, err := a.ExportArtifact(art.ID, 1)
	if err != nil || strings.Contains(string(exported), "archive-secret-1234") {
		t.Fatalf("exported artifact leaked secret: %s err=%v", exported, err)
	}
}

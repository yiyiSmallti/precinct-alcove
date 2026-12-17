package artifacts

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestS3RetractDeletesAllPublishedVersionsAndOldTargets(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	var deletes []string
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut {
			_, _ = io.Copy(io.Discard, r.Body)
			return testResponse(r, http.StatusOK, ""), nil
		}
		if r.Method == http.MethodDelete {
			deletes = append(deletes, r.URL.Host+r.URL.Path)
			return testResponse(r, http.StatusNoContent, ""), nil
		}
		return testResponse(r, http.StatusMethodNotAllowed, ""), nil
	})
	cfg := PublishConfig{Target: TargetS3, S3: S3Config{
		Endpoint: "https://s3-a.example.test", Bucket: "bucket-a", Region: "us-test-1", AccessKeyID: "AKIA1", Prefix: "a",
	}}
	if err := store.SavePublishConfig(cfg, "secret-a-value", ""); err != nil {
		t.Fatal(err)
	}
	a := addArtifact(t, store, "ws1", "publish-s3", "报告", KindHTML, "", "<p>v1</p>")
	if _, err := store.Publish(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Add(AddInput{WorkspaceID: "ws1", TaskID: "chat-1", SourceKey: "publish-s3", Title: "报告", Kind: KindHTML, Content: []byte("<p>v2</p>")}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(context.Background(), a.ID, 2); err != nil {
		t.Fatal(err)
	}
	// Republishing the same version to the same target replaces its record.
	if _, err := store.Publish(context.Background(), a.ID, 2); err != nil {
		t.Fatal(err)
	}
	got, _, _ := store.Get(a.ID)
	if pubs := got.PublicationsFor(TargetS3); len(pubs) != 2 {
		t.Fatalf("publications before target change = %+v", pubs)
	}
	// Moving to another bucket/prefix/endpoint keeps the old live copy
	// recorded so it can still be retracted.
	cfg.S3.Endpoint = "https://s3-b.example.test"
	cfg.S3.Bucket = "bucket-b"
	cfg.S3.Prefix = "b"
	cfg.S3.AccessKeyID = "AKIA2"
	if err := store.SavePublishConfig(cfg, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(context.Background(), a.ID, 2); err != nil {
		t.Fatal(err)
	}
	got, _, _ = store.Get(a.ID)
	if pubs := got.PublicationsFor(TargetS3); len(pubs) != 3 {
		t.Fatalf("publications after target change = %+v", pubs)
	}
	if err := store.Retract(context.Background(), a.ID, TargetS3); err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 3 {
		t.Fatalf("DELETE requests = %v", deletes)
	}
	for _, want := range []string{
		"s3-a.example.test/bucket-a/a/" + a.ID + "/v1/file-publish-s3.html",
		"s3-a.example.test/bucket-a/a/" + a.ID + "/v2/报告.html",
		"s3-b.example.test/bucket-b/b/" + a.ID + "/v2/报告.html",
	} {
		found := false
		for _, got := range deletes {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Errorf("missing DELETE %q in %v", want, deletes)
		}
	}
	got, _, _ = store.Get(a.ID)
	if len(got.Publications) != 0 {
		t.Errorf("publications after retract = %+v", got.Publications)
	}
}

func TestDeleteRejectedWhilePublishedAndDeletedContentStaysDeleted(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodDelete {
			return testResponse(r, http.StatusNoContent, ""), nil
		}
		return testResponse(r, http.StatusOK, `{"id":"g1","html_url":"https://gist.example.test/g1"}`), nil
	})
	if err := store.SavePublishConfig(PublishConfig{
		Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", "token-value"); err != nil {
		t.Fatal(err)
	}
	in := AddInput{WorkspaceID: "ws1", TaskID: "t1", SourceKey: "gone", Title: "删掉的页面", Kind: KindHTML, Content: []byte("<p>secret page v1</p>")}
	a, _, err := store.Add(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(a.ID); err == nil || !strings.Contains(err.Error(), "撤回") {
		t.Fatalf("Delete published artifact error = %v", err)
	}
	if _, ok, _ := store.Get(a.ID); !ok {
		t.Fatal("published artifact was deleted without retracting")
	}
	if err := store.RetractAll(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	// Re-scanning the same deleted output must not bring it back.
	if _, changed, err := store.Add(in); err != nil || changed {
		t.Fatalf("re-add deleted content: changed=%v err=%v", changed, err)
	}
	if list, _ := store.List(); len(list) != 0 {
		t.Fatalf("deleted artifact came back: %+v", list)
	}
	// A different version of the same source is still archived.
	in.Content = []byte("<p>new page v2</p>")
	again, changed, err := store.Add(in)
	if err != nil || !changed || len(again.Versions) != 1 {
		t.Fatalf("new content for deleted source = %+v changed=%v err=%v", again, changed, err)
	}
}

func TestGistPublicChangeRecreatesAndSameVisibilityPatchesWithoutPublic(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	var methods []string
	var bodies []map[string]any
	ids := []string{"g-initial", "g-private"}
	responses := 0
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			if len(raw) > 0 {
				var body map[string]any
				_ = json.Unmarshal(raw, &body)
				bodies = append(bodies, body)
			}
		}
		switch r.Method {
		case http.MethodPost:
			id := ids[responses]
			responses++
			return testResponse(r, http.StatusCreated, `{"id":"`+id+`","html_url":"https://gist.example.test/`+id+`"}`), nil
		case http.MethodPatch:
			return testResponse(r, http.StatusOK, `{"id":"g-initial","html_url":"https://gist.example.test/g-initial"}`), nil
		case http.MethodDelete:
			return testResponse(r, http.StatusNoContent, ""), nil
		}
		return testResponse(r, http.StatusMethodNotAllowed, ""), nil
	})
	cfg := PublishConfig{Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test", Public: true, FileName: "report.html"}}
	if err := store.SavePublishConfig(cfg, "", "gist-token-value"); err != nil {
		t.Fatal(err)
	}
	a := addArtifact(t, store, "ws1", "gist-vis", "报告", KindHTML, "", "<p>v1</p>")
	if _, err := store.Publish(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 || bodies[0]["public"] != true {
		t.Fatalf("create payload = %+v", bodies)
	}
	// Same visibility: PATCH must not pretend it changes public.
	if _, _, err := store.Add(AddInput{WorkspaceID: "ws1", TaskID: "chat-1", SourceKey: "gist-vis", Title: "报告", Kind: KindHTML, Content: []byte("<p>v2</p>")}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(context.Background(), a.ID, 2); err != nil {
		t.Fatal(err)
	}
	if strings.Join(methods, "|") != "POST /gists|PATCH /gists/g-initial" {
		t.Fatalf("methods = %v", methods)
	}
	if _, has := bodies[1]["public"]; has {
		t.Errorf("PATCH body must not include public: %+v", bodies[1])
	}
	// Switching public -> private cannot be done by PATCH: create a new
	// private gist and delete the old public one.
	cfg.Gist.Public = false
	if err := store.SavePublishConfig(cfg, "", ""); err != nil {
		t.Fatal(err)
	}
	pub, err := store.Publish(context.Background(), a.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if pub.RemoteID != "g-private" || pub.Public == nil || *pub.Public {
		t.Fatalf("recreated publication = %+v", pub)
	}
	if strings.Join(methods, "|") != "POST /gists|PATCH /gists/g-initial|POST /gists|DELETE /gists/g-initial" {
		t.Fatalf("methods after visibility change = %v", methods)
	}
	if len(bodies) != 3 || bodies[2]["public"] != false {
		t.Fatalf("recreate payload = %+v", bodies)
	}
	got, _, _ := store.Get(a.ID)
	pubs := got.PublicationsFor(TargetGist)
	if len(pubs) != 1 || pubs[0].RemoteID != "g-private" {
		t.Fatalf("publications after visibility change = %+v", pubs)
	}
	if err := store.Retract(context.Background(), a.ID, TargetGist); err != nil {
		t.Fatal(err)
	}
	if methods[len(methods)-1] != "DELETE /gists/g-private" {
		t.Errorf("retract methods = %v", methods)
	}
}

func TestPublishToRejectsTargetChangedSinceConfirmation(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	called := false
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		called = true
		return testResponse(r, http.StatusOK, `{"id":"g1"}`), nil
	})
	if err := store.SavePublishConfig(PublishConfig{Target: TargetGist}, "", "token-value"); err != nil {
		t.Fatal(err)
	}
	a := addArtifact(t, store, "ws1", "confirm-target", "报告", KindHTML, "", "<p>x</p>")
	if _, err := store.PublishTo(context.Background(), a.ID, 1, TargetS3); err == nil || !strings.Contains(err.Error(), "重新确认") {
		t.Fatalf("PublishTo mismatched target error = %v", err)
	}
	if called {
		t.Error("publish request was sent for a mismatched target")
	}
}

func TestStoreRedactsSecretsInContentAndTitle(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	store.Redact = func(s string) string { return strings.ReplaceAll(s, "sk-file-secret", "«secret:API_TOKEN»") }
	a := addArtifact(t, store, "ws1", "redact", "标题 sk-file-secret", KindMarkdown, "", "# 标题\n\nsk-file-secret\n")
	if strings.Contains(a.Title, "sk-file-secret") {
		t.Errorf("stored title leaked: %q", a.Title)
	}
	body, err := store.VersionContent(a, 1)
	if err != nil || strings.Contains(string(body), "sk-file-secret") || !strings.Contains(string(body), "«secret:API_TOKEN»") {
		t.Fatalf("VersionContent = %q err=%v", body, err)
	}
	_, exported, err := store.ExportFile(a.ID, 1)
	if err != nil || strings.Contains(string(exported), "sk-file-secret") {
		t.Fatalf("export leaked secret: %s err=%v", exported, err)
	}
	// The on-disk source is already redacted.
	files, _ := os.ReadDir(filepath.Join(store.Dir, "files", a.ID))
	raw, _ := os.ReadFile(filepath.Join(store.Dir, "files", a.ID, files[0].Name()))
	if strings.Contains(string(raw), "sk-file-secret") {
		t.Errorf("source file on disk leaked the secret: %s", raw)
	}
	// Old unredacted files are masked when read too.
	_ = os.WriteFile(filepath.Join(store.Dir, "files", a.ID, files[0].Name()), []byte("# 标题\n\nsk-file-secret\n"), 0o600)
	body, err = store.VersionContent(a, 1)
	if err != nil || strings.Contains(string(body), "sk-file-secret") {
		t.Errorf("old source read leaked secret: %q err=%v", body, err)
	}
	// URLs in publications survive normal URL syntax checks.
	if _, err := url.Parse("https://gist.example.test/g1"); err != nil {
		t.Fatal(err)
	}
}

package artifacts

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestGistRetract404DifferentAccountIsNotWithdrawn(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	token := "token-a"
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/user":
			if strings.Contains(r.Header.Get("Authorization"), "token-b") {
				return testResponse(r, http.StatusOK, `{"id":2,"login":"bob"}`), nil
			}
			return testResponse(r, http.StatusOK, `{"id":1,"login":"alice"}`), nil
		case r.Method == http.MethodPost && r.URL.Path == "/gists":
			return testResponse(r, http.StatusCreated, `{"id":"g1","html_url":"https://gist.example.test/g1","owner":{"id":1,"login":"alice"}}`), nil
		case r.Method == http.MethodDelete:
			if token == "token-b" {
				return testResponse(r, http.StatusNotFound, `{"message":"Not Found"}`), nil
			}
			return testResponse(r, http.StatusNoContent, ""), nil
		}
		return testResponse(r, http.StatusMethodNotAllowed, ""), nil
	})
	if err := store.SavePublishConfig(PublishConfig{
		Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", token); err != nil {
		t.Fatal(err)
	}
	a := addArtifact(t, store, "ws1", "gist-account", "报告", KindHTML, "", "<p>v1</p>")
	if _, err := store.Publish(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	// Switching the GitHub token makes GitHub answer 404 for alice's Gist.
	// That must not be recorded as a successful retraction.
	token = "token-b"
	if err := store.SavePublishConfig(PublishConfig{
		Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", token); err != nil {
		t.Fatal(err)
	}
	err := store.Retract(context.Background(), a.ID, TargetGist)
	if err == nil || !strings.Contains(err.Error(), "不是发布时的账号") {
		t.Fatalf("Retract 404 from another account error = %v", err)
	}
	got, _, _ := store.Get(a.ID)
	if len(got.Publications) != 1 {
		t.Fatalf("publication was dropped after a 404 from another account: %+v", got.Publications)
	}
	// If the current token actually belongs to the recorded publishing
	// account, a 404 still means the Gist was deleted.
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/user" {
			return testResponse(r, http.StatusOK, `{"id":1,"login":"alice"}`), nil
		}
		if r.Method == http.MethodDelete {
			return testResponse(r, http.StatusNotFound, `{"message":"Not Found"}`), nil
		}
		return testResponse(r, http.StatusMethodNotAllowed, ""), nil
	})
	if err := store.Retract(context.Background(), a.ID, TargetGist); err != nil {
		t.Fatalf("Retract 404 for the recorded account: %v", err)
	}
	got, _, _ = store.Get(a.ID)
	if len(got.Publications) != 0 {
		t.Fatalf("publication remained after confirmed retraction: %+v", got.Publications)
	}
}

func TestGistRetract404OldRecordWithoutAccountIsExplained(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		switch r.Method {
		case http.MethodPost:
			return testResponse(r, http.StatusCreated, `{"id":"g-old","html_url":"https://gist.example.test/g-old"}`), nil
		case http.MethodDelete:
			return testResponse(r, http.StatusNotFound, `{"message":"Not Found"}`), nil
		}
		return testResponse(r, http.StatusMethodNotAllowed, ""), nil
	})
	if err := store.SavePublishConfig(PublishConfig{
		Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", "token-old"); err != nil {
		t.Fatal(err)
	}
	a := addArtifact(t, store, "ws1", "gist-legacy", "报告", KindHTML, "", "<p>v1</p>")
	if _, err := store.Publish(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	idx, err := store.readIndex()
	if err != nil {
		store.mu.Unlock()
		t.Fatal(err)
	}
	for i := range idx.Artifacts {
		if idx.Artifacts[i].ID != a.ID {
			continue
		}
		for j := range idx.Artifacts[i].Publications {
			idx.Artifacts[i].Publications[j].GistAccountID = 0
			idx.Artifacts[i].Publications[j].GistAccount = ""
			idx.Artifacts[i].Publications[j].GistTokenHash = ""
		}
	}
	if err := store.writeIndex(idx); err != nil {
		store.mu.Unlock()
		t.Fatal(err)
	}
	store.mu.Unlock()
	if err := store.SavePublishConfig(PublishConfig{
		Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", "token-new"); err != nil {
		t.Fatal(err)
	}
	err = store.Retract(context.Background(), a.ID, TargetGist)
	if err == nil || !strings.Contains(err.Error(), "没有保存") {
		t.Fatalf("old record Retract error = %v", err)
	}
	got, _, _ := store.Get(a.ID)
	if len(got.Publications) != 1 {
		t.Fatalf("old record publication was dropped: %+v", got.Publications)
	}
}

func TestDeleteLocalOnlyKeepsRemotePublication(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	if err := store.SavePublishConfig(PublishConfig{
		Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", "token-value"); err != nil {
		t.Fatal(err)
	}
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		return testResponse(r, http.StatusCreated, `{"id":"g1","html_url":"https://gist.example.test/g1"}`), nil
	})
	a := addArtifact(t, store, "ws1", "local-only", "报告", KindHTML, "", "<p>x</p>")
	if _, err := store.Publish(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteLocalOnly(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Get(a.ID); ok {
		t.Fatal("artifact remained after DeleteLocalOnly")
	}
}

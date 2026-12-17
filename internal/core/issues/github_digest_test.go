package issues

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitHubDigestOnlyReads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("wrote: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/repos/acme/app/pulls":
			w.Write([]byte(`[{"number":7,"title":"Fix\nlogin","html_url":"https://github.com/acme/app/pull/7","draft":true,"updated_at":"2026-12-01T10:00:00Z","user":{"login":"ann"},"head":{"sha":"abc"}},
{"number":8,"title":"Docs","html_url":"https://github.com/acme/app/pull/8","updated_at":"2026-12-01T10:00:00Z","user":{"login":"bob"},"head":{"sha":"def"}}]`))
		case "/api/v3/repos/acme/app/commits/abc/check-runs":
			w.Write([]byte(`{"check_runs":[{"name":"test","status":"completed","conclusion":"failure"},{"name":"lint","status":"completed","conclusion":"success"},{"name":"e2e","status":"in_progress"}]}`))
		case "/api/v3/repos/acme/app/commits/def/check-runs":
			w.Write([]byte(`{"check_runs":[{"name":"test","status":"completed","conclusion":"success"}]}`))
		case "/api/v3/repos/acme/app/issues":
			w.Write([]byte(`[{"number":8,"title":"Docs","pull_request":{}},{"number":3,"title":"Crash on start","html_url":"https://github.com/acme/app/issues/3","comments":2,"updated_at":"2026-12-02T10:00:00Z","user":{"login":"cy"}}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, err := NewClient(SourceConfig{ID: "s", Provider: ProviderGitHub, BaseURL: srv.URL, Target: "acme/app"}, Credentials{Token: "tok"}, ClientOptions{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.(*GitHubClient).Digest(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Pulls) != 2 || d.Pulls[0].Failed != 1 || d.Pulls[0].Running != 1 || d.Pulls[0].Passed != 1 || d.Pulls[1].Passed != 1 || len(d.Issues) != 1 || d.Issues[0].Number != 3 {
		t.Fatalf("%+v", d)
	}
	text := d.Text()
	for _, want := range []string{"PR #7 Fix login · 草稿 · ann", "CI 失败 1 项（test）", "PR #8 Docs · bob", "CI 通过", "Issue #3 Crash on start · cy · 2 条评论"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if _, err := c.(*GitHubClient).Digest(context.Background(), "nope"); err == nil {
		t.Fatal("took a target that is not owner/repo")
	}
}

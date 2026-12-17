package issues

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestRateLimits(t *testing.T) {
	srv := newFakeServer(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rate_limit", "/api/v3/rate_limit":
			w.Write([]byte(`{"resources":{"core":{"limit":5000,"used":12,"reset":1700000000},"search":{"limit":30,"used":0,"reset":1700000000},"graphql":{"limit":5000,"used":7,"reset":1700000000}}}`))
		case "/api/v4/user":
			w.Header().Set("RateLimit-Limit", "600")
			w.Header().Set("RateLimit-Remaining", "590")
			w.Header().Set("RateLimit-Reset", "1700000000")
			w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	})
	opts := ClientOptions{HTTPClient: srv.Client()}
	at := time.Unix(1700000000, 0)
	got, err := RateLimits(context.Background(), SourceConfig{Provider: ProviderGitHub, AuthMode: AuthToken, BaseURL: srv.URL}, Credentials{Token: "x"}, opts)
	if err != nil || len(got) != 3 || got[0] != (RateLimit{"REST", 12, 5000, at}) || got[2] != (RateLimit{"GraphQL", 7, 5000, at}) {
		t.Fatal(got, err)
	}
	got, err = RateLimits(context.Background(), SourceConfig{Provider: ProviderGitLab, AuthMode: AuthToken, BaseURL: srv.URL}, Credentials{Token: "x"}, opts)
	if err != nil || len(got) != 1 || got[0] != (RateLimit{"REST", 10, 600, at}) {
		t.Fatal(got, err)
	}
	if _, err := RateLimits(context.Background(), SourceConfig{Provider: ProviderLinear}, Credentials{Token: "x"}, opts); err == nil {
		t.Fatal("Linear has none")
	}
}

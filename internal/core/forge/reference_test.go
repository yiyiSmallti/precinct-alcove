package forge

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

func TestReferenceLinks(t *testing.T) {
	r, err := parseRemote("git@github.com:team/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	link := ReferenceLink("请看 https://github.com/team/repo/pull/42/files#x")
	src, err := resolveSource(r, link)
	if err != nil || !src.pull || src.API != "https://api.github.com/repos/team/repo" || src.number != 42 {
		t.Fatal(src, err)
	}
	for _, bad := range []string{"https://example.invalid/team/repo/pull/42", "https://github.com/team/else/issues/42", "https://user@github.com/team/repo/issues/42"} {
		if _, err := resolveSource(r, bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestReadReferenceAndFetchHead(t *testing.T) {
	origin, repo := t.TempDir(), t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(b))
		}
		return strings.TrimSpace(string(b))
	}
	run(origin, "init", "-q")
	run(origin, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-qm", "pr")
	sha := run(origin, "rev-parse", "HEAD")
	run(origin, "update-ref", "refs/pull/31/head", sha)
	run(repo, "init", "-q")
	run(repo, "remote", "add", "origin", origin)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token local-test" {
			t.Error("missing token")
		}
		switch r.URL.Path {
		case "/sub/api/v1/repos/me/repo/pulls/31":
			fmt.Fprintf(w, `{"title":"change","body":"details","head":{"sha":%q}}`, sha)
		case "/sub/api/v1/repos/me/repo/issues/32":
			fmt.Fprint(w, `{"title":"issue","body":"text"}`)
		case "/sub/api/v1/repos/me/repo/issues/33":
			http.Redirect(w, r, "/unsafe", 302)
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer srv.Close()
	remote, err := parseRemote(srv.URL + "/sub/me/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	read := func(path string) (Reference, error) {
		src, err := resolveSource(remote, srv.URL+"/sub/me/repo/"+path)
		if err != nil {
			t.Fatal(err)
		}
		return src.Read(context.Background(), repo, "local-test")
	}
	pr, err := read("pulls/31")
	if err != nil || pr.Head != sha || pr.Body != "details" || pr.Title != "change" {
		t.Fatal(pr, err)
	}
	if run(repo, "show", "-s", "--format=%H", sha) != sha {
		t.Fatal("missing head")
	}
	issue, err := read("issues/32")
	if err != nil || issue.Head != "" || issue.Title != "issue" {
		t.Fatal(issue, err)
	}
	if _, err := read("issues/33"); err == nil {
		t.Fatal("redirect followed")
	}
}

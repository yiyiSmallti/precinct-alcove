package forge

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGiteaCommentPages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		switch r.URL.Path {
		case "/repos/a/b/pulls/7":
			fmt.Fprint(w, `{"number":7}`)
		case "/repos/a/b/pulls/7/reviews":
			if page == "1" {
				fmt.Fprint(w, `[{"id":3,"state":"COMMENT","comments_count":2}]`)
				return
			}
			fmt.Fprint(w, "[]")
		case "/repos/a/b/issues/7/comments", "/repos/a/b/pulls/7/reviews/3/comments":
			if r.URL.Query().Get("limit") != "50" || page == "" {
				t.Errorf("missing pagination: %v", r.URL)
			}
			switch page {
			case "1":
				fmt.Fprint(w, `[{"id":1,"body":"first","path":"a.go","position":3}]`)
			case "2":
				fmt.Fprint(w, `[{"id":2,"body":"second","path":"b.go","original_position":4}]`)
			default:
				fmt.Fprint(w, "[]")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	g := gitea{api: server.URL, owner: "a", name: "b"}
	pr, err := g.lookup(t.Context(), "", "https://example.test/a/b/pulls/7", "a/b")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"c1": "", "c2": "", "rc1": "a.go:3", "rc2": "b.go:4"}
	if len(pr.Comments) != len(want) {
		t.Fatalf("comments = %+v", pr.Comments)
	}
	for _, c := range pr.Comments {
		if path, ok := want[c.ID]; !ok || c.Path != path {
			t.Fatalf("unexpected comment %+v", c)
		}
		delete(want, c.ID)
	}
}

func TestGiteaCommentPageFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			fmt.Fprint(w, `[{"id":1,"body":"first"}]`)
			return
		}
		http.Error(w, "offline", http.StatusBadGateway)
	}))
	defer server.Close()
	g := gitea{api: server.URL}
	if comments, err := g.comments(t.Context(), "/comments"); err == nil || comments != nil {
		t.Fatalf("partial result: %v %v", comments, err)
	}
}

func TestGiteaCommentsIgnoresPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "1", "2":
			fmt.Fprint(w, `[{"id":1,"body":"only"}]`)
		default:
			http.Error(w, "should have stopped", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	g := gitea{api: server.URL}
	if comments, err := g.comments(t.Context(), "/comments"); err != nil || len(comments) != 1 {
		t.Fatalf("unpaged endpoint %v: %v", comments, err)
	}
}

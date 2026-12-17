package filepreview

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinkPreviewEndpoint(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	md, txt := filepath.Join(dir, "a.md"), filepath.Join(dir, "a.go")
	for _, p := range []string{md, txt} {
		if err := os.WriteFile(p, []byte("[x](https://example.com)"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(addr string) (int, string) {
		t.Helper()
		r, err := http.Get(addr)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	page := func(p string) string { u, _, _ := strings.Cut(s.URL(p, false), "?"); return u }
	ask := func(p, raw string) (int, string) { return get(page(p) + "/link?u=" + url.QueryEscape(raw)) }

	if code, _ := ask(md, "https://example.com"); code != http.StatusNotFound {
		t.Fatalf("with nothing set: %d", code)
	}
	on := false
	s.SetLinkPreviews(LinkPreviews{On: func() bool { return on }, Read: func(_ context.Context, raw string) (LinkPreview, error) {
		if raw != "https://example.com/?a=1&b=2" {
			return LinkPreview{}, errors.New("no")
		}
		return LinkPreview{Title: "</script>题", Host: "example.com"}, nil
	}})
	if _, body := get(page(md)); strings.Contains(body, "linkCard") {
		t.Fatal("the page has cards while they are off")
	}
	if code, _ := ask(md, "https://example.com/?a=1&b=2"); code != http.StatusNotFound {
		t.Fatalf("while off: %d", code)
	}
	on = true
	if _, body := get(page(md)); strings.Count(body, `id="linkCard"`) != 1 {
		t.Fatal("no card on the page")
	}
	if code, body := ask(md, "https://example.com/?a=1&b=2"); code != 200 || !strings.Contains(body, "题") || strings.Contains(body, "</script>") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := ask(md, "https://other.example"); code != http.StatusBadGateway {
		t.Fatalf("a page that cannot be read: %d", code)
	}
	if code, _ := ask(txt, "https://example.com/?a=1&b=2"); code != http.StatusNotFound {
		t.Fatalf("from a file that is no Markdown: %d", code)
	}
	if code, _ := get(strings.Replace(page(md), s.token, "wrong", 1) + "/link?u=x"); code != http.StatusNotFound {
		t.Fatalf("with a wrong token: %d", code)
	}
}

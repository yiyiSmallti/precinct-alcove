package browser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserAddress(t *testing.T) {
	for input, want := range map[string]string{
		" localhost:5173/path?a=1 ": "http://localhost:5173/path?a=1",
		"[::1]:8000":                "http://[::1]:8000", "10.2.3.4:443": "https://10.2.3.4:443",
		"intranet/docs": "https://intranet/docs", "example.org": "https://example.org",
		"http://localhost:9000": "http://localhost:9000", "about:blank": "about:blank",
		"hello 世界": "https://www.bing.com/search?q=hello+%E4%B8%96%E7%95%8C",
	} {
		if got := Address(input, "Bing"); got != want {
			t.Errorf("%q: got %s, want %s", input, got, want)
		}
	}
	for i, host := range []string{"www.google.com", "duckduckgo.com", "www.bing.com", "kagi.com"} {
		if !strings.HasPrefix(Address("a + b", Engines[i]), "https://"+host+"/") {
			t.Error(host)
		}
	}
}

func TestBrowserLibraryPersistence(t *testing.T) {
	dir := t.TempDir()
	scope := "../../workspace"
	s, l, err := Open(dir, scope)
	if err != nil || filepath.Dir(s.path) != filepath.Join(dir, "browser") {
		t.Fatal(s, err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		t.Fatal(err)
	}
	old := []byte(`{"Future":{"custom":true},"Engine":"Kagi"}`)
	if err := os.WriteFile(s.path, old, 0600); err != nil {
		t.Fatal(err)
	}
	s, l, err = Open(dir, scope)
	if err != nil || l.Engine != "Kagi" {
		t.Fatal(l, err)
	}
	raw := "https://name:private@example.org/docs?%74oken=private&q=ok#private"
	l.Visit("about:blank", "blank", time.Now())
	l.Visit(raw, "access_token=private", time.Now())
	l.Toggle(raw, "docs")
	if len(l.History) != 1 || len(l.Favorites) != 1 {
		t.Fatal(l)
	}
	snap := l.Snapshot()
	l.Toggle(raw, "")
	l.Visit(raw, "replacement", time.Now())
	if err := s.Save(snap, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(l.Snapshot(), 1); err != nil {
		t.Fatal(err)
	}
	_, saved, err := Open(dir, scope)
	if err != nil || saved.Favorite(raw) != 0 || len(saved.History) != 1 || saved.History[0].URL != "https://example.org/docs?q=ok" || saved.History[0].Title != "[已隐藏]" {
		t.Fatal(saved, err)
	}
	b, err := os.ReadFile(s.path)
	if err != nil || strings.Contains(string(b), "private") || !strings.Contains(string(b), "custom") {
		t.Fatal(string(b), err)
	}
	backup, err := os.ReadFile(s.path + ".bak")
	if err != nil || string(backup) != string(old) {
		t.Fatal(string(backup), err)
	}
	_, other, err := Open(dir, "")
	if err != nil || len(other.History) != 0 || other.Favorite(raw) != -1 || ProfileID("") != "browser" {
		t.Fatal(other, err)
	}
	if err := os.WriteFile(s.path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if store, _, err := Open(dir, scope); err == nil || store != nil {
		t.Fatal("malformed file became writable")
	}
}

func TestBrowserHistoryBound(t *testing.T) {
	var l Library
	for i := range 510 {
		l.Visit(fmt.Sprintf("https://example.org/%d", i), "", time.Now())
	}
	l.Visit("https://example.org/230", "new title", time.Now())
	if len(l.History) != 500 || l.History[0].Title != "new title" || l.History[499].URL != "https://example.org/10" {
		t.Fatal(len(l.History), l.History[0])
	}
}

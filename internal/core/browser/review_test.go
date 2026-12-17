package browser

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserNeverSearchCredentials(t *testing.T) {
	for _, engine := range Engines {
		for _, addr := range []string{"alice:examplePass@intranet.example.com", "bob:p%40ss@localhost:9000/app", "user@git.example.com", "user:pass@intranet.example/?next=https://demo.example/"} {
			if got := Address(addr, engine); got != "https://"+addr {
				t.Errorf("%s: %s", engine, got)
			}
		}
		for _, addr := range []string{"bob:bad%xx@host", "alice:p ass@intranet.example", "https://bob:bad%xx@host", "bob:p@host:bad",
			"alice:pa/ss@intranet.example", "alice:pa?s#s@intranet.example", "alice:p a/ss@intranet.example", "https://alice:pa/ss@intranet.example",
			"ftp://alice:pass@intranet.example", "site:https://alice:pass@intranet.example"} {
			if got := Address(addr, engine); got != "" {
				t.Errorf("invalid authority became %s", got)
			}
		}
	}
}

func TestBrowserSearchesWithAtSign(t *testing.T) {
	for _, text := range []string{"@types/node", "react@18 hooks", "react@18.2.0", "user@server", "mail me@example.com about it",
		"Note: mail me@example.com", "TypeError:cannot resolve @scope/pkg", "site:example.com/@name"} {
		if got := Address(text, "Bing"); got != "https://www.bing.com/search?q="+url.QueryEscape(text) {
			t.Errorf("%q: %q", text, got)
		}
	}
	if got := Address("localhost:3000/@vite/client", "Bing"); got != "http://localhost:3000/@vite/client" {
		t.Error(got)
	}
	if line := "exit code=1 key=ok"; Public(line, 100) != line {
		t.Error("ordinary console line hidden")
	}
}

func TestBrowserHashRoutesAndSignedLinks(t *testing.T) {
	var l Library
	for _, route := range []string{"/orders", "/settings", "!/orders/42"} {
		addr := "https://demo.example/#" + route + "?page=3"
		raw := addr + "&%53ig=private"
		l.Visit(raw, raw, time.Now())
		l.Toggle(raw, raw)
		if l.Favorite(addr) != 0 || l.History[0].URL != addr || l.History[0].Title != "[已隐藏]" || SafeURL(raw, false) != "https://demo.example/" {
			t.Fatal(l)
		}
	}
	if len(l.Favorites) != 3 || len(l.History) != 3 {
		t.Fatal(l)
	}
	for _, q := range []string{"sig=private&sp=r", "X-Amz-Signature=private&X-Amz-Credential=private", "x-goog-signature=private", "next=https%3A%2F%2Fb.test%2F%3Fsig%3Dprivate", "%73ig=private", "access_token=private", "old=alice%3Aprivate%40demo.example"} {
		if got := SafeURL("https://demo.example/?q=ok&"+q, true); strings.Contains(got, "private") || !strings.Contains(got, "q=ok") {
			t.Error(got)
		}
	}
}

func TestBrowserSignedLegacyBackup(t *testing.T) {
	root := t.TempDir()
	store, _, _ := Open(root, "")
	if err := os.MkdirAll(filepath.Dir(store.path), 0700); err != nil {
		t.Fatal(err)
	}
	old := `{"History":[{"URL":"https://a.example/?X-Amz-Signature=private","Title":"https://a.example/?sig=private"}],"Favorites":[{"URL":"https://a.example/?sig=private&sp=r"}],"Future":123}`
	if err := os.WriteFile(store.path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	store, l, err := Open(root, "")
	if err != nil || strings.Contains(l.History[0].URL+l.History[0].Title+l.Favorites[0].URL, "private") {
		t.Fatal(l, err)
	}
	raw := "https://b.example/?sig=private"
	l.Visit(raw, raw, time.Now())
	l.Toggle(raw, raw)
	if err := store.Save(l.Snapshot(), 1); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{store.path, store.path + ".bak"} {
		data, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(data), "private") || !strings.Contains(string(data), "Future") {
			t.Fatal(string(data), err)
		}
	}
}

func TestBrowserHistoryUndoMerge(t *testing.T) {
	var l Library
	now := time.Now()
	l.Visit("https://a.test", "old", now.Add(-2*time.Hour))
	l.Visit("https://b.test", "boundary", now.Add(-time.Hour))
	l.Visit("https://c.test", "new", now)
	removed := l.ClearSince(now.Add(-time.Hour))
	if len(l.History) != 1 || len(removed) != 2 {
		t.Fatal(l, removed)
	}
	l.Visit("https://b.test", "reopened", now.Add(time.Minute))
	l.RestoreHistory(removed)
	if len(l.History) != 3 || l.History[0].Title != "reopened" || l.History[1].Title != "new" {
		t.Fatal(l)
	}
	all := l.ClearSince(time.Time{})
	if len(l.History) != 0 || len(all) != 3 {
		t.Fatal(l)
	}
	l.RestoreHistory(all)
	if len(l.History) != 3 {
		t.Fatal(l)
	}
}

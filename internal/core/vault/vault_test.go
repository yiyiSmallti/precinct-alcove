package vault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const master = "this is a demo passphrase"
const value = "demo token +&=?"

var entry = Entry{Name: "订单查询", Auth: Bearer, URL: "https://example.com/orders"}

func newStore(t *testing.T) *Store {
	t.Helper()
	s := New(filepath.Join(t.TempDir(), "vault.bin"))
	t.Cleanup(s.Lock)
	if err := s.Create([]byte(master)); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVaultFile(t *testing.T) {
	s := newStore(t)
	if err := s.Save("ws", entry, []byte(value), false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{master, entry.Name, entry.URL, value} {
		if bytes.Contains(data, []byte(part)) {
			t.Fatal("plaintext in file")
		}
	}
	if err := s.Create([]byte(master)); err == nil {
		t.Fatal("overwrote vault")
	}
	if err := s.Save("ws", entry, []byte("other"), false); err == nil {
		t.Fatal("overwrote duplicate")
	}
	if err := s.Save("other", entry, []byte("other"), false); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.List("third"); len(rows) != 0 || err != nil {
		t.Fatal("workspace isolation")
	}
	s.Lock()
	if _, err := s.List("ws"); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	reopened := New(s.path)
	defer reopened.Lock()
	if reopened.Unlock([]byte("wrong")) == nil || reopened.Unlocked() {
		t.Fatal("wrong key accepted")
	}
	if err := reopened.Unlock([]byte(master)); err != nil {
		t.Fatal(err)
	}
	if rows, err := reopened.List("ws"); err != nil || len(rows) != 1 || rows[0] != entry {
		t.Fatal("reload failed")
	}
	if err := reopened.Save("ws", entry, []byte("updated"), true); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Delete("ws", entry.Name); err != nil {
		t.Fatal(err)
	}
	if rows, _ := reopened.List("ws"); len(rows) != 0 {
		t.Fatal("not deleted")
	}
	if rows, _ := reopened.List("other"); len(rows) != 1 {
		t.Fatal("deleted other workspace")
	}
	reopened.mu.Lock()
	key := reopened.key
	reopened.expires = time.Now().Add(-time.Second)
	reopened.mu.Unlock()
	if reopened.Unlocked() || !bytes.Equal(key, make([]byte, 32)) {
		t.Fatal("expired key retained")
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(s.path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if reopened.Unlock([]byte(master)) == nil {
		t.Fatal("tampered file accepted")
	}
	if err := s.Create([]byte(master)); err == nil {
		t.Fatal("replaced damaged vault")
	}
}

func TestVaultBoundRequest(t *testing.T) {
	for _, kind := range []string{Bearer, APIKey, Basic} {
		t.Run(kind, func(t *testing.T) {
			s := newStore(t)
			user := ""
			if kind == Basic {
				user = "demo"
			}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/orders" {
					t.Error("unapproved request")
				}
				switch kind {
				case Bearer:
					if r.Header.Get("Authorization") != "Bearer "+value {
						t.Error("bearer")
					}
				case APIKey:
					if r.Header.Get(APIKey) != value {
						t.Error("key")
					}
				case Basic:
					u, p, ok := r.BasicAuth()
					if !ok || p != value || u != user {
						t.Error("basic")
					}
				}
				switch r.URL.RawQuery {
				case "redirect":
					http.Redirect(w, r, "/wrong", 302)
				case "error":
					http.Error(w, value, 400)
				case "echo":
					fmt.Fprint(w, value)
				case "basic":
					fmt.Fprint(w, r.Header.Get("Authorization"))
				case "long":
					fmt.Fprint(w, strings.Repeat("a", 8300))
				default:
					fmt.Fprint(w, "orders: 7")
				}
			}))
			defer srv.Close()
			for i, q := range []string{"redirect", "error", "echo", "basic", "long", "success", "status"} {
				e := Entry{Name: "item", URL: srv.URL + "/orders?" + q, Auth: kind, User: user}
				if err := s.Save("ws", e, []byte(value), i != 0); err != nil {
					t.Fatal(err)
				}
				calls := 0
				text, err := s.use(t.Context(), "ws", "sid", "item", func(_ context.Context, r Review) bool {
					calls++
					if r.Workspace != "ws" || r.Session != "sid" || r.Entry != e {
						t.Fatal("incorrect review")
					}
					if calls == 1 {
						return r.Preview == ""
					}
					if r.Preview != "orders: 7" {
						t.Fatal("unexpected preview")
					}
					return q == "success"
				}, srv.Client().Transport)
				want := "HTTP 200"
				switch q {
				case "redirect":
					want = "HTTP 302"
				case "error":
					want = "HTTP 400"
				case "success":
					want += "\norders: 7"
				}
				if err != nil || text != want || (calls == 2) != (q == "success" || q == "status") {
					t.Fatalf("%s: incorrect result, %d reviews, err=%v", q, calls, err)
				}
			}
		})
	}
}

func TestVaultDenials(t *testing.T) {
	s := newStore(t)
	for _, addr := range []string{"http://example.com", "https://user:pwd@example.com", "https://", "https://example.com/#fragment", "https://example.com/\n"} {
		e := entry
		e.URL = addr
		if s.Save("ws", e, []byte(value), false) == nil {
			t.Fatal("unsafe endpoint")
		}
	}
	if err := s.Save("ws", entry, []byte(value), false); err != nil {
		t.Fatal(err)
	}
	check := func(ws string, confirm Confirm, want error) {
		t.Helper()
		result, err := s.Use(t.Context(), ws, "sid", entry.Name, confirm)
		if err == nil || result != "" || want != nil && !errors.Is(err, want) {
			t.Fatalf("unexpected response: %v", err)
		}
	}
	check("ws", nil, errDenied)
	check("ws", func(context.Context, Review) bool { return false }, errDenied)
	check("other", func(context.Context, Review) bool { t.Fatal("cross-workspace approval"); return false }, nil)
	check("ws", func(context.Context, Review) bool {
		if err := s.Save("ws", entry, []byte("changed"), true); err != nil {
			t.Fatal(err)
		}
		return true
	}, errChanged)
	check("ws", func(context.Context, Review) bool { s.Lock(); return true }, errChanged)
}

func TestVaultBindAndUnlock(t *testing.T) {
	s := newStore(t)
	e := Entry{Name: "orders", Auth: Password}
	if err := s.Save("ws", e, []byte(value), false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Use(t.Context(), "ws", "chat", e.Name, func(context.Context, Review) bool { t.Fatal("unbound"); return false }); err == nil {
		t.Fatal("unbound entry")
	}
	for _, url := range []string{"http://example.com", "https://example.com#no"} {
		if s.Bind("ws", e.Name, url) == nil {
			t.Fatal("unsafe binding")
		}
	}
	if err := s.Bind("ws", e.Name, entry.URL); err != nil {
		t.Fatal(err)
	}
	if s.Bind("ws", e.Name, "https://other.example.com") == nil {
		t.Fatal("rebound")
	}
	s.Lock()
	asked := 0
	_, err := s.Use(t.Context(), "ws", "chat", e.Name, func(_ context.Context, r Review) bool {
		asked++
		if r.UnlockOnly {
			return s.Unlock([]byte(master)) == nil
		}
		if r.Entry.URL != entry.URL {
			t.Error("wrong binding")
		}
		return false
	})
	if !errors.Is(err, errDenied) || asked != 2 {
		t.Fatalf("unlock is not approval: %d %v", asked, err)
	}
}

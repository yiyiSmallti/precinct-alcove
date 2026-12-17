package publicweb

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPublicAddresses(t *testing.T) {
	for s, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "224.0.0.1": false, "255.255.255.255": false, "198.18.0.1": false,
		"::1": false, "fe80::1": false, "fd00::1": false, "::ffff:127.0.0.1": false, "::ffff:10.0.0.1": false,
		"64:ff9b::7f00:1": false, "2002:7f00:1::": false, "::": false,
	} {
		if got := Public(netip.MustParseAddr(s)); got != want {
			t.Errorf("%s: %v", s, got)
		}
	}
}

func TestPublicCheck(t *testing.T) {
	var f Fetcher
	for s, want := range map[string]bool{
		"https://example.com/a?b=c#d": true, "https://8.8.8.8/": true, "https://example.com:443/": true,
		"http://example.com": false, "https://localhost/": false, "https://printer.local/": false, "https://router/": false,
		"https://127.0.0.1/": false, "https://[::1]/": false, "https://user:pw@example.com/": false, "https://example.com:8443/": false,
		"https://2130706433/": false, "https://127.1/": false, "https://0x7f.0x1/": false, "https://nas.home.arpa/": false,
		"file:///etc/passwd": false, "javascript:alert(1)": false, "https://localhost./": false,
	} {
		if u, err := f.Check(s); (err == nil) != want {
			t.Errorf("%s: %v %v", s, u, err)
		}
	}
	p := &Previews{}
	if _, ok := p.Previewable("https://example.com/login?access_token=x"); ok {
		t.Error("a link with a key in it may be asked for")
	}
}

// site is a page on this computer that the fetcher takes for a public one.
func site(t *testing.T, h http.HandlerFunc) (*httptest.Server, Fetcher) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return srv, Fetcher{port: u.Port(), public: func(netip.Addr) bool { return true },
		client: func(tr *http.Transport) { tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} }}
}

func TestPreviewReadsAndKeeps(t *testing.T) {
	var asked atomic.Int32
	srv, f := site(t, func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			t.Error("says more than it should")
		}
		switch r.URL.Path {
		case "/old":
			http.Redirect(w, r, "/new", http.StatusFound)
		case "/new":
			w.Header().Set("Content-Type", "text/html; charset=gbk")
			_, _ = w.Write([]byte("<html><head><title>\xc4\xe3\xba\xc3\n  x</title><meta property=og:description content='a &amp; b'><meta name=description content=no></head><body><title>no</title>"))
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/http":
			http.Redirect(w, r, "http://example.com/", http.StatusFound)
		}
	})
	p := &Previews{Fetcher: f}
	for range 2 {
		got, err := p.Get(t.Context(), srv.URL+"/old#part")
		if err != nil || got.Title != "你好 x" || got.Description != "a & b" || got.Host != "127.0.0.1" {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if asked.Load() != 2 {
		t.Errorf("asked %d times", asked.Load())
	}
	for _, path := range []string{"/pdf", "/loop", "/http"} {
		if got, err := p.Get(t.Context(), srv.URL+path); err == nil {
			t.Errorf("%s: %+v", path, got)
		}
	}
}

// A name that leads to this computer is refused as it connects.
func TestFetchRefusesLocalAddresses(t *testing.T) {
	hit := false
	srv, f := site(t, func(http.ResponseWriter, *http.Request) { hit = true })
	f.public = nil
	u, _ := url.Parse(srv.URL)
	if _, _, err := f.hop(t.Context(), u, nil, Ask{Max: 10}); !errors.Is(err, ErrNotPublic) || hit {
		t.Fatalf("%v, reached %v", err, hit)
	}
	// Through a proxy too, for a name this computer knows.
	via := func(*url.URL) (*url.URL, error) { return url.Parse("http://127.0.0.1:1") }
	u, _ = url.Parse("https://localhost/")
	if _, _, err := f.hop(t.Context(), u, via, Ask{Max: 10}); !errors.Is(err, ErrNotPublic) {
		t.Errorf("through a proxy: %v", err)
	}
}

func TestFetchLimits(t *testing.T) {
	srv, f := site(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", 4000))) })
	if _, err := f.Get(context.Background(), Ask{URL: srv.URL, Max: 100}); err == nil {
		t.Error("read more than it may")
	}
	if p, err := f.Get(context.Background(), Ask{URL: srv.URL, Max: 100, Cut: true}); err != nil || len(p.Body) != 100 {
		t.Errorf("%d %v", len(p.Body), err)
	}
}

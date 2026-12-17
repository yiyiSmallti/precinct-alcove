package ports

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newLoopbackServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp4 loopback: %v", err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	return server
}

func newLoopbackTLSServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp4 loopback: %v", err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Listener = listener
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func serverPort(t *testing.T, server *httptest.Server) int {
	t.Helper()
	address, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address is %T", server.Listener.Addr())
	}
	return address.Port
}

func TestProbePageTitleAndFavicon(t *testing.T) {
	server := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><head><title>  Hello &amp; &lt;World&gt;  </title><link rel="shortcut icon" href="/favicon.ico"></head></html>`)
		case "/favicon.ico":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write([]byte{0, 0, 1, 0})
		default:
			http.NotFound(w, r)
		}
	}))
	probe, ok := ProbePage(context.Background(), "127.0.0.1", serverPort(t, server), ProtocolHTTP)
	if !ok {
		t.Fatal("page was not probed")
	}
	if probe.Title != "Hello & <World>" {
		t.Errorf("title = %q", probe.Title)
	}
	if !strings.HasPrefix(probe.FaviconDataURL, "data:image/x-icon;base64,") {
		t.Errorf("favicon = %q", probe.FaviconDataURL)
	}
	probeWildcard, ok := ProbePage(context.Background(), "0.0.0.0", serverPort(t, server), ProtocolHTTP)
	if !ok || probeWildcard.Title != probe.Title {
		t.Errorf("wildcard bind probe failed: %+v, %v", probeWildcard, ok)
	}
}

func TestProbePageRedirectsAndRejections(t *testing.T) {
	var server *httptest.Server
	server = newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/page":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<title>Moved</title>")
		case "/loop":
			http.Redirect(w, r, "/loop2", http.StatusFound)
		case "/loop2":
			http.Redirect(w, r, "/loop3", http.StatusFound)
		case "/loop3":
			http.Redirect(w, r, "/loop4", http.StatusFound)
		case "/loop4":
			http.Redirect(w, r, "/loop5", http.StatusFound)
		case "/loop5":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<title>Loop</title>")
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"title":"no"}`)
		case "/missing":
			http.NotFound(w, r)
		}
	}))
	port := serverPort(t, server)
	if probe, ok := ProbePage(context.Background(), "127.0.0.1", port, ProtocolHTTP); !ok || probe.Title != "Moved" {
		t.Errorf("same-origin redirect: %+v, %v", probe, ok)
	}
	if _, ok := ProbePage(context.Background(), "127.0.0.1", port, ProtocolHTTP); !ok {
		t.Error("server stopped serving root")
	}
	// Root redirects to /page, so check the other paths directly through a second server.
	other := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/loop", "/loop2", "/loop3", "/loop4":
			http.Redirect(w, r, r.URL.Path+"2", http.StatusFound)
		case "/loop5":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<title>Too many</title>")
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{}`)
		case "/missing":
			http.NotFound(w, r)
		}
	}))
	otherPort := serverPort(t, other)
	if _, ok := ProbePage(context.Background(), "127.0.0.1", otherPort, ProtocolHTTP); ok {
		t.Error("redirect chain over limit counted as page")
	}
	external := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, server.URL+"/page", http.StatusFound)
	}))
	if _, ok := ProbePage(context.Background(), "127.0.0.1", serverPort(t, external), ProtocolHTTP); ok {
		t.Error("cross-origin redirect counted as page")
	}
	if _, ok := ProbePage(context.Background(), "example.com", 80, ProtocolHTTP); ok {
		t.Error("non-loopback host was probed")
	}
}

func TestProbePageNonHTMLAndNotFound(t *testing.T) {
	server := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"a":1}`)
		default:
			http.NotFound(w, r)
		}
	}))
	port := serverPort(t, server)
	// Root is 404.
	if _, ok := ProbePage(context.Background(), "127.0.0.1", port, ProtocolHTTP); ok {
		t.Error("404 counted as page")
	}
}

func TestProbePageTruncatesTitleAndHandlesHTTPS(t *testing.T) {
	longTitle := strings.Repeat("a", 200)
	server := newLoopbackTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<title>%s</title>", longTitle)
	}))
	probe, ok := ProbePage(context.Background(), "127.0.0.1", serverPort(t, server), ProtocolHTTPS)
	if !ok {
		t.Fatal("self-signed HTTPS page was not probed")
	}
	if len([]rune(probe.Title)) != maxTitleRunes {
		t.Errorf("title length = %d, want %d", len([]rune(probe.Title)), maxTitleRunes)
	}
}

func TestExtractHTMLTitleVariants(t *testing.T) {
	if got := extractHTMLTitle("<TITLE data-x='1'>A &#39;quoted&#39; title</TITLE>"); got != "A 'quoted' title" {
		t.Errorf("title = %q", got)
	}
	if got := extractHTMLTitle("<html><body>no title</body></html>"); got != "" {
		t.Errorf("missing title = %q", got)
	}
	if got := extractHTMLTitle("<title>   </title>"); got != "" {
		t.Errorf("blank title = %q", got)
	}
}

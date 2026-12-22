// Package publicweb reads pages of the public web for the window: over https
// alone, without cookies, and never from this computer or the network it is
// on, whatever an address or a redirect says.
package publicweb

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrNotPublic is an address that is not a page of the public web.
	ErrNotPublic = errors.New("这个地址不是公开的 https 网页")
	errKind      = errors.New("网页的内容不是要读的类型")
	errTooLarge  = errors.New("内容太大")
)

const (
	maxRedirects = 4
	userAgent    = "Mozilla/5.0 (compatible; Alcove)"
)

// Fetcher reads public pages.
type Fetcher struct {
	// Proxy gives the proxy of the user's network settings, as
	// http.Transport's Proxy does; nil for none.
	Proxy func(context.Context) func(*url.URL) (*url.URL, error)

	// Set by tests alone.
	public func(netip.Addr) bool
	port   string
	client func(*http.Transport)
}

// Ask is what to read.
type Ask struct {
	URL    string
	Accept string // the Accept header
	// Type says whether to read an answer of this media type.
	Type func(mime string) bool
	// Max is the most bytes read. An answer longer than that is an error,
	// or is cut there with Cut; Stop ends it sooner.
	Max  int
	Cut  bool
	Stop func(read []byte) bool
}

// Page is what was read.
type Page struct {
	URL         *url.URL // the address that answered, after redirects
	ContentType string
	Body        []byte
}

// Check parses raw and refuses what is plainly no public https page.
func (f *Fetcher) Check(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, ErrNotPublic
	}
	if p := u.Port(); p != "" && p != "443" && p != f.port {
		return nil, ErrNotPublic
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if a, err := netip.ParseAddr(host); err == nil {
		if !f.allowed(a) {
			return nil, ErrNotPublic
		}
	} else if localName(host) {
		return nil, ErrNotPublic
	}
	u.Fragment, u.RawFragment = "", ""
	return u, nil
}

// localName is a name of this computer or its network. One made of digits
// alone, or with a hex part, is an address some resolvers still read.
func localName(host string) bool {
	i := strings.LastIndexByte(host, '.')
	if i < 0 {
		return true
	}
	switch last := host[i+1:]; last {
	case "localhost", "local", "lan", "internal", "intranet", "home", "corp", "private", "test", "example", "invalid", "onion":
		return true
	default:
		return strings.HasSuffix(host, ".home.arpa") || strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x")
	}
}

func (f *Fetcher) allowed(a netip.Addr) bool {
	if f.public != nil {
		return f.public(a)
	}
	return Public(a)
}

var reserved = func() (out []netip.Prefix) {
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		// Within the global range, but leading to other addresses or to none.
		"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var global6 = netip.MustParsePrefix("2000::/3")

// Public reports whether a is an address of the public internet.
func Public(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsMulticast() || a.IsUnspecified() || a.IsLinkLocalUnicast() {
		return false
	}
	if a.Is6() && !global6.Contains(a) {
		return false
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// Get reads a page, following redirects to public pages alone.
func (f *Fetcher) Get(ctx context.Context, ask Ask) (Page, error) {
	var proxy func(*url.URL) (*url.URL, error)
	if f.Proxy != nil {
		proxy = f.Proxy(ctx)
	}
	u, err := f.Check(ask.URL)
	for range maxRedirects + 1 {
		if err != nil {
			return Page{}, err
		}
		var page Page
		var next string
		if page, next, err = f.hop(ctx, u, proxy, ask); err != nil {
			return Page{}, err
		}
		if next == "" {
			return page, nil
		}
		to, perr := u.Parse(next)
		if perr != nil {
			return Page{}, ErrNotPublic
		}
		u, err = f.Check(to.String())
	}
	return Page{}, errors.New("重定向次数过多")
}

func (f *Fetcher) hop(ctx context.Context, u *url.URL, proxy func(*url.URL) (*url.URL, error), ask Ask) (Page, string, error) {
	tr := &http.Transport{DisableKeepAlives: true, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 64 << 10}
	var via *url.URL
	if proxy != nil {
		var err error
		if via, err = proxy(u); err != nil {
			return Page{}, "", err
		}
	}
	if via != nil {
		// The proxy finds the address itself: what this computer knows of the
		// name must not be one of its own network.
		if err := f.resolves(ctx, u.Hostname()); err != nil {
			return Page{}, "", err
		}
		tr.Proxy = http.ProxyURL(via)
	} else {
		// Checked as it connects, so that a name cannot answer with one
		// address first and another after.
		d := &net.Dialer{Timeout: 5 * time.Second, ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !f.allowed(ap.Addr()) {
				return ErrNotPublic
			}
			return nil
		}}
		tr.DialContext = d.DialContext
	}
	if f.client != nil {
		f.client(tr)
	}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Page{}, "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", ask.Accept)
	res, err := tr.RoundTrip(req)
	if err != nil {
		return Page{}, "", err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if to := res.Header.Get("Location"); to != "" {
			return Page{}, to, nil
		}
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return Page{}, "", errors.New("网页返回 " + res.Status)
	}
	kind := res.Header.Get("Content-Type")
	mime, _, _ := strings.Cut(kind, ";")
	if ask.Type != nil && !ask.Type(strings.ToLower(strings.TrimSpace(mime))) {
		return Page{}, "", errKind
	}
	body, err := read(res.Body, ask)
	return Page{URL: u, ContentType: kind, Body: body}, "", err
}

func (f *Fetcher) resolves(ctx context.Context, host string) error {
	if _, err := netip.ParseAddr(host); err == nil {
		return nil // Check saw it
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil // only the proxy knows it
	}
	for _, a := range addrs {
		if !f.allowed(a) {
			return ErrNotPublic
		}
	}
	return nil
}

func read(r io.Reader, ask Ask) ([]byte, error) {
	var out []byte
	buf := make([]byte, 16<<10)
	for {
		n, err := r.Read(buf)
		out = append(out, buf[:n]...)
		if len(out) > ask.Max {
			if !ask.Cut {
				return nil, errTooLarge
			}
			return out[:ask.Max], nil
		}
		if err == io.EOF || n > 0 && ask.Stop != nil && ask.Stop(out[max(0, len(out)-n-16):]) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

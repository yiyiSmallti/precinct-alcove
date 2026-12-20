package skillshare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Fetcher reads share links. A link comes from somebody else, so it may only
// name a public https address: never this computer or its networks, whatever
// its name resolves to and wherever it redirects.
type Fetcher struct {
	// Proxy is the user's network proxy for an address; nil goes direct.
	Proxy func(*url.URL) (*url.URL, error)
	// RoundTripper replaces the guarded transport in tests.
	RoundTripper http.RoundTripper
}

const fetchTimeout = 3 * time.Minute

var errInternal = errors.New("为了安全，不读取本机或内网地址的链接")

// notPublic are ranges netip's own predicates leave out.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier NAT, VPN meshes
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fec0::/10"),
}

// fakeIPs are what a proxy app's DNS answers with for every name: the
// connection goes to the proxy, which looks the name up itself. They are let
// through as answers, never when a link names one.
var fakeIPs = []netip.Prefix{
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("fdfe:dcba:9876::/48"),
}

func within(list []netip.Prefix, ip netip.Addr) bool {
	for _, p := range list {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// embedded is the IPv4 address inside a NAT64 or 6to4 one.
func embedded(ip netip.Addr) (netip.Addr, bool) {
	b := ip.As16()
	switch {
	case netip.MustParsePrefix("64:ff9b::/96").Contains(ip):
		return netip.AddrFrom4([4]byte(b[12:16])), true
	case netip.MustParsePrefix("2002::/16").Contains(ip):
		return netip.AddrFrom4([4]byte(b[2:6])), true
	}
	return ip, false
}

// public reports whether ip is out on the internet.
func public(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || within(notPublic, ip) {
		return false
	}
	if ip.Is6() {
		if v4, ok := embedded(ip); ok {
			return public(v4)
		}
	}
	return true
}

// dialable is public, and the addresses proxy apps answer with.
func dialable(ip netip.Addr) bool { return public(ip) || within(fakeIPs, ip.Unmap()) }

// CheckLink parses a share link: https, a public host, no account in it.
func CheckLink(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("请粘贴完整的分享链接，以 https:// 开头")
	}
	if u.Scheme != "https" {
		return nil, errors.New("只能打开 https:// 链接")
	}
	if u.User != nil {
		return nil, errors.New("链接里不能带账号或密码")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		if !public(ip) {
			return nil, errInternal
		}
	} else if !strings.Contains(host, ".") || numericHost.MatchString(host) {
		return nil, errInternal
	} else {
		for _, tail := range []string{".localhost", ".local", ".lan", ".internal", ".home.arpa"} {
			if strings.HasSuffix(host, tail) {
				return nil, errInternal
			}
		}
	}
	u.Fragment, u.RawFragment = "", ""
	return u, nil
}

// numericHost is an IPv4 address in one of its odd spellings (0x7f.1,
// 0177.0.0.1), which some resolvers accept.
var numericHost = regexp.MustCompile(`^(?:0x[0-9a-f]*|[0-9]+)(?:\.(?:0x[0-9a-f]*|[0-9]+))*$`)

// guard picks the way out for each request, redirects included, and refuses
// one that would land inside.
type guard struct {
	proxy  func(*url.URL) (*url.URL, error)
	direct *http.Transport
}

func newGuard(proxy func(*url.URL) (*url.URL, error)) *guard {
	d := &net.Dialer{Timeout: 20 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		// The address actually dialled: a name that answers differently the
		// second time gains nothing.
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !dialable(ap.Addr()) {
			return errInternal
		}
		return nil
	}}
	return &guard{proxy: proxy, direct: &http.Transport{DialContext: d.DialContext, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: time.Minute, DisableKeepAlives: true}}
}

func (g *guard) RoundTrip(r *http.Request) (*http.Response, error) {
	if _, err := CheckLink(r.URL.String()); err != nil {
		return nil, err
	}
	var via *url.URL
	if g.proxy != nil {
		var err error
		if via, err = g.proxy(r.URL); err != nil {
			return nil, err
		}
	}
	if via == nil {
		return g.direct.RoundTrip(r)
	}
	// The proxy looks the name up and connects; check what can be seen from
	// here. A name only the proxy can resolve goes on to it.
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", r.URL.Hostname())
	cancel()
	if err == nil {
		for _, ip := range addrs {
			if !dialable(ip) {
				return nil, errInternal
			}
		}
	}
	t := &http.Transport{Proxy: http.ProxyURL(via), ForceAttemptHTTP2: true, TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: time.Minute, DisableKeepAlives: true}
	return t.RoundTrip(r)
}

func (f Fetcher) client() *http.Client {
	rt := f.RoundTripper
	if rt == nil {
		rt = newGuard(f.Proxy)
	}
	return &http.Client{Transport: rt, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("链接跳转次数太多")
		}
		_, err := CheckLink(r.URL.String())
		return err
	}}
}

type statusError int

func (e statusError) Error() string {
	switch int(e) {
	case http.StatusNotFound, http.StatusGone:
		return "链接不存在，可能已经被撤回"
	case http.StatusUnauthorized, http.StatusForbidden:
		return "这个链接没有公开，读取不到"
	}
	return fmt.Sprintf("读取链接失败（HTTP %d）", int(e))
}

func (f Fetcher) get(ctx context.Context, link, accept string) ([]byte, error) {
	u, err := CheckLink(link)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Alcove")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	res, err := f.client().Do(req)
	if err != nil {
		switch {
		case errors.Is(err, errInternal):
			return nil, errInternal
		case errors.Is(ctx.Err(), context.Canceled):
			return nil, errors.New("已取消")
		case errors.Is(err, context.DeadlineExceeded):
			return nil, errors.New("读取链接超时，请检查网络后重试")
		}
		var ue *url.Error // its text repeats the whole link
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("读取链接失败：%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, statusError(res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxDocument+1))
	if err != nil {
		return nil, fmt.Errorf("读取链接失败：%w", err)
	}
	if len(b) > maxDocument {
		return nil, errors.New("分享的内容太大，已停止读取")
	}
	return b, nil
}

var gistID = regexp.MustCompile(`^[0-9a-fA-F]{20,40}$`)

// gistOf is the Gist a gist.github.com link names.
func gistOf(u *url.URL) (id string, ok bool) {
	if !strings.EqualFold(u.Hostname(), "gist.github.com") {
		return "", false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	for _, seg := range segs[:min(len(segs), 2)] {
		if gistID.MatchString(seg) {
			return seg, true
		}
	}
	return "", false
}

// Fetch reads and checks what link holds. No credential is ever sent.
func (f Fetcher) Fetch(ctx context.Context, link string) (*Package, error) {
	u, err := CheckLink(link)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	id, isGist := gistOf(u)
	if !isGist {
		b, err := f.get(ctx, u.String(), "")
		if err != nil {
			return nil, err
		}
		pkg, err := Decode(b)
		if !errors.Is(err, errNotShare) {
			return pkg, err
		}
		// A share's page names the document next to it.
		doc, ok := documentOf(u, b)
		if !ok {
			return nil, err
		}
		if b, err = f.get(ctx, doc, ""); err != nil {
			return nil, err
		}
		return Decode(b)
	}
	b, err := f.gist(ctx, id)
	if err != nil {
		return nil, err
	}
	return Decode(b)
}

func (f Fetcher) gist(ctx context.Context, id string) ([]byte, error) {
	b, err := f.get(ctx, "https://api.github.com/gists/"+id, "application/vnd.github+json")
	var status statusError
	if errors.As(err, &status) && (status == http.StatusForbidden || status == http.StatusTooManyRequests) {
		// Reading without an account is limited per hour; the file itself
		// is not.
		return f.get(ctx, "https://gist.github.com/"+id+"/raw/"+FileName, "")
	}
	if err != nil {
		return nil, err
	}
	var out struct {
		Files map[string]struct {
			Content   string `json:"content"`
			Truncated bool   `json:"truncated"`
			RawURL    string `json:"raw_url"`
		} `json:"files"`
	}
	if json.Unmarshal(b, &out) != nil {
		return nil, errNotShare
	}
	file, ok := out.Files[FileName]
	if !ok {
		return nil, errNotShare
	}
	if !file.Truncated {
		return []byte(file.Content), nil
	}
	return f.get(ctx, file.RawURL, "")
}

// alternate is how a share's page names its document.
var alternate = regexp.MustCompile(`<link rel="alternate" type="` + regexp.QuoteMeta(MediaType) + `" href="([^"<>]+)"`)

// documentOf is the document a share's page at u names: on the same host.
func documentOf(u *url.URL, page []byte) (string, bool) {
	m := alternate.FindSubmatch(page)
	if m == nil {
		return "", false
	}
	doc, err := u.Parse(html.UnescapeString(string(m[1])))
	if err != nil || doc.Scheme != "https" || !strings.EqualFold(doc.Host, u.Host) {
		return "", false
	}
	return doc.String(), true
}

// deepLink is the start of the alcove:// link that opens a share in Alcove.
const deepLink = "alcove://skills/open?link="

// DeepLink is the alcove:// link that opens link in Alcove.
func DeepLink(link string) string { return deepLink + url.QueryEscape(link) }

// FromDeepLink is the share link an alcove://skills/open link carries.
func FromDeepLink(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "alcove") || u.Host != "skills" || strings.Trim(u.Path, "/") != "open" {
		return "", false
	}
	link := u.Query().Get("link")
	return link, link != ""
}

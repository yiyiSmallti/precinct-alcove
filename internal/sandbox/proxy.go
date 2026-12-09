package sandbox

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// innerProxyPort is where a Linux sandbox's processes find the proxy: the
// init process forwards 127.0.0.1:innerProxyPort in the sandbox's network
// namespace to the host's Unix socket.
const innerProxyPort = 3128

// validateNetwork checks permissions.network entries.
func validateNetwork(list []string) error {
	for _, e := range list {
		h := strings.TrimPrefix(e, "*.")
		if e == "*" {
			continue
		}
		if h == "" || strings.ContainsAny(h, "*/:@ \t") || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") {
			return fmt.Errorf("网络白名单项无效：%q（写域名，如 api.github.com 或 *.github.com）", e)
		}
	}
	return nil
}

// allowed reports whether host matches the allow list: an exact name, a
// "*.domain" entry for any subdomain of domain, or "*".
func allowed(list []string, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, e := range list {
		e = strings.ToLower(e)
		switch {
		case e == "*":
			return true
		case strings.HasPrefix(e, "*."):
			if strings.HasSuffix(host, e[1:]) {
				return true
			}
		case host == e:
			return true
		}
	}
	return false
}

// exactly reports whether host is listed by name, not through a wildcard.
func exactly(list []string, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, e := range list {
		if strings.ToLower(e) == host {
			return true
		}
	}
	return false
}

// internal reports addresses a wildcard or "*" entry must not reach: the
// device itself and its local networks.
func internal(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast()
}

// proxy is the per-sandbox HTTP(S) proxy on the host: CONNECT for HTTPS and
// absolute-form requests for plain HTTP, admitted by host name only.
type proxy struct {
	ln    net.Listener
	srv   *http.Server
	inner bool
	up    Upstream
	allow []string
	log   func(host string, allowed bool, why string)
	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

func startProxy(ctx context.Context, runDir string, allow []string, up func(context.Context) (Upstream, error), log func(string, bool, string), overUnix bool) (*proxy, error) {
	p := &proxy{allow: allow, log: log, inner: overUnix, conns: map[net.Conn]struct{}{}}
	if up != nil {
		u, err := up(ctx)
		if err != nil {
			return nil, fmt.Errorf("读取网络代理设置失败：%w", err)
		}
		for _, x := range []*url.URL{u.HTTP, u.HTTPS} {
			if x != nil && x.Scheme != "http" {
				return nil, errors.New("沙盒的上游网络代理只支持 http://")
			}
		}
		p.up = u
	}
	var err error
	if overUnix {
		p.ln, err = net.Listen("unix", filepath.Join(runDir, "proxy.sock"))
	} else {
		p.ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return nil, fmt.Errorf("沙盒网络代理启动失败：%w", err)
	}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second}
	go p.srv.Serve(p.ln)
	return p, nil
}

// url is what HTTP(S)_PROXY says inside the sandbox.
func (p *proxy) url() string {
	if p.inner {
		return fmt.Sprintf("http://127.0.0.1:%d", innerProxyPort)
	}
	return "http://" + p.ln.Addr().String()
}

// port is the host TCP port (Seatbelt allows only it).
func (p *proxy) port() int {
	if a, ok := p.ln.Addr().(*net.TCPAddr); ok {
		return a.Port
	}
	return 0
}

// socket is the Unix socket path (Linux).
func (p *proxy) socket() string { return p.ln.Addr().String() }

func (p *proxy) close() {
	p.srv.Close()
	p.mu.Lock()
	for c := range p.conns {
		c.Close()
	}
	p.mu.Unlock()
}

func (p *proxy) track(c net.Conn, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on {
		p.conns[c] = struct{}{}
	} else {
		delete(p.conns, c)
	}
}

func (p *proxy) deny(w http.ResponseWriter, host string) {
	p.log(host, false, "不在网络白名单")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprintf(w, "alcove sandbox: %s 不在这个 bot 的网络白名单里\n", host)
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.connect(w, r)
		return
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		http.Error(w, "alcove sandbox: 只接受代理形式的请求", http.StatusBadRequest)
		return
	}
	host := r.URL.Hostname()
	if !allowed(p.allow, host) {
		p.deny(w, host)
		return
	}
	p.log(host, true, "http")
	out := r.Clone(r.Context())
	out.RequestURI = ""
	for _, h := range []string{"Proxy-Connection", "Proxy-Authorization", "Connection", "Keep-Alive", "Te", "Trailer", "Upgrade"} {
		out.Header.Del(h)
	}
	tr := &http.Transport{DisableKeepAlives: true}
	port := r.URL.Port()
	if port == "" {
		port = "80"
	}
	if up := p.upstream(p.up.HTTP, host, port); up != nil {
		// The dial goes to the user's own proxy, which is not the bot's
		// target and needs no place in its allow list; the target is
		// still checked.
		if _, err := p.target(r.Context(), host, true); err != nil {
			http.Error(w, "alcove sandbox: "+err.Error(), http.StatusBadGateway)
			return
		}
		tr.Proxy = http.ProxyURL(up)
		tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second}).DialContext
	} else {
		tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
			h, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return p.direct(ctx, h, port)
		}
	}
	resp, err := tr.RoundTrip(out)
	if err != nil {
		http.Error(w, "alcove sandbox: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	// Flush as data arrives, so streamed responses (SSE) are not held back.
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if err == io.EOF {
			return
		}
		if err != nil {
			// The response already started: abort it, so a cut-off body
			// does not look complete downstream.
			panic(http.ErrAbortHandler)
		}
	}
}

func (p *proxy) connect(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port == "" {
		http.Error(w, "alcove sandbox: CONNECT 需要 host:port", http.StatusBadRequest)
		return
	}
	if !allowed(p.allow, host) {
		p.deny(w, host)
		return
	}
	target, err := p.dial(r.Context(), host, port)
	if err != nil {
		p.log(host, true, "连接失败："+err.Error())
		http.Error(w, "alcove sandbox: "+err.Error(), http.StatusBadGateway)
		return
	}
	p.log(host, true, "connect")
	hj, ok := w.(http.Hijacker)
	if !ok {
		target.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		target.Close()
		return
	}
	p.track(client, true)
	p.track(target, true)
	defer func() {
		p.track(client, false)
		p.track(target, false)
		client.Close()
		target.Close()
	}()
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}
	// Pass half-closes on, so a response after the client's EOF arrives.
	done := make(chan struct{}, 2)
	go func() { io.Copy(target, buf); closeWrite(target); done <- struct{}{} }()
	go func() { io.Copy(client, target); closeWrite(client); done <- struct{}{} }()
	<-done
	<-done
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite()
	} else {
		c.Close()
	}
}

// target checks where host:port may go and returns the addresses to dial
// (nil for a name left to the user's proxy to resolve). A host admitted
// only through a wildcard or "*" may not reach this device or its local
// networks, whether the proxy dials it itself or hands it to the user's
// proxy: that proxy is trusted, its targets are not.
func (p *proxy) target(ctx context.Context, host string, viaUpstream bool) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if internal(ip) && !exactly(p.allow, host) {
			p.log(host, false, "本机或内网地址")
			return nil, fmt.Errorf("%s 是本机或内网地址，只有原样列进白名单才放行", host)
		}
		return []net.IP{ip}, nil
	}
	if exactly(p.allow, host) {
		if viaUpstream {
			return nil, nil
		}
	} else if h := strings.TrimSuffix(strings.ToLower(host), "."); h == "localhost" || strings.HasSuffix(h, ".localhost") {
		p.log(host, false, "本机地址")
		return nil, fmt.Errorf("%s 是本机地址，只有按名字列进白名单才放行", host)
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		if viaUpstream {
			// Names only the user's proxy can resolve (no DNS here) go on to it.
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return nil, errors.New("解析不到地址")
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if internal(a.IP) && !exactly(p.allow, host) {
			p.log(host, false, "解析到本机或内网地址 "+a.IP.String())
			return nil, fmt.Errorf("%s 解析到本机或内网地址，只有按名字列进白名单才放行", host)
		}
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// direct connects to host:port itself; the checked address is the one
// dialled.
func (p *proxy) direct(ctx context.Context, host, port string) (net.Conn, error) {
	ips, err := p.target(ctx, host, false)
	if err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: 30 * time.Second}
	var last error
	for _, ip := range ips {
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// upstream is the user's proxy u for host:port, or nil when it goes direct.
func (p *proxy) upstream(u *url.URL, host, port string) *url.URL {
	if u == nil || (p.up.Bypass != nil && p.up.Bypass(host, port)) {
		return nil
	}
	return u
}

// dial opens a tunnel to host:port directly or through the user's HTTPS proxy.
func (p *proxy) dial(ctx context.Context, host, port string) (net.Conn, error) {
	up := p.upstream(p.up.HTTPS, host, port)
	if up == nil {
		return p.direct(ctx, host, port)
	}
	if _, err := p.target(ctx, host, true); err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(host, port)
	d := &net.Dialer{Timeout: 30 * time.Second}
	c, err := d.DialContext(ctx, "tcp", up.Host)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(30 * time.Second))
	req := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\n"
	if u := up.User; u != nil {
		pw, _ := u.Password()
		req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(u.Username()+":"+pw)) + "\r\n"
	}
	if _, err := c.Write([]byte(req + "\r\n")); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		c.Close()
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		c.Close()
		return nil, errors.New("上游代理拒绝：" + resp.Status)
	}
	c.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &bufConn{Conn: c, r: br}, nil
	}
	return c, nil
}

type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

package connectors

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"

	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

type object = map[string]any

// failure is an error that may be shown: it never holds a URL, a header or
// the platform's raw words, any of which can contain a token.
type failure struct {
	kind int
	text string
}

const (
	temporary    = iota // the same call may work later
	refused             // this call never will
	unauthorized        // nothing will, until the credentials change
)

const (
	unreachable = "连不上平台，请检查网络和代理"
	badToken    = "令牌无效或已失效，请重新填写"
	dropped     = "连接断开"
)

func (f *failure) Error() string { return f.text }

func fail(kind int, text string) error { return &failure{kind, text} }
func malformed() error                 { return fail(temporary, "平台的回应无法识别") }

func isKind(err error, kind int) bool {
	var f *failure
	return errors.As(err, &f) && f.kind == kind
}

// run keeps the connection up until the link is stopped.
func (l *link) run() {
	l.refreshClient()
	l.resume()
	go l.outgoing()
	for delay := time.Second; l.ctx.Err() == nil; delay = min(delay*2, time.Minute) {
		l.up = time.Time{}
		err := l.p.serve()
		if l.ctx.Err() != nil {
			return
		}
		if !l.up.IsZero() && time.Since(l.up) > 30*time.Second {
			delay = time.Second
		}
		wait, text := delay, dropped
		var f *failure
		if errors.As(err, &f) {
			text = f.text
		}
		if isKind(err, unauthorized) {
			wait = 10 * time.Minute
		} else {
			text += fmt.Sprintf("，%d 秒后重连", int(wait.Seconds()))
		}
		l.status(false, text)
		pause(l.ctx, wait+time.Duration(rand.Int64N(int64(wait)/5+1)))
		// The user's proxy may be another by now.
		l.refreshClient()
	}
}

// ready is called from serve once messages can arrive.
func (l *link) ready(text string) {
	l.up = time.Now()
	l.status(true, text)
}

func (l *link) refreshClient() {
	proxy := l.manager.proxy(l.ctx)
	l.proxy = proxy
	old := l.http.Swap(&http.Client{
		Transport: &http.Transport{
			Proxy:               func(r *http.Request) (*url.URL, error) { return proxy(r.URL) },
			ForceAttemptHTTP2:   !netproxy.HTTP1(),
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     90 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})
	if old != nil {
		old.CloseIdleConnections()
	}
}

// api calls the platform and decodes its JSON answer into out, also when the
// call failed, so the caller can tell why.
func (l *link) api(ctx context.Context, method, path, auth string, in, out any) error {
	return l.apiFor(ctx, 20*time.Second, method, path, auth, in, out)
}

func (l *link) apiFor(ctx context.Context, limit time.Duration, method, path, auth string, in, out any) error {
	var data []byte
	if in != nil {
		data, _ = json.Marshal(in)
	}
	for tries := 0; ; tries++ {
		status, retry, err := l.once(ctx, limit, method, path, auth, data, out)
		switch {
		case err != nil:
			return err
		case status == http.StatusTooManyRequests:
			if tries < 3 && retry <= time.Minute && pause(ctx, retry) {
				continue
			}
			return fail(temporary, "平台限制了发送频率")
		case status == http.StatusUnauthorized:
			return fail(unauthorized, badToken)
		case status == http.StatusForbidden:
			return fail(refused, "机器人没有权限做这件事，请检查应用权限")
		case status >= 500:
			return fail(temporary, "平台暂时不可用")
		case status/100 != 2:
			return fail(refused, "平台拒绝了请求（"+strconv.Itoa(status)+"）")
		}
		return nil
	}
}

func (l *link) once(ctx context.Context, limit time.Duration, method, path, auth string, data []byte, out any) (int, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, l.base+path, bytes.NewReader(data))
	if err != nil {
		return 0, 0, malformed()
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	req.Header.Set("User-Agent", "Alcove/1.0")
	res, err := l.http.Load().Do(req)
	if err != nil {
		return 0, 0, fail(temporary, unreachable)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return 0, 0, fail(temporary, unreachable)
	}
	if res.StatusCode == http.StatusTooManyRequests {
		var why struct {
			After      float64 `json:"retry_after"`
			Parameters struct {
				After float64 `json:"retry_after"`
			} `json:"parameters"`
		}
		_ = json.Unmarshal(body, &why)
		header, _ := strconv.ParseFloat(res.Header.Get("Retry-After"), 64)
		secs := min(3600, max(why.After, why.Parameters.After, header, 0.5))
		return res.StatusCode, time.Duration(secs * float64(time.Second)), nil
	}
	if out != nil && json.Unmarshal(body, out) != nil && res.StatusCode/100 == 2 {
		return 0, 0, malformed()
	}
	return res.StatusCode, 0, nil
}

// idleConn fails a read that has waited longer than idle. The websocket
// library answers pings without telling us, so this is the one place that
// sees whether the connection is alive at all.
type idleConn struct {
	net.Conn
	idle atomic.Int64
}

func (c *idleConn) Read(b []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(time.Duration(c.idle.Load())))
	return c.Conn.Read(b)
}

func (c *idleConn) Write(b []byte) (int, error) {
	_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.Conn.Write(b)
}

// socket is a websocket client connection, closed when the link stops.
type socket struct {
	ws      *websocket.Conn
	raw     *idleConn
	release func() bool
}

func (s *socket) close() {
	s.release()
	s.raw.Close()
}

func (s *socket) send(v any) error {
	if websocket.JSON.Send(s.ws, v) != nil {
		return fail(temporary, dropped)
	}
	return nil
}

func (s *socket) receive(v any) error {
	if websocket.JSON.Receive(s.ws, v) != nil {
		return fail(temporary, dropped)
	}
	return nil
}

var pingFrame = websocket.Codec{Marshal: func(any) ([]byte, byte, error) { return nil, websocket.PingFrame, nil }}

func (s *socket) ping() error { return pingFrame.Send(s.ws, nil) }

// dial opens a websocket through the user's proxy, which the library's own
// dialer knows nothing about.
func (l *link) dial(raw string) (*socket, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || !(u.Scheme == "wss" || u.Scheme == "ws" && loopback(u)) {
		return nil, malformed()
	}
	cfg, err := websocket.NewConfig(raw, "https://"+u.Host)
	if err != nil {
		return nil, malformed()
	}
	ctx, cancel := context.WithTimeout(l.ctx, 20*time.Second)
	defer cancel()
	conn, err := l.dialTCP(ctx, u)
	if err != nil {
		return nil, fail(temporary, unreachable)
	}
	s := &socket{raw: &idleConn{Conn: conn}}
	s.raw.idle.Store(int64(20 * time.Second))
	s.release = context.AfterFunc(l.ctx, func() { conn.Close() })
	if s.ws, err = websocket.NewClient(cfg, s.raw); err != nil {
		s.close()
		return nil, fail(temporary, "平台没有接受长连接")
	}
	s.ws.MaxPayloadBytes = 4 << 20
	return s, nil
}

func (l *link) dialTCP(ctx context.Context, u *url.URL) (net.Conn, error) {
	as := *u
	as.Scheme = "https"
	port := "443"
	if u.Scheme == "ws" {
		as.Scheme, port = "http", "80"
	}
	if u.Port() != "" {
		port = u.Port()
	}
	target := net.JoinHostPort(u.Hostname(), port)
	via, err := l.proxy(&as)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	var conn net.Conn
	if via == nil {
		conn, err = d.DialContext(ctx, "tcp", target)
	} else {
		conn, err = tunnel(ctx, &d, via, target)
	}
	if err != nil || u.Scheme == "ws" {
		return conn, err
	}
	secure := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), NextProtos: []string{"http/1.1"}})
	if err = secure.HandshakeContext(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return secure, nil
}

// tunnel opens a connection to target through an HTTP proxy, the one kind
// the network settings know.
func tunnel(ctx context.Context, d *net.Dialer, via *url.URL, target string) (net.Conn, error) {
	if via.Scheme != "http" {
		return nil, errors.New("unsupported proxy")
	}
	host := via.Host
	if via.Port() == "" {
		host = net.JoinHostPort(via.Hostname(), "80")
	}
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	defer context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })()
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: http.Header{}}
	if via.User != nil {
		pass, _ := via.User.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(via.User.Username()+":"+pass)))
	}
	if err = req.Write(conn); err == nil {
		br := bufio.NewReader(conn)
		var res *http.Response
		if res, err = http.ReadResponse(br, req); err == nil && (res.StatusCode != http.StatusOK || br.Buffered() > 0) {
			err = errors.New("proxy refused the tunnel")
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// listen reads s until it fails, beating every period. Two missed beats end
// the connection, also after the computer slept.
func (l *link) listen(s *socket, period time.Duration, beat, read func() error) error {
	s.raw.idle.Store(int64(period*2 + 15*time.Second))
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(period)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if beat() != nil {
					s.raw.Close()
					return
				}
			}
		}
	}()
	for {
		if err := read(); err != nil {
			return err
		}
	}
}

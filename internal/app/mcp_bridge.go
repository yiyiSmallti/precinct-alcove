package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

func validMCPAddress(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"))
}

func (a *App) bridgeKey(v MCPServer) string {
	return fmt.Sprintf("mcp/bridge/%x", sha256.Sum256([]byte(a.Layout.Root+"\x00"+v.BridgeID)))
}

func bridgeDigest(v MCPServer) []byte {
	v.Off, v.On = nil, nil
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return sum[:]
}

// A command line supplied by another program must not be able to redirect
// stored credentials by supplying its own mcp.json or swapping a URL.
func (a *App) bindBridge(v MCPServer) error {
	if v.BridgeID == "" {
		return nil
	}
	return a.cfg.Secrets.Set(a.bridgeKey(v), bridgeDigest(v))
}

func RunMCPBridge(root, id string) error {
	if !filepath.IsAbs(root) || id == "" {
		return errors.New("无效的 MCP 分发参数")
	}
	a := &App{Layout: paths.Layout{Root: root}, cfg: Config{Secrets: credentials.MygoSecrets{}}}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { // a blocked read of stdin does not see the signal
		<-ctx.Done()
		time.Sleep(3 * time.Second)
		os.Exit(1)
	}()
	return a.runBridge(ctx, id, os.Stdin, os.Stdout)
}

func (a *App) runBridge(ctx context.Context, id string, in io.Reader, out io.Writer) error {
	f, err := a.readMCPFile()
	if err != nil {
		return err
	}
	for _, v := range f.Servers {
		if v.BridgeID != id || id == "" {
			continue
		}
		pin, err := a.cfg.Secrets.Get(a.bridgeKey(v))
		if err != nil || !bytes.Equal(pin, bridgeDigest(v)) {
			return errors.New("无法验证分发配置，请在 Alcove 重新保存服务")
		}
		env, headers, err := a.mcpValues("", v)
		if err != nil {
			return err
		}
		if v.Type == MCPStdio {
			cmd := exec.CommandContext(ctx, v.Command, v.Args...)
			cmd.Env = probeEnv(env)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, os.Stderr
			return cmd.Run()
		}
		b := &httpBridge{app: a, server: v, headers: headers, out: out,
			client: &http.Client{CheckRedirect: noMCPRedirect}}
		return b.run(ctx, in)
	}
	return errors.New("MCP 服务已撤回或删除")
}

// httpBridge carries one client's stdio to a streamable HTTP server. A
// failed call is answered with an error; the client keeps its connection.
type httpBridge struct {
	app     *App
	server  MCPServer
	headers map[string]string
	client  *http.Client

	outMu sync.Mutex
	out   io.Writer

	reopening sync.Mutex
	mu        sync.Mutex // guards what follows
	session   string
	protocol  string
	opened    int             // sessions so far
	hello     json.RawMessage // the client's initialize, sent again after a session is lost
}

type mcpMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

func (b *httpBridge) run(ctx context.Context, in io.Reader) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var calls sync.WaitGroup
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		raw := bytes.Clone(bytes.TrimSpace(sc.Bytes()))
		if len(raw) == 0 {
			continue
		}
		var msg mcpMessage
		if json.Unmarshal(raw, &msg) != nil {
			return errors.New("MCP 消息格式错误")
		}
		if msg.Method == "initialize" {
			b.mu.Lock()
			b.hello, b.session, b.protocol = raw, "", ""
			b.mu.Unlock()
		}
		// Everything but a call goes in order; a call must not hold up its
		// own cancellation.
		if len(msg.ID) > 0 && msg.Method != "" && msg.Method != "initialize" {
			calls.Go(func() { b.forward(ctx, raw, msg) })
			continue
		}
		b.forward(ctx, raw, msg)
		if msg.Method == "notifications/initialized" {
			go b.listen(ctx)
		}
	}
	// The client has gone; give answers on their way a moment.
	done := make(chan struct{})
	go func() { calls.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	case <-ctx.Done():
	}
	b.close()
	return sc.Err()
}

func (b *httpBridge) write(raw []byte) {
	var line bytes.Buffer
	if json.Compact(&line, raw) != nil {
		return
	}
	line.WriteByte('\n')
	b.outMu.Lock()
	defer b.outMu.Unlock()
	_, _ = line.WriteTo(b.out)
}

func (b *httpBridge) forward(ctx context.Context, raw []byte, msg mcpMessage) {
	b.mu.Lock()
	opened := b.opened
	b.mu.Unlock()
	answer, err := b.send(ctx, raw, msg)
	var status *mcpStatusError
	if errors.As(err, &status) && status.code == http.StatusNotFound && msg.Method != "initialize" {
		// The server dropped the session without running the message.
		if b.reopen(ctx, opened) == nil {
			answer, err = b.send(ctx, raw, msg)
		}
	}
	switch {
	case len(msg.ID) == 0 || msg.Method == "":
	case err != nil:
		answer, _ = json.Marshal(agentMap{"jsonrpc": "2.0", "id": msg.ID,
			"error": agentMap{"code": -32000, "message": err.Error()}})
		b.write(answer)
	default:
		b.write(answer)
	}
}

// send posts one message and returns the answer to a call. Other messages
// the server sends before it, progress and questions, go straight through.
func (b *httpBridge) send(ctx context.Context, raw []byte, msg mcpMessage) (json.RawMessage, error) {
	res, err := b.do(ctx, http.MethodPost, raw)
	if err != nil {
		return nil, err
	}
	if id := res.Header.Get("Mcp-Session-Id"); id != "" {
		b.mu.Lock()
		b.session = id
		b.mu.Unlock()
	}
	id := msg.ID
	if msg.Method == "" {
		id = nil // the client answering the server
	}
	answer, err := mcpHTTPAnswer(res, id, b.write)
	if err == nil && msg.Method == "initialize" {
		b.mu.Lock()
		b.protocol = initializeVersion(answer)
		b.opened++
		b.mu.Unlock()
	}
	return answer, err
}

// do sends a request with the saved credentials, renewing an OAuth token the
// server refuses once.
func (b *httpBridge) do(ctx context.Context, method string, body []byte) (*http.Response, error) {
	refused := ""
	for {
		req, err := http.NewRequestWithContext(ctx, method, b.server.URL, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		for k, val := range b.headers {
			req.Header.Set(k, val)
		}
		token := ""
		if b.server.OAuth {
			if token, err = b.app.oauthAccess(ctx, b.server, refused); err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Accept", "text/event-stream")
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
		}
		b.mu.Lock()
		session, protocol := b.session, b.protocol
		b.mu.Unlock()
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
		}
		if protocol != "" {
			req.Header.Set("MCP-Protocol-Version", protocol)
		}
		res, err := b.client.Do(req)
		if err != nil {
			return nil, errors.New("无法连接 MCP 服务")
		}
		if res.StatusCode != http.StatusUnauthorized || token == "" || refused != "" {
			return res, nil
		}
		res.Body.Close()
		refused = token
	}
}

// reopen replays the client's handshake, once for all calls that lost the
// same session.
func (b *httpBridge) reopen(ctx context.Context, opened int) error {
	b.reopening.Lock()
	defer b.reopening.Unlock()
	b.mu.Lock()
	hello, current := b.hello, b.opened
	if current == opened {
		b.session, b.protocol = "", ""
	}
	b.mu.Unlock()
	if current != opened {
		return nil
	}
	if hello == nil {
		return errors.New("MCP 会话还没有开始")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(hello, &fields); err != nil {
		return err
	}
	fields["id"] = json.RawMessage(`"alcove-reconnect"`)
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := b.send(ctx, raw, mcpMessage{ID: fields["id"], Method: "initialize"}); err != nil {
		return err
	}
	_, err = b.send(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), mcpMessage{})
	return err
}

// listen carries what the server says on its own, such as a changed tool
// list. Servers without that stream answer 405.
func (b *httpBridge) listen(ctx context.Context) {
	for ctx.Err() == nil {
		res, err := b.do(ctx, http.MethodGet, nil)
		if err == nil {
			if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
				res.Body.Close()
				return
			}
			_ = readMCPEvents(res.Body, func(data []byte) bool { b.write(data); return false })
			res.Body.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// close ends the session on the server, as far as it listens.
func (b *httpBridge) close() {
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	if session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if res, err := b.do(ctx, http.MethodDelete, nil); err == nil {
		res.Body.Close()
	}
}

func noMCPRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type mcpStatusError struct{ code int }

func (e *mcpStatusError) Error() string {
	switch e.code {
	case http.StatusUnauthorized:
		return "服务要求登录（HTTP 401），请用浏览器登录，或检查请求头里的令牌"
	case http.StatusForbidden:
		return "服务拒绝访问（HTTP 403），请检查账号或令牌的权限"
	}
	return fmt.Sprintf("服务返回 HTTP %d", e.code)
}

// Stop reading SSE as soon as the response arrives. Some servers hold the
// connection open after replying. A notification can return a bodyless 202.
// other, if set, gets the messages that come before the answer.
func mcpHTTPAnswer(res *http.Response, id json.RawMessage, other func([]byte)) (json.RawMessage, error) {
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, &mcpStatusError{res.StatusCode}
	}
	if len(id) == 0 {
		return nil, nil
	}
	matches := func(data []byte) bool {
		var msg struct {
			ID, Result, Error json.RawMessage
			Method            string
		}
		return json.Unmarshal(data, &msg) == nil && msg.Method == "" && bytes.Equal(msg.ID, id) && (len(msg.Error) > 0 || len(msg.Result) > 0)
	}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		var answer []byte
		err := readMCPEvents(res.Body, func(data []byte) bool {
			if matches(data) {
				answer = data
				return true
			}
			if other != nil {
				other(data)
			}
			return false
		})
		if answer != nil {
			return answer, nil
		}
		if err != nil {
			return nil, errors.New("服务在回应前断开了连接")
		}
	} else {
		data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
		if err != nil {
			return nil, err
		}
		if matches(data) {
			return data, nil
		}
	}
	return nil, errors.New("服务没有返回匹配的 MCP 响应")
}

// readMCPEvents gives each event's data to got until it returns true.
func readMCPEvents(r io.Reader, got func([]byte) bool) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 16<<20)
	var data []byte
	for sc.Scan() {
		if b, ok := bytes.CutPrefix(sc.Bytes(), []byte("data:")); ok {
			data = append(append(data, bytes.TrimPrefix(b, []byte(" "))...), '\n')
			continue
		}
		if len(sc.Bytes()) == 0 && len(data) > 0 {
			if got(bytes.TrimSpace(data)) {
				return nil
			}
			data = nil
		}
	}
	if len(data) > 0 {
		got(bytes.TrimSpace(data))
	}
	return sc.Err()
}

func (a *App) mcpAuthHeaders(ctx context.Context, v MCPServer, headers map[string]string) error {
	if !v.OAuth {
		return nil
	}
	token, err := a.oauthAccess(ctx, v, "")
	if err == nil {
		headers["Authorization"] = "Bearer " + token
	}
	return err
}

func initializeVersion(raw []byte) string {
	var reply struct {
		Result struct{ ProtocolVersion string }
	}
	if json.Unmarshal(raw, &reply) != nil {
		return ""
	}
	return reply.Result.ProtocolVersion
}

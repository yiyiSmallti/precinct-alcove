// Package acp runs a single local Agent Client Protocol session over stdio.
// Each session owns its process. No host file or shell RPCs are advertised.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

type Config struct {
	Command, Dir, Resume string
	Args, Env            []string
	Update               func(Update)
	Permission           func(context.Context, Permission) string
	AuthMethods          []string
	// AskMode, when set, is the mode the session is put in before it is
	// used, so that the agent asks before it acts whatever its own default
	// is. AskConfig names the option that holds it; "" is the session's mode.
	AskMode, AskConfig string
}

type Client struct {
	rpc          *jsonrpc.Conn
	close        func()
	exited       chan struct{}
	config       Config
	mu           sync.Mutex
	id           string
	turn         context.Context
	loaded       bool
	prompted     bool      // a turn was sent on this connection
	replay       time.Time // when the agent last said something of the loaded session
	history      map[string][]Update
	capabilities PromptCapabilities
}

type PromptCapabilities struct{ Image, Audio, EmbeddedContext bool }
type Permission struct {
	SessionID string
	ToolCall  Tool
	Options   []struct{ OptionID, Name, Kind string }
}
type Session struct {
	SessionID string
	Options
	History []Update
	Prompt  PromptCapabilities
}

func Start(ctx context.Context, cfg Config) (*Client, Session, error) {
	var empty Session
	if !filepath.IsAbs(cfg.Dir) || !filepath.IsAbs(cfg.Command) {
		return nil, empty, errors.New("工作目录和命令必须使用绝对路径")
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	if runtime.GOOS == "windows" && (strings.EqualFold(filepath.Ext(cfg.Command), ".cmd") || strings.EqualFold(filepath.Ext(cfg.Command), ".bat")) {
		for _, w := range append([]string{cfg.Command}, cfg.Args...) {
			if strings.ContainsAny(w, "&|<>()^%!\r\n\"") {
				return nil, empty, errors.New("批处理参数包含特殊字符")
			}
		}
		cmd = exec.Command("cmd.exe", append([]string{"/d", "/c", cfg.Command}, cfg.Args...)...)
	}
	cmd.Dir, cmd.Env = cfg.Dir, cfg.Env
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, empty, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, empty, err
	}
	proctree.OwnProcessGroup(cmd)
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, empty, err
	}
	proctree.Contain(cmd)
	life, end := context.WithCancel(context.Background())
	cfg.Args, cfg.Env = nil, nil
	c := &Client{config: cfg, history: make(map[string][]Update), exited: make(chan struct{}), id: cfg.Resume}
	c.close = sync.OnceFunc(func() { end(); _ = proctree.KillTree(cmd); in.Close(); out.Close() })
	c.rpc = jsonrpc.New(out, in, c)
	go func() {
		_ = c.rpc.Serve(life)
		c.Close()
		_ = cmd.Wait()
		close(c.exited)
	}()
	session, err := c.open(ctx)
	if err == nil {
		err = c.ask(ctx, &session)
	}
	if err != nil {
		c.Close()
		return nil, empty, fmt.Errorf("ACP 会话启动失败，请检查命令、版本和登录状态：%w", err)
	}
	return c, session, nil
}

func (c *Client) Close()                { c.close() }
func (c *Client) Done() <-chan struct{} { return c.exited }

type object = map[string]any

func (c *Client) open(ctx context.Context) (Session, error) {
	var init struct {
		ProtocolVersion   int
		AuthMethods       []struct{ ID string }
		AgentCapabilities struct {
			LoadSession         bool
			PromptCapabilities  PromptCapabilities
			SessionCapabilities struct{ Resume *struct{} }
		}
	}
	var s Session
	if err := c.rpc.Call(ctx, "initialize", object{"protocolVersion": 1, "clientCapabilities": object{}, "clientInfo": object{"name": "alcove", "version": "1"}}, &init); err != nil {
		return s, err
	}
	if init.ProtocolVersion != 1 {
		return s, fmt.Errorf("不支持 ACP 版本 %d", init.ProtocolVersion)
	}
	// Some agents require an explicit choice even for credentials already
	// available to their CLI. Never select an interactive login by default.
chooseAuth:
	for _, allowed := range c.config.AuthMethods {
		for _, offered := range init.AuthMethods {
			if offered.ID == allowed {
				if err := c.rpc.Call(ctx, "authenticate", object{"methodId": allowed}, nil); err != nil {
					return s, err
				}
				break chooseAuth
			}
		}
	}
	caps := init.AgentCapabilities
	c.capabilities = caps.PromptCapabilities
	params := object{"cwd": c.config.Dir, "mcpServers": []any{}}
	method := "session/new"
	if id := c.config.Resume; id != "" {
		params["sessionId"] = id
		switch {
		case caps.LoadSession:
			method = "session/load"
		case caps.SessionCapabilities.Resume != nil:
			method = "session/resume"
		default:
			return s, errors.New("此 Agent 不支持恢复，请新建会话")
		}
	}
	var result struct {
		SessionID string
		Options
	}
	if err := c.rpc.Call(ctx, method, params, &result); err != nil {
		return s, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.id == "" {
		c.id = result.SessionID
	}
	if c.id == "" || result.SessionID != "" && result.SessionID != c.id {
		return s, errors.New("Agent 返回了无效的会话标识")
	}
	c.loaded, c.replay = true, time.Now()
	s = Session{SessionID: c.id, Options: result.Options, Prompt: c.capabilities, History: c.history[c.id]}
	for _, update := range s.History {
		s.Options.Apply(update)
	}
	c.history = nil
	return s, nil
}

// ask puts the session in the mode that asks first. An agent that does not
// offer or confirm it is not used: it might act without asking.
func (c *Client) ask(ctx context.Context, s *Session) error {
	want := c.config.AskMode
	if want == "" {
		return nil
	}
	sel, ok := s.selector(c.config.AskConfig)
	if !ok && c.config.AskConfig != "" {
		return nil
	}
	if !ok || !sel.offers(want) {
		return fmt.Errorf("Agent 没有提供会先询问的权限模式（%s）", want)
	}
	if sel.Current == want {
		return nil
	}
	u, err := c.Select(ctx, sel, want)
	if err != nil {
		return fmt.Errorf("设置权限模式失败：%w", err)
	}
	s.Options.Apply(u)
	if now, ok := s.selector(c.config.AskConfig); u.ConfigOptions != nil && (!ok || now.Current != want) {
		return errors.New("Agent 没有确认权限模式")
	}
	if u.ConfigOptions == nil && sel.ConfigID != "" {
		s.Options.set(sel.ConfigID, want)
	}
	return nil
}

func (c *Client) Notify(method string, raw json.RawMessage) {
	if method != "session/update" {
		return
	}
	var n struct {
		SessionID string
		Update    Update
	}
	if json.Unmarshal(raw, &n) != nil || n.SessionID == "" {
		return
	}
	c.mu.Lock()
	if c.id != "" && n.SessionID != c.id {
		c.mu.Unlock()
		return
	}
	if !c.loaded {
		c.history[n.SessionID] = append(c.history[n.SessionID], n.Update)
		c.mu.Unlock()
		return
	}
	// Older agents go on replaying a loaded session after they answered:
	// that is history the task already shows, not a turn.
	late := c.config.Resume != "" && !c.prompted && n.Update.replayed()
	if late {
		c.replay = time.Now()
	}
	c.mu.Unlock()
	if late {
		return
	}
	if c.config.Update != nil {
		c.config.Update(n.Update)
	}
}

func (c *Client) Request(_ context.Context, method string, raw json.RawMessage) (any, error) {
	if method != "session/request_permission" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "不支持该方法"}
	}
	var req Permission
	if json.Unmarshal(raw, &req) != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "无效的权限请求"}
	}
	outcome := object{"outcome": "cancelled"}
	c.mu.Lock()
	ctx, id := c.turn, c.id
	c.mu.Unlock()
	if ctx != nil && ctx.Err() == nil && req.SessionID == id && c.config.Permission != nil {
		answer := c.config.Permission(ctx, req)
		for _, o := range req.Options {
			if ctx.Err() == nil && answer != "" && o.OptionID == answer {
				outcome = object{"outcome": "selected", "optionId": answer}
				break
			}
		}
	}
	return object{"outcome": outcome}, nil
}

// awaitReplay waits until an agent that goes on replaying a loaded session is
// quiet: once a turn was sent, its history cannot be told from the answer.
func (c *Client) awaitReplay(ctx context.Context) {
	const quiet = 150 * time.Millisecond
	limit := time.Now().Add(time.Second)
	for time.Now().Before(limit) {
		c.mu.Lock()
		rest := quiet - time.Since(c.replay)
		c.mu.Unlock()
		if rest <= 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(rest):
		}
	}
}

// Prompt waits for the agent's final reply, including after cancellation.
// Discard an unresponsive connection rather than interleave two turns.
func (c *Client) Prompt(ctx context.Context, blocks []Block) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	c.mu.Lock()
	if c.turn != nil {
		c.mu.Unlock()
		return "", errors.New("上一轮还未结束")
	}
	turn, end := context.WithCancel(ctx)
	c.turn = turn
	first := c.config.Resume != "" && !c.prompted
	c.mu.Unlock()
	defer func() { end(); c.mu.Lock(); c.turn = nil; c.mu.Unlock() }()
	if first {
		c.awaitReplay(ctx)
	}
	c.mu.Lock()
	c.prompted = true
	c.mu.Unlock()
	var result struct{ StopReason string }
	done := make(chan error, 1)
	go func() {
		done <- c.rpc.Call(context.Background(), "session/prompt", object{"sessionId": c.id, "prompt": blocks}, &result)
	}()
	select {
	case err := <-done:
		return result.StopReason, err
	case <-ctx.Done():
		timeout, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = c.rpc.Notify(timeout, "session/cancel", object{"sessionId": c.id})
		select {
		case <-done:
		case <-timeout.Done():
			c.Close()
		}
		return "cancelled", ctx.Err()
	}
}

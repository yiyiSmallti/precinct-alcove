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
	c.loaded = true
	s = Session{SessionID: c.id, Options: result.Options, Prompt: c.capabilities, History: c.history[c.id]}
	for _, update := range s.History {
		s.Options.Apply(update)
	}
	c.history = nil
	return s, nil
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
	c.mu.Unlock()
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
	c.mu.Unlock()
	defer func() { end(); c.mu.Lock(); c.turn = nil; c.mu.Unlock() }()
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

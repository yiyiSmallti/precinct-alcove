package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

//go:embed chatgpt.mjs
var chatGPTScript string

func (a *App) LoginChatGPT(ctx context.Context, open func(string)) (credentials.ChatGPTAuth, error) {
	// pi-ai offers manual entry when Codex already owns this port. We only
	// accept a local callback, so don't open a login URL for another listener.
	ln, err := net.Listen("tcp4", "127.0.0.1:1455")
	if err != nil {
		return credentials.ChatGPTAuth{}, errors.New("登录端口 1455 被占用，请结束其他登录后重试")
	}
	ln.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return a.runChatGPT(ctx, "", open)
}

// The caller cannot supply an account ID. Only the host's launch decision
// grants a personal Index process access to a specific ChatGPT connection.
func (a *App) chatGPTAccess(runtimeID string) (string, error) {
	p := a.Runtimes.ByID(runtimeID)
	if p == nil || p.Spec.Kind != alrt.KindIndex || p.Spec.Owner != "" || p.Spec.ChatGPTCredential == "" {
		return "", errors.New("当前执行者未连接 ChatGPT")
	}
	return a.accountAccess(p.Spec.ChatGPTCredential)
}

func (a *App) zcodeAccess(runtimeID string) (string, error) {
	p := a.Runtimes.ByID(runtimeID)
	if p == nil || p.Spec.Kind != alrt.KindIndex || p.Spec.Owner != "" || p.Spec.ZCodeCredential == "" {
		return "", errors.New("当前执行者未连接 ZCode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return a.Creds.ZCodeAccess(ctx, p.Spec.ZCodeCredential, nil)
}

func (a *App) accountAccess(id string) (string, error) {
	return a.Creds.ChatGPTAccess(id, func(token string) (credentials.ChatGPTAuth, error) {
		// Once rotation starts, finish saving even if the turn is cancelled.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return a.runChatGPT(ctx, token, nil)
	})
}

// ChatGPTModels lists only the selected local account. Never pass the
// vault's refresh token as a bearer to a generic OpenAI /models endpoint.
func (a *App) ChatGPTModels(ctx context.Context, id string) ([]string, error) {
	access, err := a.accountAccess(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd, err := a.chatGPTCommand(ctx, "models", access)
	if err != nil {
		return nil, err
	}
	data, err := cmd.Output()
	if err != nil {
		return nil, errors.New("无法获取 ChatGPT 模型，请检查网络或重新登录")
	}
	return a.Creds.SaveChatGPTModels(id, data)
}

func (a *App) chatGPTCommand(ctx context.Context, action, secret string) (*exec.Cmd, error) {
	st, err := a.Settings()
	if err != nil {
		return nil, err
	}
	read := a.cfg.ReadSystemProxy
	if read == nil {
		read = netproxy.ReadSystem
	}
	proxy, _, err := netproxy.Resolve(ctx, st.NetworkProxy, os.Environ(), read)
	if err != nil {
		return nil, err
	}
	sdk := filepath.Join(a.cfg.RuntimeModules, "@earendil-works", "pi-ai", "dist", "auth", "oauth", "openai-codex.js")
	if _, err := os.Stat(sdk); err != nil || a.cfg.Node == "" || !filepath.IsAbs(a.cfg.RuntimeModules) {
		return nil, errors.New("缺少 ChatGPT 登录组件，请更新 Alcove")
	}
	cmd := exec.CommandContext(ctx, a.cfg.Node, "--use-env-proxy", "--input-type=module", "--eval", chatGPTScript, sdk, action)
	cmd.Env = append(proxy.Env(), "PI_OAUTH_CALLBACK_HOST=127.0.0.1")
	cmd.Stdin = strings.NewReader(secret)
	return cmd, nil
}

func (a *App) runChatGPT(ctx context.Context, refresh string, open func(string)) (credentials.ChatGPTAuth, error) {
	var empty credentials.ChatGPTAuth
	cmd, err := a.chatGPTCommand(ctx, "auth", refresh)
	if err != nil {
		return empty, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return empty, err
	}
	if err := cmd.Start(); err != nil {
		return empty, errors.New("无法启动 ChatGPT 登录组件")
	}
	dec := json.NewDecoder(out)
	var event struct {
		URL  string
		Auth credentials.ChatGPTAuth
	}
	for dec.Decode(&event) == nil {
		if event.URL != "" && open != nil {
			u, err := url.Parse(event.URL)
			if err == nil && u.Scheme == "https" && u.Host == "auth.openai.com" && u.User == nil && u.Path == "/oauth/authorize" {
				open(event.URL)
			}
			event.URL = ""
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return empty, errors.New("ChatGPT 登录超时或已取消，请重试")
	}
	if err != nil || event.Auth.Access == "" || event.Auth.Refresh == "" {
		if refresh != "" {
			return empty, errors.New("ChatGPT 续期失败，请检查网络或重新登录")
		}
		if cmd.ProcessState.ExitCode() == 13 {
			return empty, errors.New("登录端口 1455 被占用，请结束其他登录后重试")
		}
		return empty, errors.New("ChatGPT 授权未完成，请检查网络后重试")
	}
	return event.Auth, nil
}

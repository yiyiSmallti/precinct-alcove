package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

const CloisterOwner = "@precinct/cloister"

// Credential is a local store ID. Never serialize it into a cloud task.
type OrganizationModel struct {
	Credential string `json:"credential,omitempty"`
	Model      string `json:"model"`
	Effort     string `json:"effort,omitempty"`
}

func (s Settings) OrganizationModel(id string) OrganizationModel {
	if c, ok := s.OrganizationModels[id]; ok {
		return c
	}
	return OrganizationModel{Model: "auto", Effort: s.EffortFor("", "auto")}
}
func (c OrganizationModel) Source() string {
	if c.Credential != "" {
		return "device"
	}
	return "organization"
}
func (c *OrganizationModel) fingerprint() string {
	if c == nil {
		return ""
	}
	return c.Source() + "\n" + c.Credential + "\n"
}

func (a *App) workspaceGrant(ctx context.Context, id string) ([]string, error) {
	w, e := a.Workspaces.Find(id)
	if e != nil || w == nil || ownerKey(w) != CloisterOwner {
		return nil, errors.New("请先选择连廊组织工作区")
	}
	r := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: id, Cwd: w.Dir, Profile: w.Profile, ModelLookup: true})
	env := r.EnvBy[CloisterOwner]
	if !r.Answered[CloisterOwner] || r.Failed[CloisterOwner] != nil || envValue(env, "PRECINCT_ORG_BLOCKED") != "" || envValue(env, "PRECINCT_GATEWAY_URL") == "" || envValue(env, "PRECINCT_GATEWAY_TOKEN") == "" {
		return nil, errors.New("组织工作区授权不可用")
	}
	return env, nil
}
func modelHTTP(ctx context.Context, endpoint, key, session string, data []byte) ([]byte, error) {
	method := "POST"
	if data == nil {
		method = "GET"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("模型地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" && key != "alcove-no-key" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if session != "" {
		req.Header.Set("X-Opencode-Session", session)
	}
	client := &http.Client{Timeout: 210 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return nil, errors.New("模型服务无法连接")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("模型服务拒绝请求 (HTTP %d)", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if e != nil || len(b) >= 16<<20 {
		return nil, errors.New("无效或超长的模型回复")
	}
	return b, nil
}
func grantBase(env []string) string {
	return strings.TrimSuffix(strings.TrimRight(envValue(env, "PRECINCT_GATEWAY_URL"), "/"), "/v1") + "/v1"
}
func (a *App) OrganizationCatalog(ctx context.Context, id string) ([]string, error) {
	env, e := a.workspaceGrant(ctx, id)
	if e != nil {
		return nil, e
	}
	ids, err := gatewayModels(ctx, env)
	// Workspace pickers supply their own automatic choice.
	return slices.DeleteFunc(ids, func(id string) bool { return id == "auto" }), err
}

// MemberModelCatalog previews the member's internal-class catalog via the
// existing organization bot route. Never pass this grant to workspace tasks.
func (a *App) MemberModelCatalog(ctx context.Context) ([]string, error) {
	r := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{
		Plugin: "@precinct/daily", Profile: "daily", Cwd: filepath.Join(a.Layout.Root, OrgBotDir), ModelLookup: true,
	})
	env := r.EnvBy[CloisterOwner]
	if !r.Claims[CloisterOwner] || r.Failed[CloisterOwner] != nil {
		return nil, errors.New("连廊尚未提供成员授权，请检查组织连接后刷新")
	}
	if envValue(env, "PRECINCT_ORG_BLOCKED") != "" || envValue(env, "PRECINCT_GATEWAY_URL") == "" || envValue(env, "PRECINCT_GATEWAY_TOKEN") == "" {
		return nil, errors.New("无法预览模型，请检查组织网关连接和本机运行权限后刷新")
	}
	return gatewayModels(ctx, env)
}

func gatewayModels(ctx context.Context, env []string) ([]string, error) {
	b, e := modelHTTP(ctx, grantBase(env)+"/models", envValue(env, "PRECINCT_GATEWAY_TOKEN"), "", nil)
	if e != nil {
		return nil, e
	}
	var list struct{ Data []struct{ ID string } }
	if json.Unmarshal(b, &list) != nil || list.Data == nil {
		return nil, errors.New("组织模型列表无效")
	}
	var ids []string
	for _, m := range list.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}
func DeviceEndpoint(c credentials.Credential) (string, error) {
	p, ok := credentials.ProviderOf(c.Provider)
	base := c.BaseURL
	if base == "" {
		base = p.Base
	}
	u, e := url.Parse(base)
	if !ok || e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")) {
		return "", errors.New("请选择 HTTPS 或本机模型服务")
	}
	if c.Provider == credentials.Custom && c.API != "" && c.API != "openai-completions" || c.Provider != "deepseek-official" && c.Provider != credentials.Custom && p.Listing != credentials.ListOpenAI {
		return "", errors.New("设备模型需支持 OpenAI Chat Completions")
	}
	return strings.TrimRight(base, "/") + "/chat/completions", nil
}
func (a *App) StartCloudDevice(ctx context.Context, id string, c OrganizationModel) (string, context.CancelFunc, error) {
	env, e := a.workspaceGrant(ctx, id)
	if e != nil {
		return "", nil, e
	}
	return a.startDevice(ctx, id, env, c)
}
func (a *App) startDevice(ctx context.Context, id string, env []string, c OrganizationModel) (string, context.CancelFunc, error) {
	cr, e := a.Creds.Get(c.Credential)
	if e != nil {
		return "", nil, errors.New("已选个人模型服务不可用，请重新选择")
	}
	endpoint, e := DeviceEndpoint(cr)
	if e != nil {
		return "", nil, e
	}
	provider, _, local, e := a.Creds.LaunchEnv(cr.ID)
	if e != nil {
		return "", nil, errors.New("个人模型未就绪")
	}
	p, _ := credentials.ProviderOf(provider)
	key := envValue(local, p.KeyEnv)
	var nonce [32]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return "", nil, e
	}
	proof := hex.EncodeToString(nonce[:])
	digest := sha256.Sum256([]byte(proof))
	channel := hex.EncodeToString(digest[:])
	address := grantBase(env) + "/device"
	send := func(ctx context.Context, request map[string]any) ([]byte, error) {
		request["proof"] = proof
		request["model"] = c.Model
		data, _ := json.Marshal(request)
		return modelHTTP(ctx, address, envValue(env, "PRECINCT_GATEWAY_TOKEN"), "", data)
	}
	if _, e = send(ctx, map[string]any{"probe": true}); e != nil {
		return "", nil, fmt.Errorf("设备模型通道不可用，请检查组织策略和网络：%w", e)
	}
	life, cancel := context.WithCancel(context.Background())
	a.deviceRelays.Store(channel, cancel)
	go func() {
		defer cancel()
		defer a.deviceRelays.Delete(channel)
		refresh := time.Now().Add(5 * time.Minute)
		idle := time.Now().Add(time.Hour)
		for life.Err() == nil {
			if time.Now().After(idle) {
				return
			}
			if time.Now().After(refresh) {
				renewed, err := a.workspaceGrant(life, id)
				if err != nil || grantBase(renewed) != grantBase(env) || envValue(renewed, "PRECINCT_WORKSPACE_ID") != envValue(env, "PRECINCT_WORKSPACE_ID") {
					return
				}
				env = renewed
				refresh = time.Now().Add(5 * time.Minute)
			}
			b, e := send(life, map[string]any{})
			if e != nil {
				return
			}
			if len(b) == 0 {
				continue
			}
			var job struct {
				ID   string
				Body json.RawMessage
			}
			if json.Unmarshal(b, &job) != nil || job.ID == "" {
				return
			}
			var payload map[string]any
			if json.Unmarshal(job.Body, &payload) != nil || payload["model"] != c.Model {
				return
			}
			payload["stream"] = false
			data, _ := json.Marshal(payload)
			idle = time.Now().Add(time.Hour)
			current, err := a.Creds.Get(cr.ID)
			if err != nil {
				return
			}
			target, err := DeviceEndpoint(current)
			if err != nil || target != endpoint || current.Provider != cr.Provider {
				return
			}
			response, e := modelHTTP(life, endpoint, key, channel, data)
			var result json.RawMessage
			if e == nil && json.Valid(response) {
				result = response
			}
			if _, e = send(life, map[string]any{"id": job.ID, "result": result}); e != nil {
				return
			}
		}
	}()
	return channel, cancel, nil
}

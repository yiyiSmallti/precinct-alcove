package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// How a service lists its models (Provider.Listing).
const (
	ListOpenAI    = "openai"    // GET {base}/models, bearer key: data[].id
	ListAnthropic = "anthropic" // GET {base}/v1/models, x-api-key: data[].id
	ListGoogle    = "google"    // GET {base}/models, x-goog-api-key: models[].name
)

// listing is where and how c's service lists its models.
func listing(c Credential) (base, how string, ok bool) {
	p, known := ProviderOf(c.Provider)
	if !known {
		return "", "", false
	}
	if p.ID == Custom {
		if c.API == "anthropic-messages" {
			return c.BaseURL, ListAnthropic, true
		}
		return c.BaseURL, ListOpenAI, true
	}
	base = p.Base
	if c.BaseURL != "" {
		base = c.BaseURL
	}
	return base, p.Listing, p.Listing != ""
}

// CanList reports whether Alcove can ask c's service for its models.
func CanList(c Credential) bool {
	_, _, ok := listing(c)
	return ok
}

// RemoteModels asks credential id's service which models its key may use,
// sorted by id, and keeps the windows the list advertises in the record's
// ReportedContext (only those it states; a failed request keeps the last).
// The user's own caps (Context) are left as they are. It reads the key
// from the secret store.
func (s *Store) RemoteModels(ctx context.Context, id string) ([]string, error) {
	c, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	var key string
	if c.Provider == ZaiCodingCN && c.ZCode {
		key, err = s.ZCodeAccess(ctx, c.ID, nil)
	} else {
		key, err = s.keyOf(c)
	}
	if err != nil {
		return nil, err
	}
	models, err := listModels(ctx, c, key)
	if err != nil {
		return nil, err
	}
	return s.saveModelInfo(id, models, nil)
}

// SaveChatGPTModels retains the account's visible models in service order.
// An incomplete response must not replace a working offline catalog.
func (s *Store) SaveChatGPTModels(id string, data []byte) ([]string, error) {
	var cards []modelCard
	if json.Unmarshal(data, &cards) != nil {
		return nil, errors.New("无法解析 ChatGPT 模型列表")
	}
	var ids []string
	models := make(map[string]remoteModelInfo)
	for _, m := range cards {
		name := strings.TrimSpace(m.ID)
		if _, seen := models[name]; name == "" || seen {
			continue
		}
		ids = append(ids, name)
		eff, has := parseCardEfforts(m)
		models[name] = remoteModelInfo{
			window: tokenLimit(m.ContextWindow, m.MaxContextWindow), maxWindow: tokenLimit(m.MaxContextWindow),
			efforts: eff, hasEfforts: has,
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("ChatGPT 未返回可见模型")
	}
	return s.saveModelInfo(id, models, ids)
}

func (s *Store) saveModelInfo(id string, models map[string]remoteModelInfo, chatGPTIDs []string) ([]string, error) {
	windows := map[string]int{}
	maxWindows := map[string]int{}
	efforts := map[string][]string{}
	for m, info := range models {
		if info.window > 0 {
			windows[m] = info.window
			if info.maxWindow > info.window {
				maxWindows[m] = info.maxWindow
			}
		}
		if info.hasEfforts {
			if info.efforts == nil {
				efforts[m] = []string{}
			} else {
				efforts[m] = info.efforts
			}
		}
	}
	if len(windows) == 0 {
		windows = nil
	}
	if len(efforts) == 0 {
		efforts = nil
	}
	// Load again under the lock: a pick or a cap may have changed while the
	// request was out, or the credential may be gone.
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(all, func(x Credential) bool { return x.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("no credential %s", id)
	}
	changed := false
	if chatGPTIDs != nil {
		if all[i].Provider != ChatGPT {
			return nil, errors.New("当前连接不是 ChatGPT")
		}
		if !slices.Equal(all[i].ReportedModels, chatGPTIDs) {
			all[i].ReportedModels = chatGPTIDs
			changed = true
		}
	}
	if all[i].ReportedTotal != len(models) {
		all[i].ReportedTotal = len(models)
		changed = true
	}
	if !maps.Equal(all[i].ReportedContext, windows) {
		all[i].ReportedContext = windows
		changed = true
	}
	if !maps.Equal(all[i].ReportedMaxContext, maxWindows) {
		all[i].ReportedMaxContext = maxWindows
		changed = true
	}
	if !effortsMapEqual(all[i].ReportedEfforts, efforts) {
		all[i].ReportedEfforts = efforts
		changed = true
	}
	if changed {
		if err := fsutil.WriteJSON(s.Path, all, 0o600); err != nil {
			return nil, err
		}
	}
	if chatGPTIDs != nil {
		return chatGPTIDs, nil
	}
	return slices.Sorted(maps.Keys(models)), nil
}

func effortsMapEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || !slices.Equal(va, vb) {
			return false
		}
	}
	return true
}

type remoteModelInfo struct {
	window     int
	maxWindow  int
	efforts    []string
	hasEfforts bool
}

// modelCard is one entry of an OpenAI- or Anthropic-style list. Services
// that state a window put it under one of these names; a field that is
// missing or malformed leaves the model listed without a window.
type modelCard struct {
	ID                       string             `json:"id"`
	ContextWindow            json.RawMessage    `json:"context_window"`
	MaxContextWindow         json.RawMessage    `json:"max_context_window"`
	CamelWindow              json.RawMessage    `json:"contextWindow"`
	ContextLength            json.RawMessage    `json:"context_length"`
	MaxModelLen              json.RawMessage    `json:"max_model_len"`
	MaxContextLength         json.RawMessage    `json:"max_context_length"`
	MaxInputTokens           json.RawMessage    `json:"max_input_tokens"`
	Reasoning                *bool              `json:"reasoning"`
	ReasoningLevels          json.RawMessage    `json:"reasoning_levels"`
	ThinkingLevels           json.RawMessage    `json:"thinking_levels"`
	ReasoningEfforts         json.RawMessage    `json:"reasoning_efforts"`
	SupportedReasoningLevels json.RawMessage    `json:"supported_reasoning_levels"`
	ThinkingLevelMap         map[string]*string `json:"thinkingLevelMap"`
	Limit                    struct {
		Context json.RawMessage `json:"context"`
	} `json:"limit"`
}

func parseCardEfforts(m modelCard) ([]string, bool) {
	// 1. Explicit string array fields (Magpie reasoning_levels, thinking_levels, reasoning_efforts).
	for _, raw := range []json.RawMessage{m.ReasoningLevels, m.ThinkingLevels, m.ReasoningEfforts} {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var list []string
		if json.Unmarshal(raw, &list) == nil {
			norm := catalog.NormalizeEfforts(list)
			if norm == nil {
				return []string{}, true
			}
			return norm, true
		}
	}
	// 2. Structured array: supported_reasoning_levels: [{"effort": "low"}, ...] or ["low", ...].
	if len(m.SupportedReasoningLevels) > 0 && string(m.SupportedReasoningLevels) != "null" {
		var objs []struct {
			Effort string `json:"effort"`
			Level  string `json:"level"`
			ID     string `json:"id"`
		}
		if json.Unmarshal(m.SupportedReasoningLevels, &objs) == nil {
			var list []string
			for _, o := range objs {
				switch {
				case o.Effort != "":
					list = append(list, o.Effort)
				case o.Level != "":
					list = append(list, o.Level)
				case o.ID != "":
					list = append(list, o.ID)
				}
			}
			norm := catalog.NormalizeEfforts(list)
			if norm == nil {
				return []string{}, true
			}
			return norm, true
		}
		var list []string
		if json.Unmarshal(m.SupportedReasoningLevels, &list) == nil {
			norm := catalog.NormalizeEfforts(list)
			if norm == nil {
				return []string{}, true
			}
			return norm, true
		}
	}
	// 3. pi-ai style thinkingLevelMap: {"off": null, "low": "low", ...}.
	if len(m.ThinkingLevelMap) > 0 {
		var list []string
		for k, v := range m.ThinkingLevelMap {
			if v != nil {
				list = append(list, k)
			}
		}
		norm := catalog.NormalizeEfforts(list)
		if norm == nil {
			return []string{}, true
		}
		return norm, true
	}
	// 4. Explicit reasoning: false means no reasoning effort control.
	if m.Reasoning != nil && !*m.Reasoning {
		return []string{}, true
	}
	return nil, false
}

// tokenLimit is the first of fields that is a positive token count, or 0.
func tokenLimit(fields ...json.RawMessage) int {
	for _, raw := range fields {
		var n int64
		if len(raw) != 0 && json.Unmarshal(raw, &n) == nil && n > 0 && n <= 1<<40 {
			return int(n)
		}
	}
	return 0
}

// listModels is the models c's service lists for key, each with the window
// and reasoning efforts the list states for it.
func listModels(ctx context.Context, c Credential, key string) (map[string]remoteModelInfo, error) {
	base, how, ok := listing(c)
	if !ok {
		return nil, errors.New("this service does not list its models")
	}
	base = strings.TrimRight(base, "/")
	var target string
	header := http.Header{}
	switch how {
	case ListAnthropic:
		// Anthropic-style bases stop before /v1 (pi-ai's catalog, and
		// gateways that copy it); some custom ones include it.
		target = base + "/v1/models?limit=1000"
		if strings.HasSuffix(base, "/v1") {
			target = base + "/models?limit=1000"
		}
		header.Set("x-api-key", key)
		header.Set("anthropic-version", "2023-06-01")
	case ListGoogle:
		target = base + "/models?pageSize=1000"
		header.Set("x-goog-api-key", key)
	default:
		target = base + "/models"
		header.Set("Authorization", "Bearer "+key)
	}
	if _, err := url.Parse(target); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header = header
	// The key rides in the headers: follow a redirect only within the
	// same origin, never to another host.
	client := &http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != req.URL.Scheme || !strings.EqualFold(next.URL.Host, req.URL.Host) {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("too many redirects fetching the model list")
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s: %s", res.Status, errorText(body))
	}
	var list struct {
		Data   []modelCard `json:"data"`
		Models []struct {
			Name       string          `json:"name"`
			Methods    []string        `json:"supportedGenerationMethods"`
			InputLimit json.RawMessage `json:"inputTokenLimit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("the model list is not JSON: %w", err)
	}
	if list.Data == nil && list.Models == nil {
		return nil, errors.New("the service's answer has no model list")
	}
	out := map[string]remoteModelInfo{}
	for _, m := range list.Data {
		if m.ID != "" {
			eff, has := parseCardEfforts(m)
			out[m.ID] = remoteModelInfo{
				window:     tokenLimit(m.MaxModelLen, m.ContextWindow, m.CamelWindow, m.ContextLength, m.MaxContextLength, m.MaxInputTokens, m.Limit.Context),
				efforts:    eff,
				hasEfforts: has,
			}
		}
	}
	for _, m := range list.Models {
		// Gemini lists embedding and other models too; only those that
		// generate content can run a task.
		if m.Name != "" && slices.Contains(m.Methods, "generateContent") {
			out[strings.TrimPrefix(m.Name, "models/")] = remoteModelInfo{
				window: tokenLimit(m.InputLimit),
			}
		}
	}
	return out, nil
}

// errorText is the message of an API error body, or its start.
func errorText(body []byte) string {
	var e struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != nil {
		switch v := e.Error.(type) {
		case string:
			return v
		case map[string]any:
			if m, ok := v["message"].(string); ok {
				return m
			}
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

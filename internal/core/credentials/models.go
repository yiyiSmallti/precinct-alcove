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
	key, err := s.Secrets.Get(secretKey(id))
	if err != nil {
		return nil, fmt.Errorf("read key for %s: %w", c.Label, err)
	}
	models, err := listModels(ctx, c, string(key))
	if err != nil {
		return nil, err
	}
	windows := map[string]int{}
	for m, n := range models {
		if n > 0 {
			windows[m] = n
		}
	}
	if len(windows) == 0 {
		windows = nil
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
	if !maps.Equal(all[i].ReportedContext, windows) {
		all[i].ReportedContext = windows
		if err := fsutil.WriteJSON(s.Path, all, 0o600); err != nil {
			return nil, err
		}
	}
	return slices.Sorted(maps.Keys(models)), nil
}

// modelCard is one entry of an OpenAI- or Anthropic-style list. Services
// that state a window put it under one of these names; a field that is
// missing or malformed leaves the model listed without a window.
type modelCard struct {
	ID               string          `json:"id"`
	ContextWindow    json.RawMessage `json:"context_window"`
	CamelWindow      json.RawMessage `json:"contextWindow"`
	ContextLength    json.RawMessage `json:"context_length"`
	MaxModelLen      json.RawMessage `json:"max_model_len"`
	MaxContextLength json.RawMessage `json:"max_context_length"`
	MaxInputTokens   json.RawMessage `json:"max_input_tokens"`
	Limit            struct {
		Context json.RawMessage `json:"context"`
	} `json:"limit"`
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
// the list states for it (0: none).
func listModels(ctx context.Context, c Credential, key string) (map[string]int, error) {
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
	out := map[string]int{}
	for _, m := range list.Data {
		if m.ID != "" {
			out[m.ID] = tokenLimit(m.MaxModelLen, m.ContextWindow, m.CamelWindow, m.ContextLength, m.MaxContextLength, m.MaxInputTokens, m.Limit.Context)
		}
	}
	for _, m := range list.Models {
		// Gemini lists embedding and other models too; only those that
		// generate content can run a task.
		if m.Name != "" && slices.Contains(m.Methods, "generateContent") {
			out[strings.TrimPrefix(m.Name, "models/")] = tokenLimit(m.InputLimit)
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

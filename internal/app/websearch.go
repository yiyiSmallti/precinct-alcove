package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// WebSearch is where a task's web_search tool searches (settings, 模型 ›
// 联网搜索). Without one, Index has no web_search and dsh uses DeepSeek's
// own search, which needs a DeepSeek key. The user may pick a search API,
// or a model whose service searches the web itself: an Anthropic Messages
// endpoint with the web_search server tool, or an OpenAI Responses endpoint
// with the web_search tool. It reaches a runtime on the personal
// credentials only, as ALCOVE_WEB_SEARCH and ALCOVE_WEB_SEARCH_KEY, which
// Index (lib/web.js) and dsh's bridge (bridge/cordis.patch.yml,
// bridge/lib/index.js) read; a runtime on a plugin's or an organisation's
// route gets none of the user's keys.
type WebSearch struct {
	// Kind is "" (dsh's own), SearchModel or a credentials.SearchAPIs id.
	Kind string `json:"kind,omitempty"`
	// Credential and Model are the model that searches, for SearchModel;
	// Model "" is the credential's own model.
	Credential string `json:"credential,omitempty"`
	Model      string `json:"model,omitempty"`
	// BaseURL is a search API's address; "" is the service's own.
	BaseURL string `json:"baseUrl,omitempty"`
}

// Key is which choice w is: its Kind, and for SearchModel its credential.
func (w WebSearch) Key() string { return w.Kind + "/" + w.Credential }

// SearchModel is WebSearch.Kind for a model that searches.
const SearchModel = "model"

// webSearchSpec is what the bridge reads from ALCOVE_WEB_SEARCH: the dsh
// search provider to use and its address and model.
type webSearchSpec struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"baseURL"`
	Model    string `json:"model,omitempty"`
}

// The search providers ALCOVE_WEB_SEARCH names: dsh's own DeepSeek
// provider (an Anthropic Messages call with web_search), pointed elsewhere,
// which Index takes by the same name; an OpenAI Responses call with
// web_search, which only Index has; and one for each search API.
const (
	deepseekSearch  = "deepseek-official"
	responsesSearch = "alcove-model-responses"
)

func searchProviderOf(api string) string { return "alcove-" + api }

// resolveSearch is where w searches, with the key to send there; an error
// says what is missing (a credential deleted, a service that cannot
// search, no key kept). Kind "" resolves to nothing.
func (a *App) resolveSearch(w WebSearch) (*webSearchSpec, string, error) {
	switch w.Kind {
	case "":
		return nil, "", nil
	case SearchModel:
		cr, err := a.Creds.Get(w.Credential)
		if err != nil {
			return nil, "", errors.New("选的搜索模型所在的服务已经删除")
		}
		provider := deepseekSearch
		base, ok := credentials.SearchEndpoint(cr)
		if !ok {
			provider = responsesSearch
			base, ok = credentials.ResponsesSearchEndpoint(cr)
		}
		if !ok {
			return nil, "", fmt.Errorf("「%s」不是 Anthropic 兼容（Messages）或 OpenAI Responses 的服务，不能用模型搜索", cr.Label)
		}
		key, err := a.Creds.Key(cr.ID)
		if err != nil {
			return nil, "", fmt.Errorf("读不出「%s」的 key：%w", cr.Label, err)
		}
		model := strings.TrimSpace(w.Model)
		if model == "" {
			model = credentials.ModelOf(cr)
		}
		return &webSearchSpec{Provider: provider, BaseURL: base, Model: model}, key, nil
	}
	api, ok := credentials.SearchAPIOf(w.Kind)
	if !ok {
		return nil, "", fmt.Errorf("不认识的搜索服务 %q", w.Kind)
	}
	key, err := a.Creds.SearchKey(api.ID)
	if errors.Is(err, credentials.ErrNotFound) || err == nil && key == "" {
		return nil, "", fmt.Errorf("还没有填 %s 的 API key", api.Name)
	}
	if err != nil {
		return nil, "", fmt.Errorf("读不出 %s 的 key：%w", api.Name, err)
	}
	base := strings.TrimRight(strings.TrimSpace(w.BaseURL), "/")
	if base == "" {
		base = api.Base
	} else if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", fmt.Errorf("%s 的接口地址 %q 不对，要以 http:// 或 https:// 开头", api.Name, base)
	}
	return &webSearchSpec{Provider: searchProviderOf(api.ID), BaseURL: base}, key, nil
}

// WebSearchProblem is why the chosen web search cannot run ("" when it
// can, or when dsh's own is chosen); tasks then search with dsh's own.
func (a *App) WebSearchProblem() string {
	s, err := a.Settings()
	if err != nil {
		return err.Error()
	}
	if _, _, err := a.resolveSearch(s.WebSearch); err != nil {
		return err.Error()
	}
	return ""
}

// webSearchEnv is the variables a runtime of kind on the personal
// credentials searches by, and a fingerprint for LaunchSpec.Tuning, so a
// change of choice or key restarts an idle runtime (the key enters only as
// a hash). A choice that cannot run leaves the runtime's own (WebSearchProblem
// says why), as does a Responses model for dsh, whose bridge searches only
// with a Messages model or a search API.
func (a *App) webSearchEnv(s Settings, kind string) (env []string, fingerprint string) {
	spec, key, err := a.resolveSearch(s.WebSearch)
	if err != nil || spec == nil || spec.Provider == responsesSearch && kind == "dsh" {
		return nil, ""
	}
	b, _ := json.Marshal(spec)
	sum := sha256.Sum256([]byte(key))
	return []string{"ALCOVE_WEB_SEARCH=" + string(b), "ALCOVE_WEB_SEARCH_KEY=" + key},
		"\nweb-search:" + string(b) + ":" + hex.EncodeToString(sum[:8])
}

// SearchHit is one result of TestWebSearch.
type SearchHit struct{ Title, URL string }

// TestWebSearch runs one search the way w would (the same request the
// bridge's provider makes), for the settings page's 试一下 button.
func (a *App) TestWebSearch(ctx context.Context, w WebSearch, query string) ([]SearchHit, error) {
	if w.Kind == "" {
		return nil, errors.New("用的是 dsh 自带的搜索（需要 DeepSeek 的 key），这里试不了")
	}
	spec, key, err := a.resolveSearch(w)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	post := func(endpoint string, body any, headers map[string]string) ([]byte, error) {
		b, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("content-type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		if res.StatusCode/100 != 2 {
			return nil, fmt.Errorf("%s 返回 HTTP %d：%s", endpoint, res.StatusCode, clip(string(out), 300))
		}
		return out, nil
	}
	var hits []SearchHit
	switch spec.Provider {
	case deepseekSearch:
		out, err := post(spec.BaseURL+"/messages", map[string]any{
			"model": spec.Model, "max_tokens": 4096,
			"messages": []any{map[string]any{"role": "user", "content": "Perform a web search for the query: " + query}},
			"tools":    []any{map[string]any{"type": "web_search_20250305", "name": "web_search", "max_uses": 3}},
			"thinking": map[string]any{"type": "disabled"},
		}, map[string]string{"x-api-key": key, "authorization": "Bearer " + key, "anthropic-version": "2023-06-01"})
		if err != nil {
			return nil, err
		}
		var res struct {
			Content []struct {
				Type    string          `json:"type"`
				Content json.RawMessage `json:"content"`
			} `json:"content"`
		}
		if err := json.Unmarshal(out, &res); err != nil {
			return nil, fmt.Errorf("返回的不是 Messages 的格式：%s", clip(string(out), 200))
		}
		searched := false
		for _, b := range res.Content {
			if b.Type != "web_search_tool_result" {
				continue
			}
			searched = true
			var items []struct{ Type, URL, Title string }
			json.Unmarshal(b.Content, &items)
			for _, it := range items {
				if it.Type == "web_search_result" && it.URL != "" {
					hits = append(hits, SearchHit{Title: it.Title, URL: it.URL})
				}
			}
		}
		if !searched {
			return nil, fmt.Errorf("模型 %s 没有联网搜索（回答里没有搜索结果），换一个支持 web_search 的模型", spec.Model)
		}
	case responsesSearch:
		out, err := post(spec.BaseURL+"/responses", map[string]any{
			"model": spec.Model,
			"input": "Search the web for: " + query + "\nAnswer briefly from what you find, citing the pages.",
			"tools": []any{map[string]any{"type": "web_search"}},
			// Without it a web_search_call lists no sources, only what the answer cites.
			"include": []any{"web_search_call.action.sources"},
		}, map[string]string{"authorization": "Bearer " + key})
		if err != nil {
			return nil, err
		}
		var res struct {
			Output []struct {
				Type, Status string
				Action       struct{ Sources []struct{ URL, Title string } }
				Content      []struct {
					Type        string
					Annotations []struct{ Type, URL, Title string }
				}
			}
		}
		if err := json.Unmarshal(out, &res); err != nil {
			return nil, fmt.Errorf("返回的不是 Responses 的格式：%s", clip(string(out), 200))
		}
		// The pages it cited, then the others it searched, each once.
		var cited, found []SearchHit
		searched := false
		for _, it := range res.Output {
			switch it.Type {
			case "web_search_call":
				searched = true
				for _, src := range it.Action.Sources {
					found = append(found, SearchHit{Title: src.Title, URL: src.URL})
				}
			case "message":
				for _, part := range it.Content {
					for _, an := range part.Annotations {
						if an.Type == "url_citation" {
							cited = append(cited, SearchHit{Title: an.Title, URL: an.URL})
						}
					}
				}
			}
		}
		if !searched {
			return nil, fmt.Errorf("模型 %s 没有联网搜索（回答里没有搜索），换一个支持 web_search 的模型", spec.Model)
		}
		seen := map[string]bool{}
		for _, h := range append(cited, found...) {
			if h.URL != "" && !seen[h.URL] {
				seen[h.URL] = true
				hits = append(hits, h)
			}
		}
	case searchProviderOf("exa"):
		out, err := post(spec.BaseURL+"/search", map[string]any{"query": query, "numResults": 5}, map[string]string{"x-api-key": key})
		if err != nil {
			return nil, err
		}
		var res struct{ Results []struct{ Title, URL string } }
		json.Unmarshal(out, &res)
		for _, r := range res.Results {
			hits = append(hits, SearchHit{Title: r.Title, URL: r.URL})
		}
	case searchProviderOf("tavily"):
		out, err := post(spec.BaseURL+"/search", map[string]any{"query": query, "max_results": 5}, map[string]string{"authorization": "Bearer " + key})
		if err != nil {
			return nil, err
		}
		var res struct{ Results []struct{ Title, URL string } }
		json.Unmarshal(out, &res)
		for _, r := range res.Results {
			hits = append(hits, SearchHit{Title: r.Title, URL: r.URL})
		}
	}
	if len(hits) == 0 {
		return nil, errors.New("搜到了，但没有一条结果")
	}
	return hits, nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

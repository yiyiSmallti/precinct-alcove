//go:build e2e

// End-to-end checks for web search (settings, 模型 › 联网搜索): the search a
// task's web_search tool runs on can be a model that searches (an Anthropic
// Messages endpoint with the web_search server tool) or a search API (Exa,
// Tavily), each with its own key, in a real dsh runtime started by Alcove.
//
// Ways this can fail, each checked below:
//   - the bridge's patch is not applied and web_search still goes to
//     DeepSeek's default endpoint (or nowhere: the tool is missing);
//   - the patch's config is malformed and the web plugins do not activate;
//   - the search model's request carries the wrong model, key or address,
//     or no web_search server tool;
//   - the search key reaches the chat model's service, or the chat key the
//     search service;
//   - the results never reach the conversation (the model's next request
//     has no tool result with the found URL);
//   - a change of choice does not restart the idle runtime, so the old
//     search goes on;
//   - a search API key is left in the environment a shell command sees;
//   - Exa's or Tavily's request is not the one its API takes (path, header,
//     body), or their answer is not read into sources;
//   - a choice that cannot run (credential deleted, no key, an address
//     with no scheme) fails the launch instead of falling back, is not
//     reported, or keeps the last choice that ran;
//   - the settings page's 试一下 says a model searches when it does not.
//
// Same environment as plugininstall_test.go. Writes e2e/report/websearch.md.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// searchService is a fake search endpoint: an Anthropic Messages server
// whose model searches (POST /v1/messages), Exa (POST /search with
// x-api-key) and Tavily (POST /search with a bearer token), by path and
// header. It keeps every request.
type searchService struct {
	URL      string
	mu       sync.Mutex
	requests []searchRequest
	// noSearch makes the Messages model answer without searching.
	noSearch bool
	srv      *http.Server
}

type searchRequest struct {
	Path, Key, Auth string
	Body            map[string]any
}

func startSearchService(t *testing.T) *searchService {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &searchService{URL: "http://" + ln.Addr().String()}
	s.srv = &http.Server{Handler: s}
	go s.srv.Serve(ln)
	t.Cleanup(func() { s.srv.Close() })
	return s
}

func (s *searchService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	json.Unmarshal(b, &body)
	s.mu.Lock()
	s.requests = append(s.requests, searchRequest{Path: r.URL.Path, Key: r.Header.Get("X-Api-Key"), Auth: r.Header.Get("Authorization"), Body: body})
	noSearch := s.noSearch
	s.mu.Unlock()
	w.Header().Set("content-type", "application/json")
	query := ""
	switch {
	case strings.HasSuffix(r.URL.Path, "/messages"):
		if noSearch {
			json.NewEncoder(w).Encode(map[string]any{"type": "message", "role": "assistant", "content": []any{
				map[string]any{"type": "text", "text": "I cannot search the web."}}, "stop_reason": "end_turn"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "message", "role": "assistant", "stop_reason": "end_turn", "content": []any{
			map[string]any{"type": "server_tool_use", "id": "srvtoolu_1", "name": "web_search", "input": map[string]any{"query": "OceanStor 5310"}},
			map[string]any{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": []any{
				map[string]any{"type": "web_search_result", "url": "https://e.huawei.com/fake/5310", "title": "OceanStor 5310 (model)", "encrypted_content": "x", "page_age": "2026-11-01"}}},
			map[string]any{"type": "text", "text": "Up to 128 controllers.", "citations": []any{
				map[string]any{"type": "web_search_result_location", "url": "https://e.huawei.com/fake/5310", "title": "OceanStor 5310", "cited_text": "supporting up to 128 controllers", "encrypted_index": "x"}}},
		}})
	case r.URL.Path == "/search" && r.Header.Get("X-Api-Key") != "":
		query, _ = body["query"].(string)
		json.NewEncoder(w).Encode(map[string]any{"results": []any{
			map[string]any{"url": "https://exa.example/fake/" + slug(query), "title": "Exa hit", "highlights": []any{"exa highlight"}, "publishedDate": "2026-10-01"}}})
	case r.URL.Path == "/search" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "):
		query, _ = body["query"].(string)
		json.NewEncoder(w).Encode(map[string]any{"answer": "tavily answer", "results": []any{
			map[string]any{"url": "https://tavily.example/fake/" + slug(query), "title": "Tavily hit", "content": "tavily content"}}})
	default:
		w.WriteHeader(404)
		w.Write([]byte(`{"error":"not found"}`))
	}
}

func slug(q string) string { return strings.ReplaceAll(q, " ", "-") }

func (s *searchService) take() []searchRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.requests
	s.requests = nil
	return out
}

func TestWebSearch(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	base := testCLI(t, work)
	ver, _ := base.Version(ctx)
	r := &report{t: t, title: "联网搜索 e2e：模型搜索、Exa、Tavily 进真实的 dsh 运行时", file: "websearch.md"}
	defer r.write(fmt.Sprintf("dsh %s · %s/%s · %s", ver, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	bridgeTgz, err := packDir(filepath.Join("..", "bridge"), work)
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(app.Config{
		DataDir: filepath.Join(work, "data"), AlcoveVersion: alcoveVersion,
		Node: base.Node, DSHBin: base.Bin, ToolDirs: base.ToolDirs, BridgeTgz: bridgeTgz,
		Secrets: &memSecrets{m: map[string][]byte{}}, Answerer: &scriptedAnswerer{outcome: "allowed-once"},
	})
	if err == nil {
		err = a.Start(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	useDSH(t, a)

	search := startSearchService(t)
	chat, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	// The chat model searches once with web_search, then (when asked to)
	// runs one shell command, then answers; it keeps each request body.
	var mu sync.Mutex
	var bodies []string
	shellCmd := ""
	chat.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		mu.Lock()
		bodies = append(bodies, string(body))
		cmd := shellCmd
		mu.Unlock()
		var req struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		json.Unmarshal(body, &req)
		var shell string
		hasSearch := false
		for _, tl := range req.Tools {
			if tl.Name == "web_search" {
				hasSearch = true
			}
			if shell == "" && (strings.Contains(tl.Name, "bash") || strings.Contains(tl.Name, "shell") || strings.Contains(tl.Name, "pwsh")) {
				shell = tl.Name
			}
		}
		results := strings.Count(string(body), `"tool_result"`)
		switch {
		case results == 0 && hasSearch:
			return &fakemodel.ToolCall{Name: "web_search", Input: map[string]any{"queries": []string{"OceanStor 5310"}}}, ""
		case results == 0:
			return nil, "NO_WEB_SEARCH_TOOL"
		case results == 1 && cmd != "" && shell != "":
			return &fakemodel.ToolCall{Name: shell, Input: map[string]any{"command": cmd, "description": "env"}}, ""
		}
		return nil, "done"
	}
	lastBody := func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(bodies) == 0 {
			return ""
		}
		return bodies[len(bodies)-1]
	}
	allBodies := func() string {
		mu.Lock()
		defer mu.Unlock()
		out := strings.Join(bodies, "\n")
		bodies = nil
		return out
	}

	chatCred, err := a.Creds.Add("对话", "deepseek-official", chat.URL, "sk-chat-e2e", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	searchCred, err := a.Creds.AddCustom("搜索网关", search.URL, "anthropic-messages", "sk-search-model-e2e", "claude-haiku-5-5")
	if err != nil {
		t.Fatal(err)
	}
	set := func(f func(*app.Settings)) {
		st, _ := a.Settings()
		f(&st)
		st.DefaultCredential = chatCred.ID
		if err := a.SaveSettings(st); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(work, "proj")
	os.MkdirAll(dir, 0o755)
	w, err := a.CreateWorkspace(ctx, "联网搜索", dir)
	if err != nil {
		t.Fatal(err)
	}
	turn := 0
	runtimes := map[string]bool{}
	send := func() (string, error) {
		turn++
		p, err := a.OpenWorkspace(ctx, w.ID)
		if err != nil {
			return "", err
		}
		runtimes[p.ID] = true
		sid := fmt.Sprintf("search-%d-%d", turn, time.Now().UnixNano())
		if _, err := p.PromptText(ctx, sid, "查一下 OceanStor 5310"); err != nil {
			return p.ID, err
		}
		wctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		err = p.Wait(wctx, sid)
		if tail := p.Stderr(200); err == nil && strings.Contains(tail, "did not activate") {
			err = fmt.Errorf("a plugin did not activate: %s", tail)
		}
		return p.ID, err
	}
	toolResult := func(body, want string) error {
		if !strings.Contains(body, `"tool_result"`) {
			return fmt.Errorf("the model's last request has no tool result")
		}
		if !strings.Contains(body, want) {
			return fmt.Errorf("the tool result does not carry %q: %s", want, clipTail(body, 600))
		}
		return nil
	}

	// 1. A model that searches: dsh's DeepSeek provider goes to the custom
	// Anthropic endpoint with the chosen model (not the credential's own,
	// claude-haiku-5-5) and its key, and the result comes back.
	set(func(s *app.Settings) {
		s.WebSearch = app.WebSearch{Kind: app.SearchModel, Credential: searchCred.ID, Model: "claude-sonnet-search"}
	})
	id1, err := send()
	reqs := search.take()
	body := lastBody()
	if err == nil && strings.Contains(body, "NO_WEB_SEARCH_TOOL") {
		err = fmt.Errorf("the runtime offers no web_search tool")
	}
	var got string
	if err == nil {
		err = fmt.Errorf("the search service got no Messages request (got %d requests)", len(reqs))
		for _, q := range reqs {
			if q.Path != "/v1/messages" {
				continue
			}
			tools, _ := json.Marshal(q.Body["tools"])
			got = fmt.Sprintf("%s model=%v key=%s tools=%s", q.Path, q.Body["model"], q.Key, tools)
			switch {
			case q.Body["model"] != "claude-sonnet-search":
				err = fmt.Errorf("search model %v", q.Body["model"])
			case q.Key != "sk-search-model-e2e":
				err = fmt.Errorf("search key %q", q.Key)
			case !strings.Contains(string(tools), "web_search_20250305"):
				err = fmt.Errorf("no web_search server tool: %s", tools)
			default:
				err = toolResult(body, "https://e.huawei.com/fake/5310")
			}
			break
		}
	}
	r.step("用模型搜索：web_search 走自定义 Anthropic 兼容地址，带选的模型、它自己的 key 和 web_search 服务端工具；结果回到对话", err, got)

	// 2. Each key stays with its own service.
	err = nil
	if chat.SawKey("sk-search-model-e2e") {
		err = fmt.Errorf("the chat service saw the search key")
	}
	for _, q := range reqs {
		if strings.Contains(q.Key+q.Auth, "sk-chat-e2e") {
			err = fmt.Errorf("the search service saw the chat key")
		}
	}
	r.step("搜索的 key 不进对话服务，对话的 key 不进搜索服务", err, "")

	// 3. Exa: the idle runtime restarts on the change; the bridge's
	// provider posts Exa's request; the key is not in a shell's
	// environment.
	if err := a.Creds.SetSearchKey("exa", "exa-key-e2e"); err != nil {
		t.Fatal(err)
	}
	set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: "exa", BaseURL: search.URL} })
	mu.Lock()
	shellCmd = `echo "KEY=[${ALCOVE_WEB_SEARCH_KEY}]"`
	mu.Unlock()
	allBodies()
	id2, err := send()
	reqs = search.take()
	all := allBodies()
	got = ""
	if err == nil && id2 == id1 {
		err = fmt.Errorf("runtime %s was not restarted", id1)
	}
	if err == nil {
		err = fmt.Errorf("Exa got no /search request (got %d requests)", len(reqs))
		for _, q := range reqs {
			if q.Path == "/search" && q.Key != "" {
				got = fmt.Sprintf("x-api-key=%s query=%v numResults=%v", q.Key, q.Body["query"], q.Body["numResults"])
				switch {
				case q.Key != "exa-key-e2e":
					err = fmt.Errorf("Exa key %q", q.Key)
				case q.Body["query"] != "OceanStor 5310":
					err = fmt.Errorf("Exa query %v", q.Body["query"])
				default:
					err = toolResult(all, "https://exa.example/fake/OceanStor-5310")
				}
				break
			}
		}
	}
	if err == nil && !strings.Contains(all, "exa highlight") {
		err = fmt.Errorf("Exa's highlight is not in the tool result")
	}
	// What the shell printed: KEY=[…] other than the command's own text.
	printed := ""
	for _, part := range strings.Split(all, "KEY=[")[1:] {
		if v, _, ok := strings.Cut(part, "]"); ok && !strings.HasPrefix(v, "${") {
			printed = "KEY=[" + v + "]"
		}
	}
	if err == nil && printed != "KEY=[]" {
		err = fmt.Errorf("a shell command saw the search key, or did not run: printed %q", printed)
	}
	got += "；shell 打印 " + printed
	r.step("Exa：换设置后空闲运行时重启；按 Exa 的接口发请求（/search、x-api-key）；结果和摘要回到对话；shell 里看不到搜索的 key", err, got)

	// 4. Tavily.
	mu.Lock()
	shellCmd = ""
	mu.Unlock()
	if err := a.Creds.SetSearchKey("tavily", "tvly-key-e2e"); err != nil {
		t.Fatal(err)
	}
	set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: "tavily", BaseURL: search.URL} })
	_, err = send()
	reqs = search.take()
	all = allBodies()
	got = ""
	if err == nil {
		err = fmt.Errorf("Tavily got no /search request (got %d requests)", len(reqs))
		for _, q := range reqs {
			if q.Path == "/search" && q.Auth != "" {
				got = fmt.Sprintf("authorization=%s max_results=%v", q.Auth, q.Body["max_results"])
				if q.Auth != "Bearer tvly-key-e2e" {
					err = fmt.Errorf("Tavily auth %q", q.Auth)
				} else {
					err = toolResult(all, "https://tavily.example/fake/OceanStor-5310")
				}
				break
			}
		}
	}
	if err == nil && !strings.Contains(all, "tavily answer") {
		err = fmt.Errorf("Tavily's answer is not in the tool result")
	}
	r.step("Tavily：按 Tavily 的接口发请求（/search、Bearer）；结果和它的回答回到对话", err, got)

	// 5. A choice that cannot run is reported and does not stop tasks.
	search.take()
	err = nil
	set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: "exa", BaseURL: "api.exa.ai"} })
	problem := a.WebSearchProblem()
	if !strings.Contains(problem, "接口地址") {
		err = fmt.Errorf("an address with no scheme: problem %q", problem)
	}
	if err == nil {
		set(func(s *app.Settings) {
			s.WebSearch = app.WebSearch{Kind: app.SearchModel, Credential: "deleted-credential"}
		})
		if p := a.WebSearchProblem(); !strings.Contains(p, "删除") {
			err = fmt.Errorf("deleted credential: problem %q", p)
		} else {
			problem += "；" + p
		}
	}
	if err == nil {
		if a.Creds.SetSearchKey("exa", "") != nil {
			err = fmt.Errorf("cannot remove the Exa key")
		}
		set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: "exa"} })
		if p2 := a.WebSearchProblem(); !strings.Contains(p2, "Exa") {
			err = fmt.Errorf("no key: problem %q", p2)
		} else {
			problem += "；" + p2
		}
	}
	if err == nil {
		// The task still starts (web_search then falls back to dsh's own,
		// which has no key here and fails as a tool error, not a launch).
		// Nothing goes to the search service any more: the last choice that
		// ran (Tavily, step 4) is not kept on.
		set(func(s *app.Settings) {
			s.WebSearch = app.WebSearch{Kind: app.SearchModel, Credential: "deleted-credential"}
		})
		_, err = send()
		if reqs := search.take(); err == nil && len(reqs) != 0 {
			err = fmt.Errorf("the search service still got %d requests, first %s", len(reqs), reqs[0].Path)
		}
	}
	r.step("选的搜索用不了（地址不对、服务已删、没填 key）：设置页说明原因，任务照常启动，也不再发给原来的搜索服务", err, problem)

	// 6. 试一下 on the settings page.
	hits, err := a.TestWebSearch(ctx, app.WebSearch{Kind: app.SearchModel, Credential: searchCred.ID}, "OceanStor 5310")
	got = fmt.Sprint(hits)
	if err == nil && (len(hits) != 1 || hits[0].URL != "https://e.huawei.com/fake/5310") {
		err = fmt.Errorf("hits %v", hits)
	}
	if err == nil {
		search.mu.Lock()
		search.noSearch = true
		search.mu.Unlock()
		_, e := a.TestWebSearch(ctx, app.WebSearch{Kind: app.SearchModel, Credential: searchCred.ID}, "OceanStor 5310")
		if e == nil || !strings.Contains(e.Error(), "没有联网搜索") {
			err = fmt.Errorf("a model that does not search passed 试一下: %v", e)
		} else {
			got += "；不搜索的模型：" + e.Error()
		}
		search.mu.Lock()
		search.noSearch = false
		search.mu.Unlock()
	}
	if err == nil {
		// A DeepSeek credential with its chat address written out (…/v1)
		// searches at DeepSeek's Anthropic path under it, as with the
		// address left out.
		ds, e := a.Creds.Add("DeepSeek 写明地址", "deepseek-official", search.URL+"/v1", "sk-ds-base-e2e", "deepseek-v4-pro")
		if e == nil {
			search.take()
			_, e = a.TestWebSearch(ctx, app.WebSearch{Kind: app.SearchModel, Credential: ds.ID}, "OceanStor 5310")
		}
		reqs := search.take()
		if e != nil || len(reqs) != 1 || reqs[0].Path != "/anthropic/v1/messages" {
			err = fmt.Errorf("DeepSeek with a base address: %v, requests %v", e, reqs)
		} else {
			got += "；DeepSeek 写明地址时请求 " + reqs[0].Path
		}
	}
	r.step("设置页「试一下」：能搜的模型列出结果；不会搜的模型说明没有联网搜索；DeepSeek 写明地址时走它的 /anthropic", err, got)
	_ = runtimes
}

func clipTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

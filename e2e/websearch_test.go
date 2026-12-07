//go:build e2e

// End-to-end checks for Index search and the host settings probe. A change
// might leave the old search runtime running, expose a key to a shell,
// send the wrong provider request, or drop results from the conversation.
// Invalid settings must still allow a chat turn. The settings probe must
// distinguish a model that returns search results from one that cannot search.
package e2e

import (
	"context"
	"encoding/json"
	"errors"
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
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// searchService is a fake search endpoint: an Anthropic Messages server
// and an OpenAI Responses server whose models search (POST /v1/messages,
// POST /v1/responses), Exa (POST /search with x-api-key) and Tavily (POST
// /search with a bearer token), by path and header. It keeps every request.
type searchService struct {
	URL      string
	mu       sync.Mutex
	requests []searchRequest
	// noSearch makes the models answer without searching.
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
	case strings.HasSuffix(r.URL.Path, "/responses"):
		if noSearch {
			json.NewEncoder(w).Encode(map[string]any{"object": "response", "status": "completed", "output": []any{
				map[string]any{"type": "message", "role": "assistant", "content": []any{
					map[string]any{"type": "output_text", "text": "I cannot search the web.", "annotations": []any{}}}}}})
			return
		}
		// Like OpenAI's: a web_search_call lists its sources only when include asks.
		action := map[string]any{"type": "search", "query": "OceanStor 5310"}
		if inc, _ := body["include"].([]any); len(inc) > 0 && inc[0] == "web_search_call.action.sources" {
			action["sources"] = []any{map[string]any{"type": "url", "url": "https://e.huawei.com/fake/5310-spec"}}
		}
		json.NewEncoder(w).Encode(map[string]any{"object": "response", "status": "completed", "output": []any{
			map[string]any{"type": "web_search_call", "id": "ws_1", "status": "completed", "action": action},
			map[string]any{"type": "message", "role": "assistant", "content": []any{
				map[string]any{"type": "output_text", "text": "Responses: up to 128 controllers.", "annotations": []any{
					map[string]any{"type": "url_citation", "url": "https://e.huawei.com/fake/5310", "title": "OceanStor 5310", "start_index": 0, "end_index": 9}}}}},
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

type searchChat struct {
	model                *fakemodel.Server
	set                  func(func(*app.Settings))
	send                 func() (string, error)
	lastBody, takeBodies func() string
	setShell             func(string)
}

func startSearchChat(t *testing.T, ctx context.Context, a *app.App, work, kind string) searchChat {
	t.Helper()
	chat, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(chat.Close)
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
	set := func(f func(*app.Settings)) {
		t.Helper()
		st, err := a.Settings()
		if err != nil {
			t.Fatal(err)
		}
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
	send := func() (string, error) {
		turn++
		p, err := a.OpenWorkspaceRuntime(ctx, w.ID, kind)
		if err != nil {
			return "", err
		}
		sid := fmt.Sprintf("search-%d-%d", turn, time.Now().UnixNano())
		if _, err := p.PromptText(ctx, sid, "查一下 OceanStor 5310"); err != nil {
			return p.ID, err
		}
		wctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		err = p.Wait(wctx, sid)
		return p.ID, err
	}
	return searchChat{
		model: chat, set: set, send: send, lastBody: lastBody, takeBodies: allBodies,
		setShell: func(command string) {
			mu.Lock()
			shellCmd = command
			mu.Unlock()
		},
	}
}

func searchToolResult(body, want string) error {
	if !strings.Contains(body, `"tool_result"`) {
		return fmt.Errorf("the model's last request has no tool result")
	}
	if !strings.Contains(body, want) {
		return fmt.Errorf("the tool result does not carry %q: %s", want, clipTail(body, 600))
	}
	return nil
}

func TestWebSearch(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "Index 联网搜索 e2e：Exa、Tavily 与会搜索的模型", file: "websearch.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	a := testApp(t, work, app.Config{Answerer: &scriptedAnswerer{outcome: "allowed-once"}})
	defer a.Close()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	search := startSearchService(t)
	chat := startSearchChat(t, ctx, a, work, alrt.KindIndex)

	chat.set(func(s *app.Settings) { s.WebSearch = app.WebSearch{} })
	id1, err := chat.send()
	if err != nil {
		t.Fatal(err)
	}
	if len(chat.model.Requests()) == 0 || strings.Contains(chat.lastBody(), `"name":"web_search"`) {
		t.Fatal("Index should answer without offering search when no search API is configured")
	}
	// Exa must replace the idle runtime and keep its key out of child shells.
	if err := a.Creds.SetSearchKey("exa", "exa-key-e2e"); err != nil {
		t.Fatal(err)
	}
	chat.set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: "exa", BaseURL: search.URL} })
	command := `echo "KEY=[${ALCOVE_WEB_SEARCH_KEY}]"`
	if runtime.GOOS == "windows" {
		command = `Write-Output "KEY=[$env:ALCOVE_WEB_SEARCH_KEY]"`
	}
	chat.setShell(command)
	chat.takeBodies()
	id2, err := chat.send()
	reqs := search.take()
	all := chat.takeBodies()
	got := ""
	if err == nil && id2 == id1 {
		err = fmt.Errorf("runtime %s was not restarted", id1)
	}
	if err == nil {
		err = fmt.Errorf("Exa got no /search request (got %d requests)", len(reqs))
		for _, q := range reqs {
			if q.Path == "/search" && q.Key != "" {
				got = fmt.Sprintf("query=%v numResults=%v", q.Body["query"], q.Body["numResults"])
				switch {
				case q.Key != "exa-key-e2e":
					err = errors.New("wrong Exa key")
				case q.Body["query"] != "OceanStor 5310":
					err = fmt.Errorf("Exa query %v", q.Body["query"])
				default:
					err = searchToolResult(all, "https://exa.example/fake/OceanStor-5310")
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
		if v, _, ok := strings.Cut(part, "]"); ok && !strings.HasPrefix(v, "${") && !strings.HasPrefix(v, "$env:") {
			printed = "KEY=[" + v + "]"
		}
	}
	if err == nil && (printed != "KEY=[]" || chat.model.SawKey("exa-key-e2e")) {
		err = errors.New("the Exa key reached the model or shell, or the shell did not run")
	}
	if printed == "KEY=[]" {
		got += "；shell 打印 KEY=[]"
	}
	r.step("Exa：换设置后空闲运行时重启；按 Exa 的接口发请求（/search、x-api-key）；结果和摘要回到对话；shell 里看不到搜索的 key", err, got)

	// 4. Tavily.
	chat.setShell("")
	if err := a.Creds.SetSearchKey("tavily", "tvly-key-e2e"); err != nil {
		t.Fatal(err)
	}
	chat.set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: "tavily", BaseURL: search.URL} })
	_, err = chat.send()
	reqs = search.take()
	all = chat.takeBodies()
	got = ""
	if err == nil {
		err = fmt.Errorf("Tavily got no /search request (got %d requests)", len(reqs))
		for _, q := range reqs {
			if q.Path == "/search" && q.Auth != "" {
				got = fmt.Sprintf("max_results=%v", q.Body["max_results"])
				if q.Auth != "Bearer tvly-key-e2e" {
					err = errors.New("wrong Tavily key")
				} else {
					err = searchToolResult(all, "https://tavily.example/fake/OceanStor-5310")
				}
				break
			}
		}
	}
	if err == nil && !strings.Contains(all, "tavily answer") {
		err = fmt.Errorf("Tavily's answer is not in the tool result")
	}
	if err == nil && chat.model.SawKey("tvly-key-e2e") {
		err = errors.New("the Tavily key reached the chat model")
	}
	r.step("Tavily：按 Tavily 的接口发请求（/search、Bearer）；结果和它的回答回到对话", err, got)

	// 4b. A model that searches, on an Anthropic Messages service and on an
	// OpenAI Responses one: Index asks it once per query with its own key,
	// and its answer and pages come back to the conversation.
	chat.setShell("")
	searchCred, err := a.Creds.AddCustom("搜索网关", search.URL, "anthropic-messages", "sk-search-model-e2e", "claude-haiku-5-5")
	if err != nil {
		t.Fatal(err)
	}
	responsesCred, err := a.Creds.AddCustom("Responses 网关", search.URL+"/v1", "openai-responses", "sk-responses-e2e", "gpt-6.1-sol")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct{ name, cred, path, key, model, answer string }{
		{"Anthropic Messages", searchCred.ID, "/v1/messages", "sk-search-model-e2e", "claude-haiku-5-5", "Up to 128 controllers."},
		{"OpenAI Responses", responsesCred.ID, "/v1/responses", "sk-responses-e2e", "gpt-6.1-sol", "Responses: up to 128 controllers."},
	} {
		search.take()
		chat.set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: app.SearchModel, Credential: m.cred} })
		chat.takeBodies()
		_, err = chat.send()
		reqs := search.take()
		all := chat.takeBodies()
		got := ""
		if err == nil {
			err = fmt.Errorf("the search model got no %s request (got %v)", m.path, reqs)
			for _, q := range reqs {
				if q.Path != m.path {
					continue
				}
				got = fmt.Sprintf("%s model=%v", q.Path, q.Body["model"])
				key := q.Key
				if m.path == "/v1/responses" {
					key = strings.TrimPrefix(q.Auth, "Bearer ")
				}
				switch {
				case key != m.key:
					err = fmt.Errorf("wrong key at %s", m.path)
				case q.Body["model"] != m.model:
					err = fmt.Errorf("model %v at %s", q.Body["model"], m.path)
				default:
					err = searchToolResult(all, "https://e.huawei.com/fake/5310")
				}
				break
			}
		}
		if err == nil && !strings.Contains(all, m.answer) {
			err = fmt.Errorf("the model's answer is not in the tool result")
		}
		if err == nil && chat.model.SawKey(m.key) {
			err = errors.New("the search model's key reached the chat model")
		}
		r.step("用模型搜索（"+m.name+"）：Index 带这个服务的 key 和模型调它的 web_search；模型的回答和网页回到对话；key 不进对话模型", err, got)
	}

	// 5. A choice that cannot run is reported and does not stop tasks.
	search.take()
	err = nil
	chat.set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: "exa", BaseURL: "api.exa.ai"} })
	problem := a.WebSearchProblem()
	if !strings.Contains(problem, "接口地址") {
		err = fmt.Errorf("an address with no scheme: problem %q", problem)
	}
	if err == nil {
		chat.set(func(s *app.Settings) {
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
		chat.set(func(s *app.Settings) { s.WebSearch = app.WebSearch{Kind: "exa"} })
		if p2 := a.WebSearchProblem(); !strings.Contains(p2, "Exa") {
			err = fmt.Errorf("no key: problem %q", p2)
		} else {
			problem += "；" + p2
		}
	}
	if err == nil {
		// The task still starts and Index no longer offers search.
		// The previous choice (Tavily) receives no requests.
		chat.set(func(s *app.Settings) {
			s.WebSearch = app.WebSearch{Kind: app.SearchModel, Credential: "deleted-credential"}
		})
		chat.takeBodies()
		_, err = chat.send()
		if err == nil && strings.Contains(chat.lastBody(), `"name":"web_search"`) {
			err = errors.New("Index still offers web_search with invalid settings")
		}
		if reqs := search.take(); err == nil && len(reqs) != 0 {
			err = fmt.Errorf("the search service still got %d requests, first %s", len(reqs), reqs[0].Path)
		}
	}
	r.step("选的搜索用不了（地址不对、服务已删、没填 key）：设置页说明原因，任务照常启动，也不再发给原来的搜索服务", err, problem)

	// 6. 试一下 on the settings page makes the requests Index makes.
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
	if err == nil {
		// An OpenAI Responses model: the pages it cited first, then the
		// others it searched; one that does not search fails.
		hits, e := a.TestWebSearch(ctx, app.WebSearch{Kind: app.SearchModel, Credential: responsesCred.ID}, "OceanStor 5310")
		switch {
		case e != nil:
			err = fmt.Errorf("Responses: %v", e)
		case len(hits) != 2 || hits[0].URL != "https://e.huawei.com/fake/5310" || hits[1].URL != "https://e.huawei.com/fake/5310-spec":
			err = fmt.Errorf("Responses hits %v", hits)
		default:
			got += "；Responses：" + fmt.Sprint(hits)
			search.mu.Lock()
			search.noSearch = true
			search.mu.Unlock()
			_, e = a.TestWebSearch(ctx, app.WebSearch{Kind: app.SearchModel, Credential: responsesCred.ID}, "OceanStor 5310")
			search.mu.Lock()
			search.noSearch = false
			search.mu.Unlock()
			if e == nil || !strings.Contains(e.Error(), "没有联网搜索") {
				err = fmt.Errorf("a Responses model that does not search passed 试一下: %v", e)
			}
		}
	}
	r.step("设置页「试一下」：能搜的模型（Messages、Responses）列出结果；不会搜的模型说明没有联网搜索；DeepSeek 写明地址时走它的 /anthropic", err, got)
}

func clipTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

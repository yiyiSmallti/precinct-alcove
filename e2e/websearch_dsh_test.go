//go:build e2e && dsh

// Model-backed search can lose the configured Messages endpoint, model,
// server tool, or results. The search and conversation keys must stay
// with their respective services.
package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestWebSearchModelDSH(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "dsh 模型联网搜索 e2e", file: "websearch-dsh.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	a := testApp(t, work, app.Config{AllowUnsigned: true, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}}, Answerer: &scriptedAnswerer{outcome: "allowed-once"}})
	defer a.Close()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	needDSHPlugin(t, a)
	search := startSearchService(t)
	chat := startSearchChat(t, ctx, a, work, "dsh")
	searchCred, err := a.Creds.AddCustom("搜索网关", search.URL, "anthropic-messages", "sk-search-model-e2e", "claude-haiku-5-5")
	if err != nil {
		t.Fatal(err)
	}
	// 1. A model that searches: dsh's DeepSeek provider goes to the custom
	// Anthropic endpoint with the chosen model (claude-sonnet-search instead of
	// the credential's claude-haiku-5-5) and its key, and the result comes back.
	chat.set(func(s *app.Settings) {
		s.WebSearch = app.WebSearch{Kind: app.SearchModel, Credential: searchCred.ID, Model: "claude-sonnet-search"}
	})
	_, err = chat.send()
	reqs := search.take()
	body := chat.lastBody()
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
			got = fmt.Sprintf("%s model=%v tools=%s", q.Path, q.Body["model"], tools)
			switch {
			case q.Body["model"] != "claude-sonnet-search":
				err = fmt.Errorf("search model %v", q.Body["model"])
			case q.Key != "sk-search-model-e2e":
				err = errors.New("wrong search key")
			case !strings.Contains(string(tools), "web_search_20250305"):
				err = fmt.Errorf("no web_search server tool: %s", tools)
			default:
				err = searchToolResult(body, "https://e.huawei.com/fake/5310")
			}
			break
		}
	}
	r.step("用模型搜索：web_search 走自定义 Anthropic 兼容地址，带选的模型、它自己的 key 和 web_search 服务端工具；结果回到对话", err, got)

	// 2. Each key stays with its own service.
	err = nil
	if !chat.model.SawKey("sk-chat-e2e") || chat.model.SawKey("sk-search-model-e2e") {
		err = fmt.Errorf("the chat service got the wrong key")
	}
	for _, q := range reqs {
		if strings.Contains(q.Key+q.Auth, "sk-chat-e2e") {
			err = fmt.Errorf("the search service saw the chat key")
		}
	}
	r.step("搜索的 key 不进对话服务，对话的 key 不进搜索服务", err, "")

}

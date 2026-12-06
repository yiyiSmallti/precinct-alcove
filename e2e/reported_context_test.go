//go:build e2e

// The context window a service states in its model list must reach Index
// and decide when it compacts. Ways this can fail, each checked below:
//   - the window is not read from the list (OpenAI context_window,
//     Anthropic max_input_tokens), or is taken for a model whose entry
//     states only its output;
//   - discovery overwrites the user's own cap, or windows of two
//     credentials serving the same model id are mixed up;
//   - the window is kept but never handed to Index (ALCOVE_ROUTE_PATCH), so
//     Index compacts at the bundled catalog's window: too late below it on
//     the official route, too early above Index's default on a custom one.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestReportedContext(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "服务上报的上下文窗口 e2e（Index）", file: "reported-context.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	a := testApp(t, work, app.Config{})
	defer a.Close()

	// One endpoint serves both credentials, as a gateway would: the same
	// model id at different windows by protocol, and the conversation.
	const shared = "deepseek-v4-pro"
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) { return nil, "ok" }
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/models":
			fmt.Fprint(w, `{"data":[{"id":"deepseek-v4-pro","context_window":98304},{"id":"deepseek-v4-flash"}]}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"deepseek-v4-pro","max_input_tokens":786432,"max_tokens":4096},{"id":"output-only","max_tokens":8192}]}`)
		default:
			model.ServeHTTP(w, req)
		}
	}))
	defer endpoint.Close()

	var mu sync.Mutex
	compacted := map[string]bool{}
	a.OnEvent = func(_ string, e alrt.Event) {
		var p struct{ SessionID string }
		if strings.Contains(string(e.Params), `"compaction/start"`) && json.Unmarshal(e.Params, &p) == nil {
			mu.Lock()
			compacted[p.SessionID] = true
			mu.Unlock()
		}
	}
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	official, err := a.Creds.Add("网关 DeepSeek", "deepseek-official", endpoint.URL, "sk-e2e-reported", shared)
	if err != nil {
		t.Fatal(err)
	}
	custom, err := a.Creds.AddCustom("网关 Anthropic", endpoint.URL, "anthropic-messages", "sk-e2e-reported-custom", shared)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Creds.SetContext(official.ID, shared, 64000); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "proj")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(ctx, "上报窗口", dir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Discovery keeps each credential's windows, and only those stated.
	var got []string
	for _, c := range []struct {
		cred   *credentials.Credential
		window int
	}{{official, 98304}, {custom, 786432}} {
		if _, err = a.Creds.RemoteModels(ctx, c.cred.ID); err != nil {
			break
		}
		saved, gerr := a.Creds.Get(c.cred.ID)
		if err = gerr; err != nil {
			break
		}
		got = append(got, fmt.Sprintf("%s=%v", saved.Provider, saved.ReportedContext))
		if len(saved.ReportedContext) != 1 || saved.ReportedContext[shared] != c.window {
			err = fmt.Errorf("%s reportedContext %v, want only %s=%d", saved.Provider, saved.ReportedContext, shared, c.window)
			break
		}
		if c.cred.ID == official.ID && saved.Context[shared] != 64000 {
			err = fmt.Errorf("discovery replaced the manual cap: %v", saved.Context)
			break
		}
	}
	r.step("读取两个凭据的模型列表：窗口按凭据和模型 ID 保存，只写给出窗口的模型，手动上限不变", err, strings.Join(got, "；"))
	if err != nil {
		return
	}

	// patchOf is the route patch a runtime was started with.
	patchOf := func(p *alrt.Process) string {
		for _, env := range p.Spec.Env {
			if v, ok := strings.CutPrefix(env, "ALCOVE_ROUTE_PATCH="); ok {
				return v
			}
		}
		return ""
	}
	// conversation runs four turns in a new session at input tokens of
	// usage each: Index decides on compaction before the fourth, the first
	// with six messages behind it.
	conversation := func(cred string, input int) (*alrt.Process, string, error) {
		st, err := a.Settings()
		if err != nil {
			return nil, "", err
		}
		st.DefaultCredential, st.Compaction = cred, app.Compaction{}
		if err := a.SaveSettings(st); err != nil {
			return nil, "", err
		}
		model.InputTokens = input
		p, err := a.OpenWorkspaceRuntime(ctx, w.ID, alrt.KindIndex)
		if err != nil {
			return nil, "", err
		}
		sid := fmt.Sprintf("reported-%d", time.Now().UnixNano())
		for i := 0; i < 4 && err == nil; i++ {
			err = turn(ctx, p, sid)
		}
		return p, sid, err
	}
	compactedIn := func(sid string) bool {
		mu.Lock()
		defer mu.Unlock()
		return compacted[sid]
	}

	// 2. The official route below the catalog's 1M: Index compacts at
	// 80% of the reported 98,304 (about 78.6K), which 90K of usage passes.
	if err := a.Creds.SetContext(official.ID, shared, 0); err != nil {
		t.Fatal(err)
	}
	p, sid, err := conversation(official.ID, 90000)
	patch := ""
	if p != nil {
		patch = patchOf(p)
	}
	if err == nil && patch != `{"deepseek-official":{"modelOverrides":{"deepseek-v4-pro":{"contextWindow":98304}}}}` {
		err = fmt.Errorf("route patch %q", patch)
	}
	if err == nil && !compactedIn(sid) {
		err = fmt.Errorf("Index did not compact at 90K of a 98,304 window")
	}
	r.step("官方路由：上限选「自动」后按服务返回的 98,304 下发，Index 在 90K 用量时压缩（目录窗口 1M 时不会）", err, patch)
	if err != nil {
		return
	}

	// 3. A custom endpoint above Index's 262,144 default: 300K of usage
	// stays under 80% of the reported 786,432, so nothing is compacted.
	p, sid, err = conversation(custom.ID, 300000)
	patch = ""
	if p != nil {
		patch = patchOf(p)
	}
	if err == nil && patch != `{"custom":{"modelOverrides":{"deepseek-v4-pro":{"contextWindow":786432}}}}` {
		err = fmt.Errorf("route patch %q", patch)
	}
	if err == nil && compactedIn(sid) {
		err = fmt.Errorf("Index compacted at 300K of a 786,432 window")
	}
	r.step("自定义接口：按服务返回的 786,432 下发，Index 在 300K 用量时不压缩（默认 262,144 时会）", err, patch)
}

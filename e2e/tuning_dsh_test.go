//go:build e2e && dsh

// dsh can refuse a model declared by Alcove, silently drop a listed model
// when adding another, accept different reasoning levels than the catalog,
// or ignore a request's context window override.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func dshTuningSpec(cfg app.Config, provider alrt.ProviderSpec, spec alrt.LaunchSpec) alrt.LaunchSpec {
	spec.Kind = provider.Kind
	spec.Command, spec.Args = provider.Command, provider.Args
	spec.Node, spec.RuntimeModules, spec.DataDir = cfg.Node, cfg.RuntimeModules, cfg.DataDir
	spec.Env = append(append([]string(nil), provider.Env...), spec.Env...)
	return spec
}

func TestModelTuningDSH(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "dsh 模型调参 e2e", file: "tuning-dsh.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	cfg := testConfig(t, work, app.Config{AllowUnsigned: true, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}}})
	a := testApp(t, work, cfg)
	defer a.Close()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	needDSHPlugin(t, a)
	providerSpec, ok := a.Runtimes.Provider("dsh")
	if !ok {
		t.Fatal("dsh provider disappeared")
	}
	model, w, _, requests := setupTuning(t, ctx, a, work)

	setTuning(t, a, "off", app.Compaction{Off: true})
	_, req, err := tuningTurn(t, ctx, a, w, "dsh", requests)
	if err == nil && (req.Thinking.Type != "disabled" || req.Output.Effort != "") {
		err = fmt.Errorf("dsh did not disable thinking: %+v", req)
	}
	r.step("关闭思考、关闭自动压缩：请求不再思考", err, "")

	// 5-6. pi-ai routes, initialize only (no request leaves): an unlisted
	// model is declared, and the catalog's levels are dsh's.
	cat := a.Catalog
	init := func(provider, mdl, effort string, env ...string) error {
		p, err := alrt.Launch(ctx, dshTuningSpec(cfg, providerSpec, alrt.LaunchSpec{
			Profile: w.Profile, Cwd: w.Dir, Provider: provider, Model: mdl, ReasoningEffort: effort,
			Env: append([]string{"OPENAI_API_KEY=sk-e2e", "ANTHROPIC_API_KEY=sk-e2e", "GEMINI_API_KEY=sk-e2e"}, env...),
		}))
		if err == nil {
			p.Stop(0)
		}
		return err
	}
	_, listed := cat.Lookup("openai", "gpt-e2e-unlisted")
	err = init("openai", "gpt-e2e-unlisted", "")
	refused := err != nil && strings.Contains(err.Error(), "no configured model")
	err = init("openai", "gpt-e2e-unlisted", "", `ALCOVE_ROUTE_PATCH={"openai":{"models":[{"id":"gpt-e2e-unlisted"}]}}`)
	if err == nil && (listed || !refused) {
		err = fmt.Errorf("listed=%v, refused without declaring=%v", listed, refused)
	}
	r.step("目录未收录的 OpenAI 模型：不声明会被拒，声明后 initialize 通过", err, "")

	// A listed conversation model and an unlisted tool model on one route
	// (a plugin's runtime): a models list replaces the served catalog, so
	// the patch names both, and each initializes; one naming only the
	// unlisted model loses the listed one.
	both := `ALCOVE_ROUTE_PATCH={"openai":{"models":[{"id":"gpt-6.1-sol"},{"id":"gpt-e2e-unlisted"}]}}`
	err = init("openai", "gpt-6.1-sol", "", both)
	if err == nil {
		err = init("openai", "gpt-e2e-unlisted", "", both)
	}
	if err == nil && init("openai", "gpt-6.1-sol", "", `ALCOVE_ROUTE_PATCH={"openai":{"models":[{"id":"gpt-e2e-unlisted"}]}}`) == nil {
		err = fmt.Errorf("a models list without gpt-6.1-sol still served it")
	}
	r.step("同一路由上对话用目录里的模型、工具模型未收录：两个都声明后都能 initialize，只声明未收录的会丢掉对话模型", err, "")

	var mismatches []string
	checked := 0
	for _, c := range []struct{ provider, model string }{
		{"openai", "gpt-6.1-sol"}, {"openai", "gpt-4.1"}, {"anthropic", "claude-opus-4-6"},
		{"anthropic", "claude-sonnet-5-5"}, {"google", "gemini-3.1-pro-preview"},
	} {
		m, ok := cat.Lookup(c.provider, c.model)
		if !ok {
			mismatches = append(mismatches, c.model+": not in catalog")
			continue
		}
		for _, e := range catalog.Efforts {
			err := init(c.provider, c.model, e)
			checked++
			if accepted := err == nil; accepted != m.Supports(e) {
				mismatches = append(mismatches, fmt.Sprintf("%s %s: offered=%v accepted=%v", c.model, e, m.Supports(e), accepted))
			}
		}
	}
	err = nil
	if len(mismatches) > 0 {
		err = fmt.Errorf("%s", strings.Join(mismatches, "; "))
	}
	r.step("目录给出的思考档位与 dsh 实际接受的一致", err, fmt.Sprintf("%d 个模型×档位组合", checked))

	// 7. A window wider than pi-ai's own reaches the request: the runtime
	// records the window each request ran with (request/context). The
	// anthropic route is pointed at the fake model, which speaks its
	// protocol.
	gpt, _ := cat.Lookup("openai", "gpt-6.1-sol")
	claude, _ := cat.Lookup("anthropic", "claude-sonnet-5-5")
	wide := claude.Context + 500000
	patch, _ := json.Marshal(map[string]any{"anthropic": map[string]any{
		"baseURL":        model.URL,
		"modelOverrides": map[string]any{"claude-sonnet-5-5": map[string]any{"contextWindow": wide}},
	}})
	window, err := requestWindow(ctx, dshTuningSpec(cfg, providerSpec, alrt.LaunchSpec{
		Profile: w.Profile, Cwd: w.Dir, Provider: "anthropic", Model: "claude-sonnet-5-5",
		Env: []string{"ANTHROPIC_API_KEY=sk-e2e-tuning", "ALCOVE_ROUTE_PATCH=" + string(patch)},
	}))
	if err == nil && window != wide {
		err = fmt.Errorf("request ran with window %d, want %d (catalog %d)", window, wide, claude.Context)
	}
	if err == nil && (gpt.Context != 272000 || gpt.Max < 1000000) {
		err = fmt.Errorf("gpt-6.1-sol window %d, max %d", gpt.Context, gpt.Max)
	}
	r.step("上下文放大到目录窗口以上：请求按新窗口运行（gpt-6.1-sol 可选到 1.05M）", err,
		fmt.Sprintf("claude-sonnet-5-5 目录 %d → 请求 %d；gpt-6.1-sol 默认 %d，最大 %d", claude.Context, window, gpt.Context, gpt.Max))
}

// requestWindow runs one turn of model on route and returns the context
// window the runtime recorded for its request.
func requestWindow(ctx context.Context, spec alrt.LaunchSpec) (int, error) {
	p, err := alrt.Launch(ctx, spec)
	if err != nil {
		return 0, err
	}
	defer p.Stop(0)
	window := make(chan int, 1)
	go func() {
		for ev := range p.Events() {
			var e struct {
				Event struct {
					Type string `json:"type"`
					Data struct {
						ContextWindow int `json:"contextWindow"`
					} `json:"data"`
				} `json:"event"`
			}
			if json.Unmarshal(ev.Params, &e) == nil && e.Event.Type == "request/context" {
				select {
				case window <- e.Event.Data.ContextWindow:
				default:
				}
			}
		}
	}()
	sid := fmt.Sprintf("wide-%d", time.Now().UnixNano())
	if _, err := p.PromptText(ctx, sid, "hi"); err != nil {
		return 0, err
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := p.Wait(wctx, sid); err != nil {
		return 0, err
	}
	select {
	case n := <-window:
		return n, nil
	case <-time.After(5 * time.Second):
		return 0, fmt.Errorf("no request/context event; stderr: %s", p.Stderr(20))
	}
}

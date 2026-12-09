//go:build e2e

// Index must receive Alcove's selected and supported reasoning levels and
// compaction settings, reopen on a tuning change, and run an offered model
// from a known provider even when its model ID is absent from Index.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type tuningRequest struct {
	Model    string `json:"model"`
	Thinking struct {
		Type   string `json:"type"`
		Budget int    `json:"budget_tokens"`
	} `json:"thinking"`
	Output struct {
		Effort string `json:"effort"`
	} `json:"output_config"`
}

func TestModelTuning(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "Index 模型调参 e2e", file: "tuning.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	a := testApp(t, work, app.Config{})
	defer a.Close()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	_, w, cred, requests := setupTuning(t, ctx, a, work)

	const model = "deepseek-v4-pro"
	if err := a.Creds.SetContext(cred, model, 64000); err != nil {
		t.Fatal(err)
	}
	setTuning(t, a, "low", app.Compaction{Threshold: 60})
	first, req, err := tuningTurn(t, ctx, a, w, alrt.KindIndex, requests)
	if err == nil && (req.Model != model || req.Thinking.Type != "enabled" || req.Thinking.Budget != 2048) {
		err = fmt.Errorf("wrong low-effort request: %+v", req)
	}
	if err == nil {
		catalog, _ := a.Catalog.Lookup("deepseek-official", model)
		err = checkIndexCompaction(first, true, 0.6*64000/float64(catalog.Context), 0.16*64000/float64(catalog.Context))
	}
	r.step("低档位发出 2048 token 思考预算，64K 上限按比例调低压缩阈值", err, "")
	if err != nil {
		return
	}

	setTuning(t, a, "max", app.Compaction{Threshold: 60})
	next, req, err := tuningTurn(t, ctx, a, w, alrt.KindIndex, requests)
	if err == nil && (next.ID == first.ID || req.Thinking.Type != "enabled" || req.Thinking.Budget != 16384) {
		err = fmt.Errorf("same runtime=%v, request=%+v", next.ID == first.ID, req)
	}
	r.step("改成极限档位，空闲运行时重启并发出更高的思考预算", err, "")

	setTuning(t, a, "medium", app.Compaction{Off: true})
	plain, req, err := tuningTurn(t, ctx, a, w, alrt.KindIndex, requests)
	if err == nil && (plain.Spec.ReasoningEffort != "" || req.Thinking.Type != "" || req.Output.Effort != "") {
		err = fmt.Errorf("unsupported effort reached Index: %+v", req)
	}
	if err == nil {
		catalog, _ := a.Catalog.Lookup("deepseek-official", model)
		scale := 64000 / float64(catalog.Context)
		err = checkIndexCompaction(plain, false, float64(app.DefaultThreshold)/100*scale, 0.16*scale)
	}
	r.step("不支持的 medium 档位不下发，关闭自动压缩后仍能完成回合", err, "")

	const offeredModel = "deepseek-e2e-unlisted"
	if err := a.Creds.SetModel(cred, offeredModel); err != nil {
		t.Fatal(err)
	}
	_, req, err = tuningTurn(t, ctx, a, w, alrt.KindIndex, requests)
	if err == nil && req.Model != offeredModel {
		err = fmt.Errorf("request model %q, want %q", req.Model, offeredModel)
	}
	r.step("Index 把服务商提供的额外模型 ID 发给配置的模型端点", err, "")
}

// A compatible endpoint the user adds (自定义, such as Magpie's local
// gateway) is served by Index as a reasoning model: Alcove offers it the
// efforts and passes the one chosen on.
func TestCustomEndpointEffort(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "自定义兼容接口的思考强度 e2e", file: "tuning-custom.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	a := testApp(t, work, app.Config{})
	defer a.Close()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	model, w, _, requests := setupTuning(t, ctx, a, work)
	cred, err := a.Creds.AddCustom("假 Magpie", model.URL, "anthropic-messages", "sk-e2e-custom", "gateway-model")
	if err != nil {
		t.Fatal(err)
	}
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.DefaultCredential = cred.ID
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}

	info := a.ModelInfo(*cred, "gateway-model")
	err = nil
	if !info.Supports("high") || !info.Supports("low") {
		err = fmt.Errorf("efforts offered: %v", info.Efforts)
	}
	r.step("自定义接口的模型有思考强度档位", err, strings.Join(info.Efforts, " "))
	if err != nil {
		return
	}

	setTuning(t, a, "high", app.Compaction{})
	rt, req, err := tuningTurn(t, ctx, a, w, alrt.KindIndex, requests)
	if err == nil && (req.Model != "gateway-model" || rt.Spec.ReasoningEffort != "high" || (req.Thinking.Type == "" && req.Output.Effort == "")) {
		err = fmt.Errorf("effort %q, request %+v", rt.Spec.ReasoningEffort, req)
	}
	r.step("选了 high，运行时收到并在请求里带上思考设置", err, fmt.Sprintf("thinking=%s budget=%d effort=%s", req.Thinking.Type, req.Thinking.Budget, req.Output.Effort))

	setTuning(t, a, "off", app.Compaction{})
	_, req, err = tuningTurn(t, ctx, a, w, alrt.KindIndex, requests)
	if err == nil && req.Thinking.Type == "enabled" {
		err = fmt.Errorf("thinking still on: %+v", req)
	}
	r.step("选了 off，请求不再开思考", err, "")
}

func setupTuning(t *testing.T, ctx context.Context, a *app.App, work string) (*fakemodel.Server, *workspace.Workspace, string, <-chan tuningRequest) {
	t.Helper()
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Close)
	requests := make(chan tuningRequest, 1)
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		var req tuningRequest
		if json.Unmarshal(body, &req) == nil {
			select {
			case requests <- req:
			default:
			}
		}
		return nil, "ok"
	}
	cred, err := a.Creds.Add("假 DeepSeek", "deepseek-official", model.URL, "sk-e2e-tuning", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "proj")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(ctx, "调参", dir)
	if err != nil {
		t.Fatal(err)
	}
	return model, w, cred.ID, requests
}

func setTuning(t *testing.T, a *app.App, effort string, compaction app.Compaction) {
	t.Helper()
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.ReasoningEffort, st.Compaction = effort, compaction
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
}

func tuningTurn(t *testing.T, ctx context.Context, a *app.App, w *workspace.Workspace, kind string, requests <-chan tuningRequest) (*alrt.Process, tuningRequest, error) {
	t.Helper()
	select {
	case <-requests:
	default:
	}
	p, err := a.OpenWorkspaceRuntime(ctx, w.ID, kind)
	if err != nil {
		return nil, tuningRequest{}, err
	}
	if err := turn(ctx, p, fmt.Sprintf("tune-%d", time.Now().UnixNano())); err != nil {
		return nil, tuningRequest{}, err
	}
	select {
	case req := <-requests:
		return p, req, nil
	default:
		return nil, tuningRequest{}, fmt.Errorf("%s did not reach the fake model", kind)
	}
}

func checkIndexCompaction(p *alrt.Process, enabled bool, threshold, retain float64) error {
	for _, env := range p.Spec.Env {
		if value, ok := strings.CutPrefix(env, "ALCOVE_COMPACTION="); ok {
			var cfg struct {
				Auto      bool    `json:"auto"`
				Threshold float64 `json:"thresholdRatio"`
				Retain    float64 `json:"retainRatio"`
			}
			if err := json.Unmarshal([]byte(value), &cfg); err != nil {
				return err
			}
			if cfg.Auto != enabled || math.Abs(cfg.Threshold-threshold) > 1e-10 || math.Abs(cfg.Retain-retain) > 1e-10 {
				return fmt.Errorf("Index compaction config %s", value)
			}
			return nil
		}
	}
	return fmt.Errorf("Index launch missing ALCOVE_COMPACTION")
}

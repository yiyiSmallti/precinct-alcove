package shell

import (
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestCLIModelDiscovery(t *testing.T) {
	models := agyModels("Fetching available models...\nneon-high\tNeon (High)\nneon-low\tNeon (Low)\r\nother\tOther\n")
	if len(models) != 2 || models[0].label != "Neon" || !slices.Equal(models[0].efforts, []string{"high", "low"}) {
		t.Fatal(models)
	}
	d := &cliDraft{models: models, Options: termsess.Options{Model: "neon-high", Effort: "low"}}
	v := wsView{draftRuntime: draftTerminal + termsess.Agy, cliDrafts: map[string]*cliDraft{termsess.Agy: d}}
	l := termsess.Launch{Program: termsess.Agy, Options: v.cliOptions(termsess.Agy, "hello")}
	if !slices.Equal(l.Args(), []string{"agy", "--model", "neon-low"}) {
		t.Fatal(l.Args())
	}
	models = claudeModels(`{"response":{"request_id":"models","response":{"models":[{"value":"default"},{"value":"opus","resolvedModel":"claude-opus-5-5","supportedEffortLevels":["xhigh","unknown"]},{"value":"haiku","displayName":"Haiku"}]}}}`)
	if len(models) != 2 || models[0].label != "claude-opus-5-5" || models[0].id != "opus" || !slices.Equal(models[0].efforts, []string{"xhigh"}) || len(models[1].efforts) != 0 {
		t.Fatal(models)
	}
}

func TestCLIGroupedSelection(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := openWorkspace(s, "rt1")
	tt.Frame()
	s.mu.Lock()
	v.draftRuntime = draftTerminal + termsess.Agy
	v.cliDrafts = map[string]*cliDraft{termsess.Agy: {models: agyModels("neon-high\tNeon (High)\nneon-low\tNeon (Low)\nother\tOther\n")}}
	s.mu.Unlock()
	tt.Frame()
	for _, item := range []string{"Antigravity CLI 启动设置", "选择模型", "Neon", "选择思考强度", "低 (low)"} {
		if err := tt.Click(item); err != nil {
			t.Fatalf("%s %v %v", item, err, tt.Texts())
		}
		tt.Frame()
	}
	s.mu.Lock()
	got := v.cliOptions(termsess.Agy, "hi")
	s.mu.Unlock()
	if got.Model != "neon-low" || got.Effort != "" {
		t.Fatal(got)
	}
	for _, item := range []string{"选择模型", "Other"} {
		if err := tt.Click(item); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if tt.HasText("思考强度") {
		t.Fatal("effort left visible")
	}
}

package shell

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestCLIComposer(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := openWorkspace(s, "rt1")
	tt.Frame()
	s.mu.Lock()
	v.draftRuntime = draftTerminal + termsess.Agy
	v.cliDrafts = map[string]*cliDraft{termsess.Agy: {models: []cliModel{{id: "neon", label: "neon", efforts: []string{"high"}}}}}
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("还没有模型凭据") {
		t.Fatal("CLI uses its own account")
	}
	if err := tt.Click("Antigravity CLI 启动设置"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	for _, label := range []string{"权限模式", "思考强度", "终端沙箱"} {
		if !tt.HasText(label) {
			t.Fatalf("missing %s: %v", label, tt.Texts())
		}
	}
	for _, label := range []string{"选择权限模式", "计划模式", "选择模型", "neon"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := termsess.Launch{Program: termsess.Agy, Options: v.cliOptions(termsess.Agy, "hi")}
	if !slices.Equal(l.Args(), []string{"agy", "--model", "neon", "--mode", "plan"}) {
		t.Fatalf("args %q", l.Args())
	}
	if v.cliOptions(termsess.Agy, "hi").Model != "neon" || v.cliOptions(termsess.Agy, "").Model != "" || v.cliOptions(termsess.Claude, "hi").Model != "" {
		t.Fatal("incorrect draft scope")
	}
}

func TestCLIHostRequest(t *testing.T) {
	req := mesh.TerminalStartRequest{WorkspaceID: "w1", Program: termsess.Agy, Options: termsess.Options{Model: "neon", Mode: "plan", Effort: "high", Sandbox: true}}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var got mesh.TerminalStartRequest
	if err := json.Unmarshal(data, &got); err != nil || got != req {
		t.Fatalf("request %v: %v", got, err)
	}
}

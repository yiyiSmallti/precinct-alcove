//go:build e2e

package e2e

// Failure modes: omitted kind starts dsh, ensure returns the wrong home or
// reuses a stopped process, background calls require workspace_session,
// Index loses prompt options, or idle is sent under the workspace address.

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/dsh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestPluginRuntimeIndex(t *testing.T) {
	node, index, modules := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_INDEX_BIN"), os.Getenv("ALCOVE_RUNTIME_MODULES")
	if node == "" || index == "" || modules == "" {
		t.Skip("set ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES")
	}
	ctx, work := standaloneStoreContext(t), shortTemp(t)
	pub, key, err := ed25519.GenerateKey(nil)
	standaloneStoreMust(t, err)
	log := filepath.Join(work, "sidecar.log")
	t.Setenv("MCPE2E_SIDECAR_LOG", log)
	a, _ := standaloneStoreStart(t, ctx, app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: "0.1.0", Node: node, IndexBin: index, RuntimeModules: modules, TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}}})
	model, err := fakeopenai.Start()
	standaloneStoreMust(t, err)
	defer model.Close()
	_, err = a.Creds.AddCustom("fixture", model.URL+"/v1", "openai-completions", "fixture", "fixture-model")
	standaloneStoreMust(t, err)
	plan, err := a.PreparePlugin(ctx, mcpPack(t, work, key, "", mcpArchive{alcove: map[string]any{"profiles": []string{"daily"}, "capabilities": []string{"background"}, "mcp": nil}}))
	standaloneStoreMust(t, err)
	if !plan.OK() {
		t.Fatalf("prepare: %v", plan.Problems)
	}
	_, err = a.InstallPlugin(ctx, plan)
	standaloneStoreMust(t, err)
	line, err := waitLog(log, func(m map[string]any) bool { return m["port"] != nil })
	standaloneStoreMust(t, err)
	url := fmt.Sprintf("http://127.0.0.1:%v", line["port"])
	call := func(method string, q map[string]any) map[string]any {
		t.Helper()
		r, err := mcpHostCall(url, method, q)
		standaloneStoreMust(t, err)
		return r
	}
	reject := func(method string, q map[string]any, code string) {
		t.Helper()
		_, err := mcpHostCall(url, method, q)
		if err == nil || !strings.Contains(err.Error(), "host error "+code+":") {
			t.Fatalf("%s: want %s, got %v", method, code, err)
		}
	}
	cwd := filepath.Join(work, "bot")
	standaloneStoreMust(t, os.Mkdir(cwd, 0700))
	ensure := map[string]any{"profile": "daily", "cwd": cwd}
	h := call("runtime.ensure", ensure)
	id, ok := h["runtimeId"].(string)
	if !ok || id == "" || h["kind"] != "index" || h["home"] != filepath.Join(cwd, ".alcove-index") {
		t.Fatalf("ensure: %v", h)
	}
	ensure["kind"] = "index"
	if call("runtime.ensure", ensure)["runtimeId"] != id {
		t.Fatal("explicit Index replaced default Index")
	}
	reject("session.cancel", map[string]any{"runtimeId": id, "sessionId": "../bad"}, "-32602")
	reject("session.cancel", map[string]any{"workspaceId": "w", "sessionId": "task-x"}, "-32030")
	const session = "master:bot"
	prompt := map[string]any{"runtimeId": id, "sessionId": session, "text": "runtime prompt marker", "messageId": "m1", "mode": "queue", "agent": map[string]any{"systemPrompt": "runtime agent marker", "model": "default", "tools": []string{}}}
	res := call("session.prompt", prompt)
	if res["messageId"] != "m1" || res["duplicate"] != false {
		t.Fatalf("prompt: %v", res)
	}
	idle, err := waitLog(log, func(m map[string]any) bool { return m["notification"] == "onSessionIdle" })
	standaloneStoreMust(t, err)
	ev, _ := idle["params"].(map[string]any)
	if ev["runtimeId"] != id || ev["workspaceId"] != nil || ev["sessionId"] != session || ev["error"] != nil || fmt.Sprint(ev["text"]) == "" {
		t.Fatalf("idle: %v", ev)
	}
	if bodies := model.Bodies(); len(bodies) != 1 || !strings.Contains(bodies[0], "runtime agent marker") || !strings.Contains(bodies[0], "runtime prompt marker") {
		t.Fatal("model did not receive the agent prompt")
	}
	if call("session.prompt", prompt)["duplicate"] != true {
		t.Fatal("replayed message was accepted again")
	}
	cancel := map[string]any{"runtimeId": id, "sessionId": session}
	if call("session.cancel", cancel)["cancelled"] != false {
		t.Fatal("cancelled an idle session")
	}
	standaloneStoreMust(t, a.Runtimes.Stop(alrt.Key{Kind: alrt.KindIndex, Profile: "daily", Cwd: cwd}))
	if call("runtime.ensure", ensure)["runtimeId"] == id {
		t.Fatal("stopped handle reused")
	}
	reject("session.prompt", prompt, "-32030")
	reject("session.cancel", cancel, "-32030")
}

// Exercise both versions of session/prompt over stdio. Legacy runtimes
// only return a message id. Index must preserve the supplied id, source
// and agent for an injected message even though no model turn starts.
func TestRuntimePromptWire(t *testing.T) {
	ctx := standaloneStoreContext(t)
	t.Run("legacy", func(t *testing.T) {
		work := shortTemp(t)
		exe := filepath.Join(work, "fakeruntime")
		if runtime.GOOS == "windows" {
			exe += ".exe"
		}
		if out, err := exec.Command("go", "build", "-o", exe, "./fakeruntime").CombinedOutput(); err != nil {
			t.Fatalf("build fakeruntime: %v: %s", err, out)
		}
		p, err := alrt.Launch(ctx, &dsh.CLI{Home: work}, alrt.LaunchSpec{Command: exe, Cwd: work, Env: []string{"FAKE_RUNTIME_WRITE=1"}})
		standaloneStoreMust(t, err)
		defer p.Stop(0)
		id, err := p.PromptText(ctx, "legacy", "legacy text")
		standaloneStoreMust(t, err)
		b, err := os.ReadFile(filepath.Join(work, "out-legacy.txt"))
		standaloneStoreMust(t, err)
		if id == "" || string(b) != "legacy text" {
			t.Fatal("legacy prompt did not round trip")
		}
	})
	t.Run("Index_inject", func(t *testing.T) {
		work := shortTemp(t)
		node, index, modules := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_INDEX_BIN"), os.Getenv("ALCOVE_RUNTIME_MODULES")
		if node == "" || index == "" || modules == "" {
			t.Skip("set the Index e2e environment")
		}
		home := filepath.Join(work, ".alcove-index")
		p, err := alrt.Launch(ctx, &dsh.CLI{Home: work, Node: node}, alrt.LaunchSpec{Command: node, Kind: alrt.KindIndex, Args: []string{index, "--home", home}, Cwd: work, RuntimeModules: modules})
		standaloneStoreMust(t, err)
		defer p.Stop(0)
		system := "wire system instruction"
		agent := json.RawMessage(`{"systemPrompt":"wire system instruction","model":"tool","tools":[]}`)
		opts := alrt.PromptOptions{MessageID: "stable", Mode: "inject", Agent: agent, Source: map[string]string{"kind": "plugin", "plugin": mcpPlugin}}
		for _, duplicate := range []bool{false, true} {
			res, err := p.PromptWith(ctx, "wire", []any{map[string]string{"type": "text", "text": "wire message"}}, opts)
			standaloneStoreMust(t, err)
			if res.MessageID != "stable" || res.Duplicate != duplicate {
				t.Fatalf("message acknowledgement: %+v", res)
			}
		}
		data, err := os.ReadFile(filepath.Join(home, "sessions", "wire", "events.jsonl"))
		standaloneStoreMust(t, err)
		for _, marker := range []string{system, "wire message", mcpPlugin, `"tools":[]`, `"model":"tool"`} {
			if !strings.Contains(string(data), marker) {
				t.Errorf("Index journal missing %q", marker)
			}
		}
		if strings.Contains(string(data), "turn/start") {
			t.Error("inject started a model turn")
		}
	})
}

//go:build e2e

package e2e

// Failure modes: omitted kind starts dsh, ensure returns the wrong home or
// reuses a stopped process, background calls require workspace_session,
// Index loses prompt options, idle is sent under the workspace address,
// or a claimed runtime and its MCP servers miss a read-only policy change,
// or a task-named conversation on a runtime outside any workspace crashes
// the session export.

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestPluginRuntimeIndex(t *testing.T) {
	ctx, work := standaloneStoreContext(t), shortTemp(t)
	pub, key, err := ed25519.GenerateKey(nil)
	standaloneStoreMust(t, err)
	log := filepath.Join(work, "sidecar.log")
	t.Setenv("MCPE2E_SIDECAR_LOG", log)
	hook := filepath.Join(work, "hook.json")
	t.Setenv("MCPE2E_LAUNCH_HOOK", hook)
	a := testApp(t, work, app.Config{TrustedKeys: []ed25519.PublicKey{pub}})
	defer a.Close()
	standaloneStoreMust(t, a.Start(ctx))
	model, err := fakeopenai.Start()
	standaloneStoreMust(t, err)
	defer model.Close()
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	model.Turn = func([]fakeopenai.Message) *fakeopenai.ToolCall { <-release; return nil }
	_, err = a.Creds.AddCustom("fixture", model.URL+"/v1", "openai-completions", "fixture", "fixture-model")
	standaloneStoreMust(t, err)
	plan, err := a.PreparePlugin(ctx, mcpPack(t, work, key, filepath.Join(work, "mcp.log"), mcpArchive{alcove: map[string]any{"profiles": []string{"daily"}, "capabilities": []string{"background", "runtime_launch_hook", "provider_endpoint"}}}))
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
	ensure := map[string]any{"profile": "daily", "cwd": cwd, "routeGeneration": "first"}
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
	if res["messageId"] != "m1" || res["duplicate"] != false || res["running"] != true {
		t.Fatalf("prompt: %v", res)
	}
	replay := call("session.prompt", prompt)
	if replay["duplicate"] != true || replay["running"] != true {
		t.Fatalf("busy replay: %v", replay)
	}
	ensure["routeGeneration"] = "second"
	if _, err := mcpHostCall(url, "runtime.ensure", ensure); err == nil {
		t.Fatal("changed route obtained a handle while the old route was busy")
	}
	finish()
	idle, err := waitLog(log, func(m map[string]any) bool { return m["notification"] == "onSessionIdle" })
	standaloneStoreMust(t, err)
	ev, _ := idle["params"].(map[string]any)
	if ev["runtimeId"] != id || ev["workspaceId"] != nil || ev["sessionId"] != session || ev["error"] != nil || fmt.Sprint(ev["text"]) == "" {
		t.Fatalf("idle: %v", ev)
	}
	if bodies := model.Bodies(); len(bodies) != 1 || !strings.Contains(bodies[0], "runtime agent marker") || !strings.Contains(bodies[0], "runtime prompt marker") {
		t.Fatal("model did not receive the agent prompt")
	}
	if replay := call("session.prompt", prompt); replay["duplicate"] != true || replay["running"] != false {
		t.Fatal("replayed message was accepted again")
	}
	cancel := map[string]any{"runtimeId": id, "sessionId": session}
	if call("session.cancel", cancel)["cancelled"] != false {
		t.Fatal("cancelled an idle session")
	}
	// The next ensure must retire the now-idle process without an explicit stop.
	replacement := call("runtime.ensure", ensure)["runtimeId"]
	if replacement == id {
		t.Fatal("idle process retained the previous route")
	}
	reject("session.prompt", prompt, "-32030")
	reject("session.cancel", cancel, "-32030")
	standaloneStoreMust(t, a.Runtimes.Stop(alrt.Key{Kind: alrt.KindIndex, Profile: "daily", Cwd: cwd}))
	if call("runtime.ensure", ensure)["runtimeId"] == replacement {
		t.Fatal("stopped handle reused")
	}

	// A conversation named like a workspace task (chat-…) on a runtime
	// outside any workspace: the session export looks for its workspace,
	// finds none and leaves it alone (no crash, no ledger).
	bg := call("runtime.ensure", ensure)["runtimeId"]
	outside := map[string]any{"runtimeId": bg, "sessionId": "chat-outside", "text": "outside marker", "messageId": "m2", "mode": "queue", "agent": prompt["agent"]}
	call("session.prompt", outside)
	_, err = waitLog(log, func(m map[string]any) bool {
		p, _ := m["params"].(map[string]any)
		return m["notification"] == "onSessionIdle" && p["sessionId"] == "chat-outside"
	})
	standaloneStoreMust(t, err)
	if _, err := os.Stat(filepath.Join(a.Layout.Root, "session-export")); err == nil {
		entries, _ := os.ReadDir(filepath.Join(a.Layout.Root, "session-export"))
		if len(entries) > 0 {
			t.Fatalf("a runtime outside any workspace got a ledger: %v", entries)
		}
	}

	// Keep the owner, model and route generation fixed across policy changes.
	call("runtime.registerLaunchHook", map[string]any{})
	keyDaily := alrt.Key{Profile: "daily", Cwd: cwd, Kind: alrt.KindIndex}
	var previous *alrt.Process
	for _, policy := range []string{"0", "1", "0"} {
		body, err := json.Marshal(map[string]any{
			"env":      map[string]string{"PRECINCT_READ_ONLY": policy, "PRECINCT_GATEWAY_URL": model.URL},
			"provider": map[string]string{"route": "precinct-gateway", "model": "fixture-model"},
		})
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, os.WriteFile(hook, body, 0600))
		readOnly := policy == "1"
		if readOnly {
			previous.Hold(true)
			_, err := mcpHostCall(url, "runtime.ensure", ensure)
			previous.Hold(false)
			if err == nil || !strings.Contains(err.Error(), "只读策略") {
				t.Fatalf("held writable runtime should refuse policy change: %v", err)
			}
		}
		h := call("runtime.ensure", ensure)
		p := a.Runtimes.Get(keyDaily)
		if p == nil || p.Spec.Owner != mcpPlugin || p.Spec.ReadOnly != readOnly ||
			slices.Contains(p.Spec.Env, "ALCOVE_READ_ONLY=1") != readOnly ||
			h["runtimeId"] != p.ID || previous == p {
			t.Fatalf("runtime.ensure did not apply owner policy %s", policy)
		}
		previous = p
		var configPath string
		for _, kv := range p.Spec.Env {
			if path, ok := strings.CutPrefix(kv, app.MCPConfigEnv+"="); ok {
				configPath = path
			}
		}
		raw, err := os.ReadFile(configPath)
		standaloneStoreMust(t, err)
		var config struct {
			MCPServers map[string]struct{ Env map[string]string }
		}
		standaloneStoreMust(t, json.Unmarshal(raw, &config))
		server, ok := config.MCPServers["alcove-e2e-mcp-tools"]
		if !ok || (server.Env["ALCOVE_READ_ONLY"] == "1") != readOnly {
			t.Fatalf("MCP server did not receive owner policy %s", policy)
		}
	}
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
		p, err := alrt.Launch(ctx, alrt.LaunchSpec{Command: exe, Cwd: work, Env: []string{"FAKE_RUNTIME_WRITE=1"}})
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
		cfg := testConfig(t, work, app.Config{})
		home := filepath.Join(cfg.DataDir, "index")
		p, err := alrt.Launch(ctx, indexLaunchSpec(cfg, alrt.LaunchSpec{Cwd: work}))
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

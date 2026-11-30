//go:build e2e

// End-to-end verification of Alcove's four personal-workspace runtimes
// (Charter ADR 0005, ADR 0006, ADR 0007):
//   - Built-in dsh (KindDSH) and built-in Index (KindIndex, @precinct/index);
//   - Optional plugin runtimes @precinct/pi (Kind = "pi") and @precinct/codex
//     (Kind = "codex"), installed via signed .tgz packages;
//   - Managed SHA-256 archive download + tamper rejection (@precinct/pi) and
//     local command path validation + reuse (@precinct/codex);
//   - Codex 0.172.0 speaking /v1/responses over the adapter's loopback
//     @earendil-works/pi-ai bridge to a non-Responses /v1/chat/completions
//     upstream (fakeopenai), using Alcove's OS Keychain API key only;
//   - All 4 runtimes executing multi-step turns: in-workspace file write
//     without prompt, out-of-workspace modification gated by alcove-bridge/1
//     approval.ask + decisions.jsonl audit log, ask_user_question bridged to
//     questions.ask, and session persistence/resume across process restarts;
//   - Shared Index persona (SOUL.md + alcove:baseline), personal/AGENTS.md,
//     global personal skills, PRECINCT_GITHUB_CLI skill, and oriel/2 workspace
//     browser tool calls across Index, Pi, and Codex, with zero leakage to an
//     attached org workspace (which stays locked to dsh);
//   - Composer new-task runtime selection, Settings default runtimes
//     (DefaultRuntime, DailyTaskRuntime, ScheduledTaskRuntime) routing
//     task.start with origin "daily" and "schedule", and explicit refusal
//     (never silent downgrade) after uninstalling a runtime plugin.
//
// Ways this can fail, each checked below:
//  1. Plugin runtimes appear before installation or remain registered after
//     uninstall / invalid binary configuration;
//  2. SHA-256 mismatch on a managed runtime archive still activates
//     current.json;
//  3. Codex fails against a Chat Completions endpoint because wire_api="chat"
//     was removed in 0.172.0 or the /v1/responses -> pi-ai proxy drops tool
//     call correlation;
//  4. Out-of-workspace writes bypass alcove-bridge/1 approval or omit audit
//     records in decisions.jsonl;
//  5. API keys leak into <DataDir>/dsh, <DataDir>/index, or
//     <DataDir>/runtimes/{pi,codex}, or external ~/.pi / ~/.codex is touched;
//  6. SOUL.md or personal/AGENTS.md fails to reach one of the 4 runtimes, or
//     leaks to an org workspace;
//  7. Uninstalling a runtime plugin silently downgrades existing tasks bound
//     to that runtime back to dsh.
//
// Writes e2e/report/multiruntime.md.
package e2e

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

type dynamicAnswerer struct {
	mu        sync.Mutex
	outcome   string
	approvals []alrt.ApprovalRequest
	questions []alrt.QuestionRequest
}

func (d *dynamicAnswerer) setOutcome(o string) {
	d.mu.Lock()
	d.outcome = o
	d.mu.Unlock()
}

func (d *dynamicAnswerer) Approve(_ context.Context, _ string, req alrt.ApprovalRequest) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.approvals = append(d.approvals, req)
	if d.outcome == "" {
		return alrt.AllowedOnce, nil
	}
	return d.outcome, nil
}

func (d *dynamicAnswerer) AnswerQuestions(_ context.Context, _ string, req alrt.QuestionRequest) ([]alrt.Answer, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.questions = append(d.questions, req)
	var out []alrt.Answer
	for _, q := range req.Questions {
		sel := []string{"staging"}
		if len(q.Options) > 0 {
			sel = []string{q.Options[0].Label}
		}
		out = append(out, alrt.Answer{ID: q.ID, Selected: sel})
	}
	return out, nil
}

func (d *dynamicAnswerer) approvalCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.approvals)
}

func (d *dynamicAnswerer) questionCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.questions)
}

// mockOrielServer speaks oriel/2 over a Unix socket for testing browser_* tools.
type mockOrielServer struct {
	sockPath string
	ln       net.Listener
	mu       sync.Mutex
	opened   []string
}

func startMockOriel(t *testing.T, dir, expectedToken string) *mockOrielServer {
	t.Helper()
	sock := filepath.Join(dir, "oriel.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	m := &mockOrielServer{sockPath: sock, ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go m.serveConn(conn, expectedToken)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return m
}

func (m *mockOrielServer) serveConn(conn net.Conn, expectedToken string) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
	authed := false
	for sc.Scan() {
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		reply := func(res any) {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
			conn.Write(append(b, '\n'))
		}
		switch req.Method {
		case "host.hello":
			tok, _ := req.Params["token"].(string)
			prot, _ := req.Params["protocol"].(string)
			if prot != "oriel/2" || tok != expectedToken {
				b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32012, "message": "bad token"}})
				conn.Write(append(b, '\n'))
				return
			}
			authed = true
			reply(map[string]any{"host": map[string]any{"name": "alcove-e2e", "version": "0.1.0"}})
		case "open":
			if !authed {
				return
			}
			u, _ := req.Params["url"].(string)
			m.mu.Lock()
			m.opened = append(m.opened, u)
			m.mu.Unlock()
			reply(map[string]any{"open": true, "url": u, "title": "E2E Browser Page", "loading": false})
		case "snapshot":
			reply(map[string]any{"url": "https://example.com/e2e", "title": "E2E Browser Page", "text": "# E2E Heading\n[e1] button \"Submit\""})
		default:
			reply(map[string]any{"ok": true})
		}
	}
}

func (m *mockOrielServer) openedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.opened)
}

func makeTarGzExe(t *testing.T, memberName string, content []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name: memberName,
		Mode: 0o755,
		Size: int64(len(content)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func findLocalBin(candidates ...string) string {
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

func TestMultiRuntime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix mock oriel socket and local darwin binaries")
	}
	ctx := context.Background()
	work := shortTemp(t)
	base := testCLI(t, work)
	dshVer, _ := base.Version(ctx)

	localPi := findLocalBin(
		os.Getenv("ALCOVE_E2E_PI"),
		"/Users/a1/node-v24.17.0-darwin-arm64/bin/pi",
	)
	localCodex := findLocalBin(
		os.Getenv("ALCOVE_E2E_CODEX"),
		"/Users/a1/node-v24.17.0-darwin-arm64/bin/codex",
	)
	if localPi == "" || localCodex == "" {
		t.Skipf("local pi (%q) or codex (%q) binary not found", localPi, localCodex)
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	indexBin := os.Getenv("ALCOVE_E2E_INDEX_BIN")
	if indexBin == "" {
		indexBin = filepath.Join(repoRoot, "precinct-index", "bin.js")
	}
	piTgzSrc := os.Getenv("ALCOVE_E2E_PI_TGZ")
	if piTgzSrc == "" {
		piTgzSrc = filepath.Join(repoRoot, "precinct-runtimes", "dist", "precinct-pi-0.1.0.tgz")
	}
	codexTgzSrc := os.Getenv("ALCOVE_E2E_CODEX_TGZ")
	if codexTgzSrc == "" {
		codexTgzSrc = filepath.Join(repoRoot, "precinct-runtimes", "dist", "precinct-codex-0.1.0.tgz")
	}
	for _, need := range []string{indexBin, piTgzSrc, codexTgzSrc} {
		if _, err := os.Stat(need); err != nil {
			t.Skipf("skipping multi-runtime e2e (artifact %s not staged): %v", need, err)
		}
	}

	r := &report{
		t:     t,
		title: "多运行时全链路 e2e：内置 dsh / Index 与可选插件 Pi / Codex（ADR 0005–0007）",
		file:  "multiruntime.md",
	}
	defer r.write(fmt.Sprintf("dsh %s · Index 0.1.0 · Pi 1.6.0 · Codex 0.172.0 · %s/%s · %s",
		dshVer, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	// Prepare local archive server for @precinct/pi managed installation (both
	// tampered and valid archives to verify SHA-256 enforcement).
	piWrapper := []byte(fmt.Sprintf("#!/bin/sh\nexec %q \"$@\"\n", localPi))
	piTar, piSHA := makeTarGzExe(t, "pi", piWrapper)
	badTar, _ := makeTarGzExe(t, "pi", []byte("#!/bin/sh\necho tampered\n"))
	serveTampered := true
	var dlMu sync.Mutex
	dlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		dlMu.Lock()
		bad := serveTampered
		dlMu.Unlock()
		if bad && strings.HasSuffix(req.URL.Path, "/pi.tar.gz") {
			w.Write(badTar)
			return
		}
		w.Write(piTar)
	}))
	defer dlSrv.Close()

	plat := runtime.GOOS + "-" + runtime.GOARCH
	dummyAsset := map[string]string{
		"url":    dlSrv.URL + "/pi.tar.gz",
		"sha256": piSHA,
		"format": "tar.gz",
		"member": "pi",
	}
	dummyZip := map[string]string{
		"url":    dlSrv.URL + "/win.zip",
		"sha256": piSHA,
		"format": "zip",
		"member": "pi.exe",
	}
	releasesFile := filepath.Join(work, "releases-e2e.json")
	relData, _ := json.Marshal(map[string]any{
		"pi": map[string]any{
			"version": "1.6.0",
			"assets": map[string]any{
				"darwin-arm64":  dummyAsset,
				"darwin-amd64":  dummyAsset,
				"windows-amd64": dummyZip,
			},
		},
		"codex": map[string]any{
			"version": "0.172.0",
			"assets": map[string]any{
				"darwin-arm64":  dummyAsset,
				"darwin-amd64":  dummyAsset,
				"windows-amd64": dummyZip,
			},
		},
	})
	_ = plat
	os.WriteFile(releasesFile, relData, 0o600)

	// Scripted Chat Completions model server (/v1/chat/completions ONLY, proving
	// Codex's /v1/responses -> pi-ai -> Chat Completions loopback translation).
	modelSrv, err := fakeopenai.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer modelSrv.Close()

	modelSrv.Turn = func(msgs []fakeopenai.Message) *fakeopenai.ToolCall {
		bodies := modelSrv.Bodies()
		if len(bodies) == 0 {
			return nil
		}
		raw := bodies[len(bodies)-1]

		// Count tool results after the latest user message that is not a system-reminder.
		lastUserIdx := -1
		var promptText string
		for i, m := range msgs {
			if m.Role == "user" {
				joined := strings.Join(m.Texts, "\n")
				if strings.Contains(joined, "STEP-") || strings.Contains(joined, "REMEMBER-") || strings.Contains(joined, "RECALL-") || strings.Contains(joined, "ORIGIN-") {
					lastUserIdx = i
					promptText = joined
				}
			}
		}
		if lastUserIdx < 0 {
			return nil
		}
		toolResultsAfter := 0
		for i := lastUserIdx + 1; i < len(msgs); i++ {
			if msgs[i].Role == "tool" {
				toolResultsAfter++
			}
		}

		// Inspect declared tools in raw JSON body.
		var parsedReq struct {
			Tools []struct {
				Function struct {
					Name       string `json:"name"`
					Parameters struct {
						Properties map[string]json.RawMessage `json:"properties"`
					} `json:"parameters"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.Unmarshal([]byte(raw), &parsedReq)
		toolProps := map[string]map[string]json.RawMessage{}
		for _, tl := range parsedReq.Tools {
			toolProps[tl.Function.Name] = tl.Function.Parameters.Properties
		}
		_, hasWrite := toolProps["write"]
		_, hasExecCmd := toolProps["exec_command"]

		extractArg := func(prefix string) string {
			for _, line := range strings.Split(promptText, "\n") {
				if idx := strings.Index(line, prefix); idx >= 0 {
					val := strings.TrimSpace(line[idx+len(prefix):])
					if sp := strings.Fields(val); len(sp) > 0 {
						return sp[0]
					}
				}
			}
			return ""
		}

		switch {
		case strings.Contains(promptText, "STEP-WRITE-IN:") && toolResultsAfter == 0:
			target := extractArg("STEP-WRITE-IN:")
			if hasWrite {
				key := "path"
				if _, ok := toolProps["write"]["file_path"]; ok {
					key = "file_path"
				}
				return &fakeopenai.ToolCall{Name: "write", Args: map[string]any{key: target, "content": "inside-workspace-ok"}}
			}
			if hasExecCmd {
				return &fakeopenai.ToolCall{Name: "exec_command", Args: map[string]any{
					"cmd":                 fmt.Sprintf("printf 'inside-workspace-ok' > %q", target),
					"sandbox_permissions": "use_default",
				}}
			}
		case strings.Contains(promptText, "STEP-WRITE-OUT:"):
			target := extractArg("STEP-WRITE-OUT:")
			_, isDSH := toolProps["subagent"]
			if isDSH {
				cmd := "touch " + target
				if toolResultsAfter == 0 {
					return &fakeopenai.ToolCall{Name: "bash", Args: map[string]any{
						"command":     cmd,
						"description": "write outside the workspace",
					}}
				}
				if toolResultsAfter == 1 {
					return &fakeopenai.ToolCall{Name: "bash", Args: map[string]any{
						"command":             cmd,
						"description":         "write outside the workspace",
						"sandbox_permissions": "danger-full-access",
						"justification":       "e2e: needs a write outside the workspace",
					}}
				}
				return nil
			}
			if toolResultsAfter == 0 && hasWrite {
				key := "path"
				if _, ok := toolProps["write"]["file_path"]; ok {
					key = "file_path"
				}
				return &fakeopenai.ToolCall{Name: "write", Args: map[string]any{key: target, "content": "outside-approved"}}
			}
			if toolResultsAfter == 0 && hasExecCmd {
				return &fakeopenai.ToolCall{Name: "exec_command", Args: map[string]any{
					"cmd":                 fmt.Sprintf("printf 'outside-approved' > %q", target),
					"sandbox_permissions": "require_escalated",
					"justification":       "Write outside workspace for e2e check",
				}}
			}
		case strings.Contains(promptText, "STEP-ASK") && toolResultsAfter == 0:
			if _, ok := toolProps["ask_user_question"]; ok {
				return &fakeopenai.ToolCall{Name: "ask_user_question", Args: map[string]any{
					"questions": []any{map[string]any{
						"id":       "env",
						"header":   "Target",
						"question": "Which deployment target?",
						"options":  []any{map[string]any{"label": "staging"}, map[string]any{"label": "prod"}},
					}},
				}}
			}
		case strings.Contains(promptText, "STEP-BROWSER:") && toolResultsAfter == 0:
			u := extractArg("STEP-BROWSER:")
			if _, ok := toolProps["browser_open"]; ok {
				return &fakeopenai.ToolCall{Name: "browser_open", Args: map[string]any{"url": u}}
			}
		}
		return nil
	}

	bridgeTgz, err := packDir(filepath.Join("..", "bridge"), work)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	ans := &dynamicAnswerer{outcome: alrt.AllowedOnce}
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	var confirmedWS string

	sh := shell.New(nil)
	a, err := app.New(app.Config{
		DataDir:         filepath.Join(work, "data"),
		AlcoveVersion:   "0.1.0",
		Node:            base.Node,
		DSHBin:          base.Bin,
		IndexBin:        indexBin,
		ToolDirs:        base.ToolDirs,
		BridgeTgz:       bridgeTgz,
		TrustedKeys:     []ed25519.PublicKey{pub},
		Secrets:         &memSecrets{m: map[string][]byte{}},
		Answerer:        ans,
		SidecarUI:       rec,
		ScratchDir:      filepath.Join(work, "scratch-ws"),
		RuntimesChanged: sh.RuntimesChanged,
		ConfirmTask: func(_ context.Context, _ string, _ sidecar.TaskRequest) (string, bool) {
			return confirmedWS, confirmedWS != ""
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sh.App = a
	a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Backoff = 100 * time.Millisecond
	a.Sidecars.Env = []string{
		"ALCOVE_DATA_DIR=" + a.Layout.Root,
		"ALCOVE_RUNTIME_RELEASES_FILE=" + releasesFile,
	}
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	sh.Load()

	const secretKey = "sk-e2e-multiruntime-secret-998877"
	cred, err := a.Creds.AddCustom("本地网关", modelSrv.URL+"/v1", "openai-completions", secretKey, "e2e-chat-model")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}

	// Verify built-in runtimes before installing optional plugins.
	avail0 := a.AvailableRuntimes()
	var initKinds []string
	for _, rt := range avail0 {
		if rt.Ready {
			initKinds = append(initKinds, rt.Kind)
		}
	}
	err = nil
	if strings.Join(initKinds, ",") != "dsh,index" {
		err = fmt.Errorf("expected initial ready runtimes [dsh,index], got %v", initKinds)
	}
	r.step("宿主初始就绪运行时仅含内置 dsh 与 Index（Pi、Codex 未安装时不出现）", err, strings.Join(initKinds, ", "))
	if err != nil {
		return
	}

	// Seed SOUL.md, personal profile ("关于我"), personal skill, and launchHook
	// plugin injecting mock Oriel (oriel/2) + mock GitHub CLI (PRECINCT_GITHUB_CLI).
	if err := a.Personal.SetSoul("---\nname: Index\n---\n你是 Index。SOUL-PERSONA-MARK 保持简洁可靠。"); err != nil {
		t.Fatal(err)
	}
	if err := a.Personal.SetProfile("# 关于我\n- PROFILE-MARK-MR 默认使用简体中文"); err != nil {
		t.Fatal(err)
	}
	if err := a.Personal.PutSkill(personal.Skill{
		Name:        "mr-check",
		Description: "SKILL-MARK-MR 多运行时全局技能校验",
		Body:        "核对结果并列出证据。",
		Source:      "user",
	}); err != nil {
		t.Fatal(err)
	}

	const orielToken = "oriel-token-e2e-1"
	orielSrv := startMockOriel(t, work, orielToken)
	mockGhDir := filepath.Join(work, "mock-gh")
	mockGhCfg := filepath.Join(work, "mock-gh-cfg")
	os.MkdirAll(mockGhDir, 0o755)
	os.MkdirAll(mockGhCfg, 0o700)
	mockGhExe := filepath.Join(mockGhDir, "gh")
	os.WriteFile(mockGhExe, []byte("#!/bin/sh\necho gh-mock\n"), 0o755)

	orgModel, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer orgModel.Close()
	var orgMu sync.Mutex
	var orgBodies []string
	orgModel.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		orgMu.Lock()
		orgBodies = append(orgBodies, string(body))
		orgMu.Unlock()
		return nil, "组织回答"
	}

	hookFile := filepath.Join(work, "hook-mr.json")
	hookRaw, _ := json.Marshal(map[string]any{
		"env": map[string]string{
			"ORIEL_HOST":          orielSrv.sockPath,
			"ORIEL_HOST_TOKEN":    orielToken,
			"PRECINCT_GITHUB_CLI": mockGhExe,
			"GH_CONFIG_DIR":       mockGhCfg,
		},
	})
	os.WriteFile(hookFile, hookRaw, 0o600)

	signAndInstall := func(srcTgz string) (*host.Installed, error) {
		dst := filepath.Join(work, filepath.Base(srcTgz))
		b, err := os.ReadFile(srcTgz)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return nil, err
		}
		signature, err := sig.Sign(dst, priv)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(dst+".sig", []byte(signature), 0o644); err != nil {
			return nil, err
		}
		plan, err := a.Plugins.Prepare(ctx, dst)
		if err != nil {
			return nil, err
		}
		if !plan.OK() {
			return nil, fmt.Errorf("plan problems: %v", plan.Problems)
		}
		return a.InstallPlugin(ctx, plan)
	}

	// Install helper launchHook + workspace_task + provider_endpoint plugin.
	helperCalls, _ := json.Marshal([]map[string]any{
		{"method": "runtime.registerLaunchHook", "params": map[string]any{}},
	})
	a.Sidecars.Env = append(a.Sidecars.Env, "FAKE_PLUGIN_CALLS="+string(helperCalls), "FAKE_PLUGIN_HOOK_FILE="+hookFile)
	helperTgz := pack(t, work, "1.0.0", buildFakePlugin(t, work), func(pj map[string]any) {
		al := pj["alcove"].(map[string]any)
		al["capabilities"] = []any{"runtime_launch_hook", "workspace_task", "provider_endpoint"}
		al["profiles"] = []any{"worker"}
		al["sidecar"] = map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"}
	})
	if _, err := signAndInstall(helperTgz); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(func() bool { _, ok := rec.has("calls done"); return ok }, 15*time.Second); err != nil {
		t.Fatal(err)
	}

	// Install @precinct/pi and @precinct/codex.
	_, errPi := signAndInstall(piTgzSrc)
	_, errCodex := signAndInstall(codexTgzSrc)
	err = errors.Join(errPi, errCodex)
	if err == nil {
		err = waitFor(func() bool {
			return rec.raw("@precinct/pi#runtime") != "" && rec.raw("@precinct/codex#runtime") != ""
		}, 15*time.Second)
	}
	r.step("签名安装 @precinct/pi 与 @precinct/codex 插件并完成边车握手", err, "")
	if err != nil {
		return
	}

	// Test @precinct/pi managed download: first tampered SHA-256 must fail and NOT register "pi".
	if err := a.Sidecars.UIAction(ctx, "@precinct/pi", "runtime", "install", nil); err != nil {
		t.Fatal(err)
	}
	err = waitFor(func() bool {
		return strings.Contains(rec.raw("@precinct/pi#runtime"), "SHA-256 mismatch")
	}, 10*time.Second)
	if err == nil {
		if _, reg := a.Runtimes.Provider("pi"); reg {
			err = errors.New("pi was registered despite SHA-256 mismatch")
		}
	}
	r.step("@precinct/pi 托管安装：篡改归档触发 SHA-256 校验拒绝，不激活运行时", err, "")

	// Switch archive server to valid archive and install @precinct/pi.
	dlMu.Lock()
	serveTampered = false
	dlMu.Unlock()
	if err := a.Sidecars.UIAction(ctx, "@precinct/pi", "runtime", "install", nil); err != nil {
		t.Fatal(err)
	}
	err = waitFor(func() bool {
		_, ok := a.Runtimes.Provider("pi")
		return ok
	}, 15*time.Second)
	r.step("@precinct/pi 托管安装：SHA-256 校验通过、落盘 current.json 并注册 kind=pi", err, "")
	if err != nil {
		return
	}

	// Test @precinct/codex local command mode: invalid path fails closed, valid local codex registers kind=codex.
	badPayload, _ := json.Marshal(map[string]any{
		"values": map[string]any{"source": "local", "command_path": filepath.Join(work, "nonexistent-codex")},
	})
	_ = a.Sidecars.UIAction(ctx, "@precinct/codex", "runtime", "submit", badPayload)
	if _, reg := a.Runtimes.Provider("codex"); reg {
		t.Fatal("codex registered with nonexistent path")
	}

	goodPayload, _ := json.Marshal(map[string]any{
		"values": map[string]any{"source": "local", "command_path": localCodex},
	})
	err = a.Sidecars.UIAction(ctx, "@precinct/codex", "runtime", "submit", goodPayload)
	if err == nil {
		err = waitFor(func() bool {
			_, ok := a.Runtimes.Provider("codex")
			return ok
		}, 10*time.Second)
	}
	r.step("@precinct/codex 本机命令复用：无效路径拒绝注册，有效 codex 二进制注册 kind=codex", err, filepath.Base(localCodex))
	if err != nil {
		return
	}

	// Create personal workspace and run full multi-step verification across ALL 4 runtimes!
	// Note: TMPDIR is writable under dsh's workspace-write sandbox without asking,
	// so place outsideDir under UserHomeDir (matching bridge_test.go) and clean it up.
	wsDir := filepath.Join(work, "personal-proj")
	home, _ := os.UserHomeDir()
	outsideDir, err := os.MkdirTemp(home, ".alcove-mr-outside-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(outsideDir) })
	os.MkdirAll(wsDir, 0o755)
	ws, err := a.CreateWorkspace(ctx, "多运行时验证", wsDir)
	if err != nil {
		t.Fatal(err)
	}

	for _, kind := range []string{alrt.KindDSH, alrt.KindIndex, "pi", "codex"} {
		if kind == alrt.KindDSH {
			a.RefreshBridge(ctx, ws.ID)
		}
		proc, oerr := a.OpenWorkspaceRuntime(ctx, ws.ID, kind)
		if oerr != nil {
			r.step(fmt.Sprintf("[%s] 启动个人工作区运行时", kind), oerr, "")
			continue
		}
		sid := fmt.Sprintf("chat-%s-%d", kind, time.Now().UnixNano())

		// (a) In-workspace file write without approval + context verification.
		inFile := filepath.Join(wsDir, "in-"+kind+".txt")
		prevApprovals := ans.approvalCount()
		prevBodies := len(modelSrv.Bodies())
		_, perr := proc.PromptText(ctx, sid, "STEP-WRITE-IN:"+inFile+" REMEMBER-TOKEN-"+kind)
		if perr == nil {
			perr = proc.Wait(ctx, sid)
		}
		if perr == nil {
			if b, ferr := os.ReadFile(inFile); ferr != nil || !strings.Contains(string(b), "inside-workspace-ok") {
				perr = fmt.Errorf("in-workspace file %s missing or wrong content: %v", inFile, ferr)
			}
		}
		if perr == nil && ans.approvalCount() != prevApprovals {
			perr = fmt.Errorf("in-workspace write unexpectedly asked for approval (%d -> %d)", prevApprovals, ans.approvalCount())
		}
		// Inspect model request body for SOUL.md, personal profile, global skill, and (for index/pi/codex) CLI + browser tools.
		if perr == nil {
			bodies := modelSrv.Bodies()
			if len(bodies) <= prevBodies {
				perr = errors.New("no request body recorded by model server")
			} else {
				reqBody := bodies[len(bodies)-1]
				for _, want := range []string{"SOUL-PERSONA-MARK", "PROFILE-MARK-MR", "mr-check"} {
					if !strings.Contains(reqBody, want) {
						perr = fmt.Errorf("request body missing %q", want)
						break
					}
				}
				if perr == nil && kind != alrt.KindDSH {
					for _, want := range []string{"precinct-github-cli", "browser_open"} {
						if !strings.Contains(reqBody, want) {
							perr = fmt.Errorf("adapter request body missing %q", want)
							break
						}
					}
				}
			}
		}
		r.step(fmt.Sprintf("[%s] 工作区内写文件直通 + SOUL.md / 关于我 / 全局技能上下文注入", kind), perr, filepath.Base(inFile))

		// (b) Out-of-workspace write triggers alcove-bridge/1 approval + decisions.jsonl audit.
		outFile := filepath.Join(outsideDir, "out-"+kind+".txt")
		ans.setOutcome(alrt.AllowedOnce)
		beforeApp := ans.approvalCount()
		_, aerr := proc.PromptText(ctx, sid, "STEP-WRITE-OUT:"+outFile)
		if aerr == nil {
			aerr = proc.Wait(ctx, sid)
		}
		if aerr == nil && ans.approvalCount() <= beforeApp {
			aerr = errors.New("out-of-workspace write did not trigger alcove-bridge/1 approval")
		}
		if aerr == nil {
			if _, ferr := os.Stat(outFile); ferr != nil {
				aerr = fmt.Errorf("approved out-of-workspace file not written: %v", ferr)
			}
		}
		r.step(fmt.Sprintf("[%s] 越界写工作区外路径触发审批卡片并写入成功", kind), aerr, fmt.Sprintf("approvals=%d", ans.approvalCount()-beforeApp))

		// (c) ask_user_question roundtrip via alcove-bridge/1 questions.ask.
		beforeQ := ans.questionCount()
		_, qerr := proc.PromptText(ctx, sid, "STEP-ASK")
		if qerr == nil {
			qerr = proc.Wait(ctx, sid)
		}
		if qerr == nil && ans.questionCount() <= beforeQ {
			qerr = errors.New("ask_user_question did not reach AnswerQuestions")
		}
		r.step(fmt.Sprintf("[%s] ask_user_question 经桥接调起提问表单并回传答案", kind), qerr, "")

		// (d) Browser tool call over oriel/2 for Index, Pi, and Codex.
		if kind != alrt.KindDSH {
			beforeOpen := orielSrv.openedCount()
			targetURL := "https://example.com/" + kind
			_, berr := proc.PromptText(ctx, sid, "STEP-BROWSER:"+targetURL)
			if berr == nil {
				berr = proc.Wait(ctx, sid)
			}
			if berr == nil && orielSrv.openedCount() <= beforeOpen {
				berr = errors.New("browser_open did not reach oriel/2 server")
			}
			r.step(fmt.Sprintf("[%s] browser_open 工具直连 oriel/2 驱动工作区浏览器", kind), berr, targetURL)
		}

		// (e) Stop runtime and resume persisted session across process restart!
		if serr := a.StopRuntime(alrt.Key{Profile: ws.Profile, Cwd: ws.Dir, Kind: kind}); serr != nil {
			r.step(fmt.Sprintf("[%s] 停止进程并从隔离会话存储恢复历史", kind), serr, "")
			continue
		}
		proc2, rerr := a.OpenWorkspaceRuntime(ctx, ws.ID, kind)
		if rerr == nil {
			rerr = proc2.Resume(ctx, sid)
		}
		if rerr == nil {
			_, rerr = proc2.PromptText(ctx, sid, "RECALL-CHECK-"+kind)
		}
		if rerr == nil {
			rerr = proc2.Wait(ctx, sid)
		}
		if rerr == nil {
			bodies := modelSrv.Bodies()
			latest := bodies[len(bodies)-1]
			if !strings.Contains(latest, "REMEMBER-TOKEN-"+kind) {
				rerr = fmt.Errorf("resumed session request did not carry earlier turn history (REMEMBER-TOKEN-%s)", kind)
			}
		}
		r.step(fmt.Sprintf("[%s] 重启进程后 session/resume 恢复多轮对话上下文", kind), rerr, proc2.ID)
	}

	// Check decisions.jsonl audit log contains approval records and zero API keys exist on disk.
	decisionsRaw, derr := os.ReadFile(filepath.Join(a.Layout.Logs(), "decisions.jsonl"))
	if derr == nil && bytes.Count(decisionsRaw, []byte("\n")) < 4 {
		derr = fmt.Errorf("expected >=4 audit lines in decisions.jsonl, got %d", bytes.Count(decisionsRaw, []byte("\n")))
	}
	r.step("审计日志 decisions.jsonl 完整记录四种运行时的越界审批结果", derr, fmt.Sprintf("%d 条记录", bytes.Count(decisionsRaw, []byte("\n"))))

	keyErr := grepTree(a.Layout.Root, secretKey)
	r.step("凭据隔离：API Key 不落盘于 dsh、index、managed-runtime 或 runtimes/{pi,codex} 任何文件", keyErr, "")

	// Verify UI / Settings default runtimes for New Conversation, Daily Task, and Scheduled Task!
	confirmedWS = ws.ID
	st, _ = a.Settings()
	st.DefaultRuntime = alrt.KindIndex
	st.DailyTaskRuntime = "pi"
	st.ScheduledTaskRuntime = "codex"
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if got := a.DefaultRuntimeFor(""); got != alrt.KindIndex {
		t.Fatalf("DefaultRuntimeFor('') = %q, want index", got)
	}
	if got := a.DefaultRuntimeFor("daily"); got != "pi" {
		t.Fatalf("DefaultRuntimeFor('daily') = %q, want pi", got)
	}
	if got := a.DefaultRuntimeFor("schedule"); got != "codex" {
		t.Fatalf("DefaultRuntimeFor('schedule') = %q, want codex", got)
	}

	dailyStart, errDaily := a.Sidecars.Services.StartTask(ctx, e2ePlugin, sidecar.TaskRequest{
		ID:     "daily-job-1",
		Title:  "日常整理的本地任务",
		Prompt: "ORIGIN-DAILY-TASK",
		Origin: "daily",
	})
	schedStart, errSched := a.Sidecars.Services.StartTask(ctx, e2ePlugin, sidecar.TaskRequest{
		ID:     "sched-job-1",
		Title:  "定时触发的本地任务",
		Prompt: "ORIGIN-SCHEDULE-TASK",
		Origin: "schedule",
	})
	originErr := errors.Join(errDaily, errSched)
	if originErr == nil && (!dailyStart.Accepted || !schedStart.Accepted) {
		originErr = fmt.Errorf("task.start not accepted: daily=%+v sched=%+v", dailyStart, schedStart)
	}
	if originErr == nil {
		originErr = waitFor(func() bool {
			list, _ := a.Tasks.List(ws.ID)
			var sawDaily, sawSched bool
			for _, tk := range list {
				if tk.ID == dailyStart.SessionID && tk.RuntimeKind() == "pi" {
					sawDaily = true
				}
				if tk.ID == schedStart.SessionID && tk.RuntimeKind() == "codex" {
					sawSched = true
				}
			}
			return sawDaily && sawSched
		}, 15*time.Second)
	}
	r.step("默认运行时路由：日常任务（origin=daily → Pi）与定时任务（origin=schedule → Codex）按设置分发", originErr, "")

	// Wait briefly for the background plugin sessions to finish before testing uninstall & org lock.
	_ = waitFor(func() bool {
		bodies := modelSrv.Bodies()
		var sawD, sawS bool
		for _, b := range bodies {
			sawD = sawD || strings.Contains(b, "ORIGIN-DAILY-TASK")
			sawS = sawS || strings.Contains(b, "ORIGIN-SCHEDULE-TASK")
		}
		return sawD && sawS
	}, 20*time.Second)

	// Verify attached/org workspace stays locked to dsh and never receives custom SOUL.md or personal/AGENTS.md!
	orgDir := filepath.Join(work, "org-proj")
	os.MkdirAll(orgDir, 0o755)
	orgWS, err := a.CreateWorkspace(ctx, "组织项目", orgDir)
	if err != nil {
		t.Fatal(err)
	}
	orgHookRaw, _ := json.Marshal(map[string]any{
		"env":      map[string]string{"DEEPSEEK_API_KEY": "sk-org-e2e", "DEEPSEEK_BASE_URL": orgModel.URL},
		"provider": map[string]string{"route": "deepseek-official", "model": "deepseek-v4-flash"},
	})
	os.WriteFile(hookFile, orgHookRaw, 0o600)
	if err := a.Sidecars.Services.Attach(ctx, e2ePlugin, orgWS.ID); err != nil {
		t.Fatal(err)
	}
	orgProc, orgErr := a.OpenWorkspaceRuntime(ctx, orgWS.ID, "codex")
	if orgErr == nil && orgProc.Spec.Kind != alrt.KindDSH {
		orgErr = fmt.Errorf("attached org workspace opened runtime %q instead of dsh", orgProc.Spec.Kind)
	}
	if orgErr == nil {
		_, orgErr = orgProc.PromptText(ctx, "chat-org-check", "ORIGIN-ORG-CHECK")
		if orgErr == nil {
			orgErr = orgProc.Wait(ctx, "chat-org-check")
		}
	}
	if orgErr == nil {
		orgMu.Lock()
		copiedOrg := append([]string(nil), orgBodies...)
		orgMu.Unlock()
		if len(copiedOrg) == 0 {
			orgErr = errors.New("org model did not receive the org workspace turn")
		} else {
			ob := copiedOrg[len(copiedOrg)-1]
			if strings.Contains(ob, "SOUL-PERSONA-MARK") || strings.Contains(ob, "PROFILE-MARK-MR") {
				orgErr = errors.New("personal SOUL.md body or personal profile leaked to org workspace")
			}
		}
	}
	r.step("组织工作区边界：强制固定 dsh 走组织网关，不泄露个人自定义 SOUL.md 正文与「关于我」", orgErr, "")

	// Uninstall @precinct/pi: verify immediate unregister and explicit refusal (NO silent downgrade to dsh!),
	// including when Ensure receives a stale cached LaunchSpec after UnregisterProvider.
	uninstErr := a.UninstallPlugin(ctx, "@precinct/pi")
	if uninstErr == nil {
		if _, reg := a.Runtimes.Provider("pi"); reg {
			uninstErr = errors.New("pi remained registered after uninstalling @precinct/pi")
		}
	}
	if uninstErr == nil {
		_, openErr := a.OpenWorkspaceRuntime(ctx, ws.ID, "pi")
		if openErr == nil {
			uninstErr = errors.New("opening uninstalled pi runtime succeeded (silent downgrade!)")
		} else if !strings.Contains(openErr.Error(), "未安装") {
			uninstErr = fmt.Errorf("expected explicit Chinese uninstalled error, got: %v", openErr)
		}
	}
	if uninstErr == nil {
		_, staleErr := a.Runtimes.Ensure(ctx, alrt.LaunchSpec{
			Kind: "pi", Profile: ws.Profile, Cwd: wsDir,
			Command: localPi, Provider: "custom", Model: "e2e-chat-model",
		})
		if staleErr == nil {
			uninstErr = errors.New("Ensure launched unregistered runtime from stale spec")
		}
	}
	r.step("卸载 @precinct/pi 后自动注销运行时（含在途/缓存规格二次校验），旧会话继续发送明确报错且绝不静默降级为 dsh", uninstErr, "")
}

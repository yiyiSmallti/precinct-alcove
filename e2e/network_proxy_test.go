//go:build e2e

// Network proxy failure modes (recorded before implementation):
//   - manual HTTP proxy is not persisted, validated or passed to real Index;
//   - web_fetch resolves pages.invalid locally instead of sending an absolute GET;
//   - HTML reaches the model without Markdown conversion;
//   - off retains inherited HTTP(S)/ALL/NO_PROXY (including lowercase variants);
//   - changing proxy settings reuses an idle process with the old environment;
//   - native execution is injected with or stripped of the user's proxy variables;
//   - system parsing loses protocol-specific ports or exceptions, PAC silently
//     falls through to inherited env, or reading macOS settings mutates the OS;
//   - managed plugin runtimes miss the common launch policy;
//   - proxy userinfo leaks through validation errors, stderr or diagnostic ZIPs.
//
// Writes e2e/report/network-proxy.md; only local fake endpoints and dummy keys.
package e2e

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

func TestNetworkProxy(t *testing.T) {
	node, index, modules := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_INDEX_BIN"), os.Getenv("ALCOVE_RUNTIME_MODULES")
	if node == "" || index == "" || modules == "" {
		t.Skip("set ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES")
	}
	if runtime.GOOS == "windows" {
		t.Skip("standaloneNode recorder uses a POSIX shell")
	}
	index, _ = filepath.Abs(index)
	modules, _ = filepath.Abs(modules)
	r := &report{t: t, title: "Alcove 网络代理：设置 → 启动环境 → real Index web_fetch", file: "network-proxy.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s\n\n复现：临时 npm prefix 安装 @earendil-works/pi-ai@1.8.0、turndown、@joplin/turndown-plugin-gfm、ipaddr.js；设置 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN（绝对路径）、ALCOVE_RUNTIME_MODULES，运行 `go test -tags e2e ./e2e -run '^TestNetworkProxy$' -count=1 -v`。仅 pages.invalid 的 DNS 由 Node preload 固定为 198.18.0.1，以复现 TUN fake-IP；没有修改系统 DNS 或代理。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	check := func(name string, ok bool, detail string) {
		t.Helper()
		var err error
		if !ok {
			err = fmt.Errorf("assertion failed")
		}
		r.step(name, err, detail)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			r.step("unexpected error", err, "")
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	work := shortTemp(t)
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "http://inherited.invalid:9191")
	}
	// Only the DNS answer is synthetic. Index's real address classifier, HTTP
	// proxy transport, tool protocol and HTML conversion all remain in use.
	dns := filepath.Join(work, "fake-dns.mjs")
	must(os.WriteFile(dns, []byte("import dns from 'node:dns/promises'; const original = dns.lookup; dns.lookup = (host, opts) => host === 'pages.invalid' ? Promise.resolve([{address:'198.18.0.1', family:4}]) : original(host,opts);\n"), 0600))
	t.Setenv("NODE_OPTIONS", "--import="+dns)
	var mu sync.Mutex
	var gets []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		gets = append(gets, req.Method+" "+req.RequestURI)
		mu.Unlock()
		if req.RequestURI != "http://pages.invalid/doc" {
			http.Error(w, "unexpected target", 502)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<h1>Proxy document</h1><p>A <strong>real page</strong> through the proxy.</p>")
	}))
	defer proxy.Close()
	model, err := fakeopenai.Start()
	must(err)
	defer model.Close()
	model.Tool = func(_ []string, results int) *fakeopenai.ToolCall {
		if results == 0 {
			return &fakeopenai.ToolCall{Name: "web_fetch", Args: map[string]any{"url": "http://pages.invalid/doc"}}
		}
		return nil
	}
	recorder, _ := standaloneNode(t, work, node)
	// The recorder captures the actual child environment, not just LaunchSpec.
	envFile := filepath.Join(work, "proxy-env")
	wrapper, err := os.ReadFile(recorder)
	must(err)
	wrapper = bytes.Replace(wrapper, []byte("exec "), []byte(fmt.Sprintf("env | /usr/bin/grep -iE '^(http_proxy|https_proxy|all_proxy|no_proxy)=' > %q\nexec ", envFile)), 1)
	must(os.WriteFile(recorder, wrapper, 0700))
	system := netproxy.System{}
	a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), Node: recorder, IndexBin: index, RuntimeModules: modules, Secrets: &memSecrets{m: map[string][]byte{}}, ReadSystemProxy: func(context.Context) (netproxy.System, error) { return system, nil }})
	must(err)
	defer a.Close()
	must(a.Start(ctx))
	// Exercise the real settings page before installing a model credential.
	sh := shell.New(a)
	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 1100)
	pump := func(cond func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(15 * time.Millisecond) {
			tt.Frame()
			if cond() {
				return
			}
		}
		t.Fatal("settings UI timeout")
	}
	pump(func() bool { return tt.HasText("通用") })
	must(tt.Click("通用"))
	tt.Frame()
	must(tt.Click("手动"))
	tt.Frame()
	must(tt.Click("代理地址"))
	tt.Type(proxy.URL)
	tt.Frame()
	must(tt.Click("保存网络代理"))
	tt.Frame()
	pump(func() bool {
		s, _ := a.Settings()
		return s.NetworkProxy.Mode == "manual" && s.NetworkProxy.URL == proxy.URL
	})
	st, err := a.Settings()
	must(err)
	check("settings UI persists manual URL and default bypass", st.NetworkProxy.NoProxy != nil && *st.NetworkProxy.NoProxy == netproxy.DefaultNoProxy, "通用 → 网络代理 → 手动 → 保存；localhost,127.0.0.1,::1")

	invalidCount := 0
	for _, bad := range []string{"socks5://user:pass@localhost:1080", "https://localhost:7897", "http://localhost", "http://localhost:70000", "http://:123", "http://localhost:7897/path", "http://user:%zz@localhost:7897", "http://::1:7897"} {
		invalid := st
		invalid.NetworkProxy.URL = bad
		err := a.SaveSettings(invalid)
		if err != nil && !strings.Contains(err.Error(), bad) {
			invalidCount++
		}
	}
	check("reject invalid manual URLs without echoing credentials", invalidCount == 8, "8 cases: schemes, missing host/port, range, path, userinfo escape, unbracketed IPv6")

	cred, err := a.Creds.AddCustom("proxy fake", model.URL+"/v1", "openai-completions", "proxy-test-key", "e2e-chat-model")
	must(err)
	// Current Index enables web_fetch alongside the configured search tools.
	// The dummy search key stays in the local secret store; no search is called.
	must(a.Creds.SetSearchKey("exa", "proxy-test-search-key"))
	st.WebSearch = app.WebSearch{Kind: "exa", BaseURL: model.URL}
	st.DefaultCredential = cred.ID
	must(a.SaveSettings(st))
	dir := filepath.Join(work, "workspace")
	must(os.MkdirAll(dir, 0700))
	ws, err := a.CreateWorkspace(ctx, "Proxy", dir)
	must(err)
	launch := func(id, kind string) *alrt.Process {
		t.Helper()
		task := tasks.Task{ID: id, Title: id, Runtime: kind}
		must(a.Tasks.Put(ws.ID, task))
		p, err := a.OpenTaskRuntime(ctx, ws.ID, &task)
		must(err)
		return p
	}
	turn := func(p *alrt.Process, id string) {
		t.Helper()
		_, err := p.PromptText(ctx, id, "Fetch the proxy document")
		must(err)
		must(p.Wait(ctx, id))
	}
	p := launch("chat-proxy-manual", "index")
	turn(p, "chat-proxy-manual")
	mu.Lock()
	received := strings.Join(gets, "\n")
	mu.Unlock()
	check("real Index sends absolute HTTP proxy GET", received == "GET http://pages.invalid/doc", received)
	toolText := proxyToolResults(model.Bodies())
	if !strings.Contains(toolText, "Proxy document") {
		t.Logf("fake model requests=%d, tool results=%s, stderr=%s", len(model.Bodies()), toolText, p.Stderr(10))
	}
	check("model receives Markdown page", strings.Contains(toolText, `"kind":"markdown"`) && strings.Contains(toolText, "# Proxy document") && strings.Contains(toolText, "**real page**"), "tool result body.kind=markdown; heading and bold retained")
	readEnv := func() string { b, err := os.ReadFile(envFile); must(err); return string(b) }
	check("manual launch replaces inherited proxies", proxyEnvMatches(readEnv(), netproxy.Values{HTTP: proxy.URL, HTTPS: proxy.URL, NoProxy: netproxy.DefaultNoProxy}), "HTTP_PROXY/HTTPS_PROXY/NO_PROXY and lowercase twins; ALL_PROXY absent")
	st.NetworkProxy.Mode = "off"
	must(a.SaveSettings(st))
	off := launch("chat-proxy-off", "index")
	check("changed settings restart idle Index", off.ID != p.ID, "new process ID after manual → off")
	check("off removes every inherited proxy variable", strings.TrimSpace(readEnv()) == "", "actual child environment contains zero proxy variables")
	turn(off, "chat-proxy-off")
	// pages.invalid resolves to a fake IP behind a TUN-mode proxy (refused as non-public) and not at all elsewhere,
	// e.g. on CI runners (ENOTFOUND); either way the fetch is local and fails.
	offText := proxyToolResults(model.Bodies())
	check("off fetch resolves locally and fails", strings.Contains(offText, "web_fetch only reaches public internet addresses (pages.invalid)") || strings.Contains(offText, "ENOTFOUND pages.invalid"), "pages.invalid is refused as non-public (fake IP) or does not resolve")
	mu.Lock()
	count := len(gets)
	mu.Unlock()
	check("off never contacts proxy", count == 1, "one GET across manual and off tasks")
	// Protocol-specific system settings override even poisoned inherited values.
	system = netproxy.ParseMacOS(fmt.Sprintf("<dictionary> {\n HTTPEnable : 1\n HTTPProxy : 127.0.0.1\n HTTPPort : %s\n HTTPSEnable : 1\n HTTPSProxy : secure.invalid\n HTTPSPort : 8123\n ExceptionsList : <array> {\n 0 : localhost\n 1 : *.example.test\n }\n __SCOPED__ : <dictionary> {\n en0 : <dictionary> {\n HTTPPort : 9999\n }\n }\n}\n", strings.TrimPrefix(proxy.URL, "http://127.0.0.1:")))
	st.NetworkProxy = netproxy.Settings{}
	must(a.SaveSettings(st))
	launch("chat-proxy-system", "index")
	check("injected scutil output reaches runtime", proxyEnvMatches(readEnv(), netproxy.Values{HTTP: proxy.URL, HTTPS: "http://secure.invalid:8123", NoProxy: "localhost,*.example.test"}), "top-level HTTP/HTTPS ports and exceptions retained; scoped dictionary ignored")
	win := netproxy.ParseWinINET(true, "http=host.invalid:8080;https=secure.invalid:8443;socks=ignored:1080", "localhost;*.example.test", false)
	check("WinINET per-protocol parsing", win.HTTP == "http://host.invalid:8080" && win.HTTPS == "http://secure.invalid:8443" && win.NoProxy == "localhost,*.example.test", "ProxyServer and ProxyOverride fixture; registry is read only on Windows")
	win = netproxy.ParseWinINET(true, "host.invalid:8080", "", false)
	check("WinINET single server parsing", win.HTTP == win.HTTPS && win.HTTP == "http://host.invalid:8080", "one server applies to both protocols")
	system = netproxy.ParseMacOS("<dictionary> {\n ProxyAutoConfigEnable : 1\n}\n")
	launch("chat-proxy-pac", "index")
	launch("chat-proxy-pac-again", "index")
	logs, err := os.ReadFile(filepath.Join(a.Layout.Logs(), "plugins.log"))
	must(err)
	check("PAC-only clears inherited proxies and logs once", readEnv() == "" && strings.Count(string(logs), "仅配置了 PAC") == 1, "two launch attempts; no fallback to inherited proxy")
	system = netproxy.System{}
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", "http://secure.invalid:8443")
	t.Setenv("NO_PROXY", netproxy.DefaultNoProxy)
	launch("chat-proxy-fallback", "index")
	check("no system proxy falls back to uppercase environment", proxyEnvMatches(readEnv(), netproxy.Values{HTTP: proxy.URL, HTTPS: "http://secure.invalid:8443", NoProxy: netproxy.DefaultNoProxy}), "uppercase beats lowercase; protocol variable beats ALL_PROXY")
	if runtime.GOOS == "darwin" {
		_, err := netproxy.ReadSystem(ctx)
		r.step("real macOS read only scutil smoke", err, "no system setting changed")
	}
	fake := filepath.Join(work, "fakeruntime")
	build := exec.Command("go", "build", "-o", fake, "./fakeruntime")
	out, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("build fake runtime: %v: %s", err, out)
	}
	// These providers use the same registrations as multiruntime/executor E2Es.
	for _, kind := range []string{"pi", "codex", "native"} {
		mode := "managed"
		if kind == "native" {
			mode = "native"
		}
		dump := filepath.Join(work, kind+"-env")
		must(a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: kind, Title: kind, Plugin: "@precinct/e2e", Command: fake, Mode: mode, Env: []string{"FAKE_RUNTIME_ENV_DUMP=" + dump}}))
		st.NetworkProxy = netproxy.Settings{Mode: "manual", URL: proxy.URL}
		must(a.SaveSettings(st))
		proc := launch("chat-proxy-"+kind, kind)
		raw, err := os.ReadFile(dump)
		must(err)
		if mode == "native" {
			var injected bool
			for _, kv := range proc.Spec.Env {
				k, _, _ := strings.Cut(kv, "=")
				injected = injected || netproxy.IsVariable(k)
			}
			check("native gets no Alcove proxy policy", !injected && !proc.Spec.ClearProxyEnv && strings.Contains(string(raw), "https_proxy=http://inherited.invalid:9191"), "manual setting bypassed; user's inherited lowercase environment intact")
			st.NetworkProxy.Mode = "off"
			must(a.SaveSettings(st))
			a.Runtimes.Stop(alrt.Key{Profile: ws.Profile, Cwd: dir, Kind: kind})
			launch("chat-proxy-native-off", kind)
			raw, err = os.ReadFile(dump)
			must(err)
			check("native remains untouched in off mode", strings.Contains(string(raw), "HTTP_PROXY="+proxy.URL), "off does not strip native inherited proxy")
		} else {
			check(kind+" receives common managed policy", proxyEnvMatches(string(raw), netproxy.Values{HTTP: proxy.URL, HTTPS: proxy.URL, NoProxy: netproxy.DefaultNoProxy}), "registered managed provider launched through launchWith")
		}
	}
	// Userinfo must be absent from the actual exported ZIP, not just a display helper.
	authenticated, err := url.Parse(proxy.URL)
	must(err)
	// Saved as a user types it (url.String would turn ' into %27): & is stored
	// JSON-escaped (\u0026), while ', = and ; stay literal. Every form must go.
	password := "proxy&test=p'ass;" + "word"
	typed := "http://proxy-test-user:" + password + "@" + authenticated.Host
	_, err = url.Parse(typed)
	must(err)
	st.NetworkProxy = netproxy.Settings{Mode: "manual", URL: typed}
	must(a.SaveSettings(st))
	var bundle bytes.Buffer
	_, err = a.ExportDiagnostics(ctx, &bundle)
	must(err)
	zr, err := zip.NewReader(bytes.NewReader(bundle.Bytes()), int64(bundle.Len()))
	must(err)
	var contents strings.Builder
	for _, f := range zr.File {
		rc, err := f.Open()
		must(err)
		b, err := io.ReadAll(rc)
		must(err)
		rc.Close()
		contents.Write(b)
	}
	check("diagnostic ZIP redacts proxy username and password", !strings.Contains(contents.String(), "proxy-test-user") && !strings.Contains(contents.String(), password) && !strings.Contains(contents.String(), "test=p'ass;word"), "settings.json exported with userinfo removed")

	must(a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "proxy-redaction", Title: "redaction", Plugin: "@precinct/e2e", Command: "/bin/sh", Args: []string{"-c", `printf '%s\n' "$1" >&2; exec "$2"`, "proxy-stderr", typed, fake}}))
	redactedProcess := launch("chat-proxy-redaction", "proxy-redaction")
	check("runtime stderr redacts proxy userinfo", strings.Contains(redactedProcess.Stderr(10), "[redacted]@") && !strings.Contains(redactedProcess.Stderr(10), password) && !strings.Contains(redactedProcess.Stderr(10), "proxy-test-user"), "real child emits credential-bearing URL; displayed stderr contains neither component")
	check("log redaction removes both userinfo components", netproxy.Redact("proxy "+st.NetworkProxy.URL) == "proxy "+strings.Replace(proxy.URL, "http://", "http://[redacted]@", 1), "shared stderr/plugin log redactor")
}

func proxyToolResults(bodies []string) string {
	var out []string
	for _, b := range bodies {
		var req struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal([]byte(b), &req) != nil {
			continue
		}
		for _, m := range req.Messages {
			if m.Role == "tool" {
				var text string
				if json.Unmarshal(m.Content, &text) == nil {
					out = append(out, text)
				} else {
					out = append(out, string(m.Content))
				}
			}
		}
	}
	return strings.Join(out, "\n")
}
func proxyEnvMatches(raw string, want netproxy.Values) bool {
	got := map[string]string{}
	for _, kv := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(kv, "=")
		if ok && netproxy.IsVariable(k) {
			got[k] = v
		}
	}
	expected := want.Env()
	if len(got) != len(expected) {
		return false
	}
	for _, kv := range expected {
		k, v, _ := strings.Cut(kv, "=")
		if got[k] != v {
			return false
		}
	}
	return true
}

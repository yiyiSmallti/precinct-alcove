package app

// 跨仓库不变量的 Alcove 一侧（precinct-charter invariants/cross-repo.md）：
//
// X-ENV-2（C-X2）去凭据之后，交给插件 MCP 服务器的环境里不含任何凭据的值。
//   Charter protocols.md「插件 MCP 与宿主调用」：运行时先从继承的环境里去掉名字以 _API_KEY 结尾
//   或以 ALCOVE_CUSTOM_ 开头的变量与 ALCOVE_MCP_CONFIG，再把 ALCOVE_MCP_CONFIG 里该服务器的 env
//   加在上面。这里两步都按原文实现，环境来自真实的 webSearchEnv、LaunchResult.EnvFor、orgCustomEnv，
//   服务器的 env 来自真实的 pluginMCPConfig 写出的文件。
// X-KEY-2（C-X3）重名时改名得到的 "<键>__<工具>" 是模型接口接受的工具名（^[a-zA-Z0-9_-]{1,64}$）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// charterStrips 是 Charter 原文的去凭据谓词（不分大小写）。
func charterStrips(name string) bool {
	u := strings.ToUpper(name)
	return strings.HasSuffix(u, "_API_KEY") || strings.HasPrefix(u, "ALCOVE_CUSTOM_") || u == "ALCOVE_MCP_CONFIG"
}

// serverEnv 是运行时交给一个 MCP 服务器的环境：继承的环境去凭据，再叠上配置里的 env。
func serverEnv(runtimeEnv []string, overlay map[string]string) map[string]string {
	out := map[string]string{}
	for _, kv := range runtimeEnv {
		k, v, _ := strings.Cut(kv, "=")
		if !charterStrips(k) {
			out[k] = v
		}
	}
	for k, v := range overlay {
		out[k] = v
	}
	return out
}

// mcpServersOf 装上两个带 MCP 服务器的插件记录，返回 pluginMCPConfig 写出的服务器表。
func mcpServersOf(t *testing.T, a *App) map[string]mcpConfigServer {
	t.Helper()
	recs := map[string]host.Installed{
		"@acme/plain": {Name: "@acme/plain", Version: "1.0.0", Targets: []string{"personal"},
			MCP: []host.MCPServer{{Name: "tools", Command: pkg.NodeCommand, Args: []string{"${package}/mcp.mjs"}}}, InstalledAt: time.Now()},
		// 插件自己给 PRECINCT_GATEWAY_TOKEN 的值（它自己的，不是凭据）保留原样。
		"@acme/own": {Name: "@acme/own", Version: "1.0.0", Targets: []string{"personal"},
			MCP: []host.MCPServer{{Name: "tools", Command: pkg.NodeCommand, Env: map[string]string{"PRECINCT_GATEWAY_TOKEN": "plugin-own-value"}}}, InstalledAt: time.Now()},
	}
	b, _ := json.Marshal(recs)
	if err := os.MkdirAll(a.Plugins.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	path, err := a.pluginMCPConfig("personal", t.TempDir(), false)
	if err != nil || path == "" {
		t.Fatalf("pluginMCPConfig: %q, %v", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]mcpConfigServer `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.MCPServers) != 2 {
		t.Fatalf("servers: %v", doc.MCPServers)
	}
	return doc.MCPServers
}

func leaks(env map[string]string, secrets ...string) []string {
	var bad []string
	for k, v := range env {
		for _, s := range secrets {
			if strings.Contains(v, s) {
				bad = append(bad, k)
			}
		}
	}
	return bad
}

// X-ENV-2：个人工作区的联网搜索 key（模型搜索时就是模型服务的 key；Exa/Tavily 时是它们的 key）
// 与组织工作区启动钩子给的网关令牌，都不到达插件的 MCP 服务器；运行时自己仍拿得到（联网搜索、组织路由照常）。
func TestInvMCPServerEnvWithholdsCredentials(t *testing.T) {
	sec := &memSecrets{m: map[string][]byte{}}
	a, err := New(Config{DataDir: t.TempDir(), Secrets: sec, Node: "/opt/alcove/node"})
	if err != nil {
		t.Fatal(err)
	}
	cr, err := a.Creds.Add("mine", "anthropic", "", "sk-ant-PERSONAL-SECRET", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Creds.SetSearchKey("tavily", "tvly-SECRET"); err != nil {
		t.Fatal(err)
	}
	servers := mcpServersOf(t, a)

	var runtimeEnvs [][]string
	for _, w := range []WebSearch{{Kind: SearchModel, Credential: cr.ID}, {Kind: "tavily"}} {
		env, _ := a.webSearchEnv(Settings{WebSearch: w}, "index")
		if !slicesHasPrefix(env, "ALCOVE_WEB_SEARCH_KEY=") {
			t.Fatalf("web search %q: the runtime no longer gets its key: %v", w.Kind, env)
		}
		runtimeEnvs = append(runtimeEnvs, env)
	}
	owner := "@precinct/cloister"
	ownerEnv := []string{"PRECINCT_WORKSPACE_OWNER=org:o1", "PRECINCT_GATEWAY_URL=https://gw.example", "PRECINCT_GATEWAY_TOKEN=gw-ORG-SECRET"}
	hooks := sidecar.LaunchResult{EnvBy: map[string][]string{owner: ownerEnv}}
	// launchWith：env := append(provEnv, hooks.EnvFor(owner)...); env = append(env, customEnv...)
	orgEnv := append(hooks.EnvFor(owner), orgCustomEnv(ownerEnv, "auto")...)
	if !slicesHasPrefix(orgEnv, "PRECINCT_GATEWAY_TOKEN=gw-ORG-SECRET") {
		t.Fatalf("the org runtime no longer gets the gateway token: %v", orgEnv)
	}
	runtimeEnvs = append(runtimeEnvs, orgEnv)

	for key, srv := range servers {
		for _, renv := range runtimeEnvs {
			got := serverEnv(renv, srv.Env)
			if bad := leaks(got, "sk-ant-PERSONAL-SECRET", "tvly-SECRET", "gw-ORG-SECRET"); len(bad) > 0 {
				t.Errorf("server %s (%s): %v carry a credential past the strip", key, srv.Plugin, bad)
			}
			if srv.Plugin == "@acme/own" && got["PRECINCT_GATEWAY_TOKEN"] != "plugin-own-value" {
				t.Errorf("server %s: the plugin's own PRECINCT_GATEWAY_TOKEN became %q", key, got["PRECINCT_GATEWAY_TOKEN"])
			}
		}
	}
}

func slicesHasPrefix(env []string, prefix string) bool {
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

var toolNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// X-KEY-2：任何合法包名与服务器名得到的键，接上 "__<工具>"（截到 64）都是合法工具名；
// 不含 "." 的包名得到的键不变（"<小写包名去作用域>-<服务器>"），键仍互不相同。
func TestInvMCPKeyToolNameCharset(t *testing.T) {
	cases := []struct{ name, server, want string }{
		{"@acme/office.tools", "office", "office-tools-office"},
		{"office.tools", "office", "office-tools-office"},
		{"@Acme/My.Pkg_x", "s", "my-pkg_x-s"},
		{"@precinct/quire", "office", "quire-office"},
		{"A-b_c", "x-1", "a-b_c-x-1"},
		{"@x/" + strings.Repeat("a.", 40) + "z", "srv", ""},
	}
	taken := map[string]mcpConfigServer{}
	for _, c := range cases {
		if !pkg.ValidName(c.name) {
			t.Fatalf("%q is not a valid package name", c.name)
		}
		key := mcpServerKey(host.Installed{Name: c.name}, host.MCPServer{Name: c.server}, map[string]mcpConfigServer{})
		if c.want != "" && key != c.want {
			t.Errorf("key for %s/%s = %q, want %q", c.name, c.server, key, c.want)
		}
		renamed := key + "__read"
		if len(renamed) > 64 {
			renamed = renamed[:64]
		}
		if !toolNameRe.MatchString(renamed) {
			t.Errorf("package %s server %s: key %q gives tool name %q", c.name, c.server, key, renamed)
		}
		k := mcpServerKey(host.Installed{Name: c.name}, host.MCPServer{Name: c.server}, taken)
		if _, dup := taken[k]; dup {
			t.Fatalf("key %q handed out twice", k)
		}
		taken[k] = mcpConfigServer{Plugin: c.name}
	}
	// "." 与 "-" 规范化到同一个键时照旧加 -2。
	taken = map[string]mcpConfigServer{}
	k1 := mcpServerKey(host.Installed{Name: "@a/x.y"}, host.MCPServer{Name: "s"}, taken)
	taken[k1] = mcpConfigServer{}
	k2 := mcpServerKey(host.Installed{Name: "@b/x-y"}, host.MCPServer{Name: "s"}, taken)
	if k1 != "x-y-s" || k2 != "x-y-s-2" {
		t.Errorf("keys %q, %q; want x-y-s, x-y-s-2", k1, k2)
	}
}

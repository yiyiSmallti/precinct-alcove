//go:build e2e

// The six managed CLI plugins of precinct-cli, through a locally signed
// Dovetail market (precinct-cli's e2e/sign-market.sh, ALCOVE_CLI_E2E_SITE),
// on a real Alcove core with Index. Writes e2e/report/managed-cli.md.
//
// Ways this can fail, each checked below:
//   - the site's packages are for another Alcove (their alcove.host);
//   - the market does not list a plugin, or installs it outside the
//     workspace's personal profile;
//   - a plugin's settings page cannot install its vendor CLI, or does not
//     show the installed version and the account status;
//   - the managed glab cannot sign in to a self-managed host and query it;
//   - reinstalling the pinned version swaps the active binary from under a
//     workspace still running the old one;
//   - Index is not offered the plugins' skills, or a bash command cannot
//     run a CLI through the variable its skill names (the launch hook's);
//   - the launch hook still injects a CLI once the workspace belongs to an
//     organization;
//   - a changed or interrupted download replaces the verified binary;
//   - removing the CLI leaves its pointer, or the package cannot be
//     uninstalled.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

var managedCLI = []string{"github", "gitlab", "feishu", "wecom", "tmeet", "dingtalk"}

type cliPointer struct {
	Version    string
	Executable string
}

func managedPath(data, provider string) (cliPointer, string, error) {
	root := filepath.Join(data, "managed-cli", provider)
	b, err := os.ReadFile(filepath.Join(root, "current.json"))
	var p cliPointer
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err == nil {
		err = func() error {
			if p.Version == "" || !filepath.IsLocal(p.Executable) {
				return fmt.Errorf("invalid pointer for %s", provider)
			}
			_, statErr := os.Stat(filepath.Join(root, p.Executable))
			return statErr
		}()
	}
	return p, filepath.Join(root, p.Executable), err
}

// installedFor reports whether plugin is installed, complete, for
// workspaces of w's kind (personal, or its organization's), as the runtimes
// of w get it.
func installedFor(a *app.App, w *workspace.Workspace, plugin string) error {
	recs, err := a.Plugins.List()
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if rec.Name == plugin && !rec.Incomplete && slices.Contains(rec.Targets, w.OwnerName()) {
			return nil
		}
	}
	return fmt.Errorf("%s is not installed for %s workspaces", plugin, w.OwnerName())
}

// cliVar is the variable the launch hook sets to a provider's managed
// executable, the one its skill runs it by.
func cliVar(provider string) string { return "PRECINCT_" + strings.ToUpper(provider) + "_CLI" }

// TestManagedCLIIntegrations exercises the signed Dovetail market, Alcove's
// settings RPC, the published vendor executables and a real Index shell
// turn. The external model and account credentials are isolated from this
// test.
func TestManagedCLIIntegrations(t *testing.T) {
	site := os.Getenv("ALCOVE_CLI_E2E_SITE")
	if site == "" {
		t.Skip("set ALCOVE_CLI_E2E_SITE to the local signed CLI market")
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("managed CLI packages support macOS and Windows")
	}
	work := shortTemp(t)
	ctx := context.Background()
	r := &report{t: t, title: "Alcove CLI 插件端到端验收（Index）", file: "managed-cli.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	public, err := os.ReadFile(filepath.Join(site, "test.pub"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := sig.ParsePublicKey(strings.TrimSpace(string(public)))
	if err != nil {
		t.Fatal(err)
	}
	market, err := filepath.Glob(filepath.Join(site, "market", "*.tgz"))
	if err != nil || len(market) != 1 {
		t.Fatalf("expected one signed market plugin, found %v, %v", market, err)
	}
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()

	data := filepath.Join(work, "data")
	ui := &pages{m: map[string]string{}}
	confirm := &confirmer{}
	fixtureKey, fixturePrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	cliRepo, err := filepath.Abs(filepath.Join("..", "..", "precinct-cli"))
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("ALCOVE_CLI_E2E_SOURCE"); dir != "" {
		cliRepo, err = filepath.Abs(dir)
		if err != nil {
			t.Fatal(err)
		}
	}
	variants := cliFixturePackages(t, cliRepo, work, fixturePrivate)
	a := testApp(t, work, app.Config{
		DataDir:     data,
		TrustedKeys: []ed25519.PublicKey{key, fixtureKey}, Secrets: &memSecrets{m: map[string][]byte{}},
		Answerer: &scriptedAnswerer{outcome: "allowed-once"}, SidecarUI: ui,
		ConfirmInstall: confirm.confirm, Preinstall: market,
	})
	defer a.Close()
	isolated := filepath.Join(work, "vendor-config")
	if err := os.MkdirAll(isolated, 0o700); err != nil {
		t.Fatal(err)
	}
	// Keep account status checks and the model's commands away from existing
	// CLI config; Index's own state is under the isolated data directory.
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "GH_CONFIG_DIR", "GLAB_CONFIG_DIR", "TMEET_CLI_CONFIG_DIR", "TMEET_CLI_DATA_DIR", "DWS_HOME", "WECOM_CLI_HOME"} {
		t.Setenv(name, isolated)
	}
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITLAB_TOKEN", "GLAB_TOKEN", "CI_JOB_TOKEN"} {
		t.Setenv(name, "")
	}
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+data)
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Creds.Add("测试模型", "deepseek-official", model.URL, "sk-e2e-managed-cli", ""); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(ctx, "CLI 验收", dir)
	if err != nil {
		t.Fatal(err)
	}

	action := func(plugin, page, act string, values map[string]any) error {
		payload, _ := json.Marshal(map[string]any{"values": values})
		call, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		return a.Sidecars.UIAction(call, plugin, page, act, payload)
	}
	// The packages must take this Alcove (alcove.host): a site built for
	// another fails here, not as installs that never come.
	listed := newestListed(t, site, alcoveVersion)
	var missing []string
	for _, provider := range managedCLI {
		if listed["@precinct/"+provider+"-cli"] == "" {
			missing = append(missing, provider)
		}
	}
	if len(missing) > 0 {
		err = fmt.Errorf("no version of %v in %s takes Alcove %s (alcove.host)", missing, site, alcoveVersion)
	}
	r.step("本地签名目录里六个 CLI 包都适用于这一版 Alcove（alcove.host）", err, "")
	if err != nil {
		return
	}
	if err := waitFor(func() bool { return ui.get(marketPlugin+"#market") != "" }, time.Minute); err != nil {
		t.Fatal(err)
	}
	err = action(marketPlugin, "market", "submit", map[string]any{"index": site})
	r.step("打开 Dovetail 本地签名目录", err, "")
	if err != nil {
		return
	}
	for _, provider := range managedCLI {
		plugin := "@precinct/" + provider + "-cli"
		if err := waitFor(func() bool { return strings.Contains(ui.get(marketPlugin+"#market"), plugin) }, 30*time.Second); err != nil {
			t.Fatalf("market did not list %s: %v", plugin, err)
		}
		err = action(marketPlugin, "market", "install:"+plugin, nil)
		if err == nil {
			err = waitFor(func() bool { return ui.get(plugin+"#cli") != "" }, time.Minute)
		}
		if err == nil {
			err = installedFor(a, w, plugin)
		}
		if err == nil {
			err = action(plugin, "cli", "install", nil)
		}
		if err == nil {
			err = waitFor(func() bool { _, _, e := managedPath(data, provider); return e == nil }, 120*time.Second)
		}
		p, _, _ := managedPath(data, provider)
		if err == nil {
			err = waitFor(func() bool { return strings.Contains(ui.get(plugin+"#cli"), p.Version) }, 30*time.Second)
		}
		if err == nil {
			err = action(plugin, "cli", "status", nil)
		}
		if err == nil {
			err = waitFor(func() bool {
				page := ui.get(plugin + "#cli")
				return strings.Contains(page, "未授权") || strings.Contains(page, "Auth: Not signed in")
			}, 25*time.Second)
		}
		if err != nil {
			t.Logf("%s settings: %s", plugin, ui.get(plugin+"#cli"))
		}
		r.step(provider+" 从市场安装 → 安装官方 CLI → 检查授权状态", err, p.Version)
		if err != nil {
			return
		}
	}

	readCtx, cancelRead := context.WithTimeout(ctx, 30*time.Second)
	err = gitlabRead(readCtx, data, dir, func() error {
		const plugin = "@precinct/gitlab-cli"
		if err := action(plugin, "cli", "status", nil); err != nil {
			return err
		}
		return waitFor(func() bool { return strings.Contains(ui.get(plugin+"#cli"), "已授权") }, 20*time.Second)
	})
	cancelRead()
	r.step("托管 glab 登录本地自建实例替身并查询项目", err, "")
	if err != nil {
		return
	}

	const github = "@precinct/github-cli"
	previous, oldBinary, err := managedPath(data, "github")
	if err != nil {
		t.Fatal(err)
	}
	err = action(github, "cli", "update", nil)
	if err == nil {
		err = waitFor(func() bool {
			current, _, readErr := managedPath(data, "github")
			return readErr == nil && current.Version == previous.Version && current.Executable != previous.Executable
		}, 90*time.Second)
	}
	if err == nil {
		_, err = os.Stat(oldBinary)
	}
	r.step("重新安装当前固定版本后切换二进制，已有工作区可继续使用旧路径", err, "")
	if err != nil {
		return
	}

	p, err := a.OpenWorkspace(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []string
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		mu.Lock()
		requests = append(requests, string(body))
		count := len(requests)
		mu.Unlock()
		if count > 1 {
			return nil, "完成"
		}
		// As the skills say: by the variable the launch hook set, never a
		// path. Index's bash is PowerShell on Windows.
		calls := make([]string, 0, len(managedCLI))
		for _, name := range managedCLI {
			proof := "precinct-verified-cli:" + name
			command := `"$` + cliVar(name) + `" --version && printf '%s\n' '` + proof + `'`
			if runtime.GOOS == "windows" {
				command = `& "$env:` + cliVar(name) + `" --version` + "\nif ($LASTEXITCODE -eq 0) { Write-Output '" + proof + "' }"
			}
			calls = append(calls, command)
		}
		return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{
			"command": strings.Join(calls, "\n"), "description": "读取已安装 CLI 的版本",
		}}, ""
	}
	const session = "managed-cli-versions"
	err = turn(ctx, p, session)
	if err == nil {
		err = waitFor(func() bool {
			mu.Lock()
			defer mu.Unlock()
			if len(requests) < 2 {
				return false
			}
			results := managedShellResults(requests[1:])
			for _, name := range managedCLI {
				ptr, _, e := managedPath(data, name)
				if e != nil || !strings.Contains(results, ptr.Version) ||
					!strings.Contains(results, "precinct-verified-cli:"+name) ||
					!strings.Contains(requests[0], "precinct-"+name+"-cli") {
					return false
				}
			}
			return true
		}, 8*time.Second)
	}
	if err != nil {
		mu.Lock()
		if len(requests) > 1 {
			t.Logf("Index tool results: %s", managedShellResults(requests[1:]))
		}
		t.Logf("model requests: %d, runtime stderr: %s", len(requests), p.Stderr(12))
		if len(requests) > 0 {
			var names []string
			for _, name := range managedCLI {
				if strings.Contains(requests[0], "precinct-"+name+"-cli") {
					names = append(names, name)
				}
			}
			t.Logf("skills offered: %v", names)
		}
		mu.Unlock()
	}
	r.step("个人工作区模型收到六个技能，Index 的 bash 按技能里的变量运行六个官方 CLI", err, "")
	if err != nil {
		return
	}

	launch := sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: dir}
	hooks := a.Sidecars.LaunchHooks(ctx, launch)
	err = nil
	for _, name := range managedCLI {
		if len(hooks.EnvBy["@precinct/"+name+"-cli"]) == 0 {
			err = fmt.Errorf("no personal hook for %s", name)
			break
		}
	}
	if err == nil {
		err = a.Workspaces.SetOwner(w.ID, "@precinct/managed-cli-e2e-org")
	}
	if err == nil {
		hooks = a.Sidecars.LaunchHooks(ctx, launch)
		for _, name := range managedCLI {
			if len(hooks.EnvBy["@precinct/"+name+"-cli"]) != 0 {
				err = fmt.Errorf("organization received CLI hook for %s", name)
				break
			}
		}
	}
	r.step("同一工作区归组织后，真实 launchHook 停止注入受管理 CLI", err, "")
	if err != nil {
		return
	}

	previous, _, err = managedPath(data, "github")
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range variants {
		plan, err := a.Plugins.Prepare(ctx, fixture.path)
		if err == nil && !plan.OK() {
			err = fmt.Errorf("fixture package: %v", plan.Problems)
		}
		if err == nil {
			_, err = a.InstallPlugin(ctx, plan)
		}
		if err == nil {
			err = waitFor(func() bool { return strings.Contains(ui.get(github+"#cli"), fixture.pinned) }, 30*time.Second)
			if err != nil {
				status, _ := a.Sidecars.Status(github)
				err = fmt.Errorf("fixture %s did not register its settings (%s %s): %w", fixture.pinned, status.State, status.LastError, err)
			}
		}
		if err == nil {
			err = action(github, "cli", "update", nil)
		}
		if err == nil {
			err = waitFor(func() bool { return strings.Contains(ui.get(github+"#cli"), fixture.failure) }, 20*time.Second)
			if err != nil {
				t.Logf("failed update settings: %s", ui.get(github+"#cli"))
			}
		}
		if err == nil {
			active, _, readErr := managedPath(data, "github")
			if readErr != nil || active != previous {
				err = fmt.Errorf("update failure changed active binary: %+v, %v", active, readErr)
			}
		}
		r.step(fixture.label+"时仍保留已校验的可执行文件", err, "")
		if err != nil {
			return
		}
	}

	for _, provider := range managedCLI {
		plugin := "@precinct/" + provider + "-cli"
		err = action(plugin, "cli", "remove", nil)
		if err == nil {
			err = waitFor(func() bool {
				_, e := os.Stat(filepath.Join(data, "managed-cli", provider, "current.json"))
				return os.IsNotExist(e)
			}, 15*time.Second)
		}
		if err == nil {
			err = a.UninstallPlugin(ctx, plugin)
		}
		r.step(provider+" 移除 CLI 并卸载插件包", err, "")
		if err != nil {
			return
		}
	}
	r.skip("平台真实账号的业务查询", "等获准的 GitHub、GitLab、飞书、企业微信、腾讯会议和钉钉测试账号")
}

func managedShellResults(requests []string) string {
	var results strings.Builder
	for _, body := range requests {
		var req struct {
			Messages []struct {
				Content []msgBlock
			}
		}
		if json.Unmarshal([]byte(body), &req) != nil {
			continue
		}
		for _, msg := range req.Messages {
			for _, b := range msg.Content {
				if b.Type == "tool_result" {
					results.Write(b.Content)
				}
			}
		}
	}
	return results.String()
}

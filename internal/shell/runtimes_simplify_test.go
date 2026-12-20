package shell

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestRuntimeSettingsInlineAndQuickDefault(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	until(t, tt, s, func() bool { return s.page == PageSettings })

	const plugin = "@precinct/pi"
	pageJSON := `{"id":"pi-setup","type":"settings_page","title":"Pi 设置","sections":[{"title":"运行模式","fields":[{"id":"mode","type":"select","label":"运行方式","value":"native","options":[{"value":"native","label":"复用本机命令"},{"value":"managed","label":"托管安装"}]}]}]}`
	if err := s.Register(plugin, sidecar.Contribution{
		ID:   "pi-setup",
		Type: "settings_page",
		Raw:  json.RawMessage(pageJSON),
	}); err != nil {
		t.Fatal(err)
	}
	setFakePi := func() {
		s.plugins = []host.Installed{{
			Name:         plugin,
			Version:      "0.2.0",
			Title:        "Pi",
			Sidecar:      "bin/pi",
			Capabilities: []string{"runtime_provider", "settings_page"},
		}}
		s.sidecars = map[string]sidecar.Status{plugin: {State: sidecar.Running}}
		s.availRuntimes = []alrt.ProviderInfo{
			{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true},
			{Kind: "pi", Title: "Pi", Ready: true},
		}
		s.agents.report = &agents.Report{}
	}
	s.mu.Lock()
	setFakePi()
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	tt.Frame()

	screens := os.Getenv("ALCOVE_RUNTIME_SCREENS")
	shotN := 0
	shot := func(name string) {
		if screens == "" {
			return
		}
		t.Helper()
		if err := os.MkdirAll(screens, 0o755); err != nil {
			t.Fatal(err)
		}
		shotN++
		f, err := os.Create(filepath.Join(screens, fmt.Sprintf("%02d-%s.png", shotN, name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	shot("collapsed")

	// 1. Task defaults live inside the top 默认执行者 card and expand on click.
	if tt.HasText("Index 派的任务") {
		t.Fatalf("task defaults should start folded: %v", tt.Texts())
	}
	if err := tt.Click("自动化默认用的执行者"); err != nil {
		t.Fatalf("click task defaults toggle: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Index 派的任务") {
		t.Fatalf("task defaults did not expand: %v", tt.Texts())
	}
	// The running section lists what runs and is absent when nothing does.
	if running := len(s.App.RunningRuntimes()) > 0; tt.HasText("正在运行的执行者") != running {
		t.Fatalf("running executors section shown=%v with %v running: %v", !running, running, tt.Texts())
	}

	// 2. Clicking 运行时设置 expands the plugin's settings_page inline without leaving 设置 › Agent.
	if err := tt.Click("Pi 运行时设置"); err != nil {
		t.Fatalf("click Pi 运行时设置: %v", err)
	}
	tt.Frame()
	shot("inline-expanded")
	if s.page != PageSettings || s.prefs.tab != tabAgents {
		t.Fatalf("inline runtime settings left 设置 › Agent: page=%q tab=%d", s.page, s.prefs.tab)
	}
	if !tt.HasText("运行方式") || !tt.HasText("收起设置") {
		t.Fatalf("inline settings form not shown: %v", tt.Texts())
	}

	// 3. One-click 设为默认 switches DefaultRuntime right from the row.
	if err := tt.Click("将 Pi 设为默认运行时"); err != nil {
		t.Fatalf("click 设为默认: %v", err)
	}
	until(t, tt, s, func() bool { return s.settings.DefaultRuntime == "pi" })
	s.mu.Lock()
	setFakePi()
	s.mu.Unlock()
	tt.Frame()
	shot("set-default")
	if !tt.HasText("默认") {
		t.Fatalf("默认 tag not shown after setting default: %v", tt.Texts())
	}

	// 4. 插件详情… opens pluginView with an Agent back crumb that returns to 设置 › Agent.
	if err := tt.Click("Pi 插件详情"); err != nil {
		t.Fatalf("click Pi 插件详情: %v", err)
	}
	tt.Frame()
	if s.page != pagePlugin+plugin {
		t.Fatalf("expected pluginView, got %q", s.page)
	}
	if err := tt.Click("Agent"); err != nil {
		t.Fatalf("back crumb Agent missing on pluginView: %v", err)
	}
	tt.Frame()
	if s.page != PageSettings || s.prefs.tab != tabAgents {
		t.Fatalf("back crumb did not return to 设置 › Agent: page=%q tab=%d", s.page, s.prefs.tab)
	}

	// 5. Clicking Pi 运行时设置 again collapses the inline form.
	if err := tt.Click("Pi 运行时设置"); err != nil {
		t.Fatalf("collapse Pi 运行时设置: %v", err)
	}
	tt.Frame()
	if tt.HasText("运行方式") {
		t.Fatalf("inline settings did not collapse: %v", tt.Texts())
	}
}

func TestPluginIconsRender(t *testing.T) {
	if got := pluginAgentLogoID("@precinct/claude-code"); got != "claude" {
		t.Fatalf("pluginAgentLogoID(@precinct/claude-code) = %q, want claude", got)
	}
	if got := pluginAgentLogoID("@precinct/codex"); got != "codex" {
		t.Fatalf("pluginAgentLogoID(@precinct/codex) = %q, want codex", got)
	}
	if got := pluginAgentLogoID("@precinct/pi"); got != "pi" {
		t.Fatalf("pluginAgentLogoID(@precinct/pi) = %q, want pi", got)
	}
	if got := pluginAgentLogoID("@precinct/dsh"); got != "dsh" {
		t.Fatalf("pluginAgentLogoID(@precinct/dsh) = %q, want dsh", got)
	}
	for _, pkg := range []string{
		"@precinct/daily", "@precinct/cloister", "@precinct/dovetail",
		"@precinct/browser", "@precinct/computer-use",
		"@precinct/quire", "@precinct/muniment", "@precinct/pstack",
		"@precinct/pi", "@precinct/dsh", "@precinct/alcove-bridge",
	} {
		if _, ok := pluginBrandIcons[pkg]; !ok {
			t.Fatalf("missing brand icon for %s", pkg)
		}
	}

	s, tt := newShell(t)
	tt.SetSize(1280, 960)
	until(t, tt, s, func() bool { return s.page == PageSettings })

	s.mu.Lock()
	s.plugins = []host.Installed{
		{Name: "@precinct/daily", Version: "0.1.0", Title: "日常助手"},
		{Name: "@precinct/cloister", Version: "0.1.0", Title: "组织"},
		{Name: "@precinct/dovetail", Version: "0.1.0", Title: "插件市场"},
		{Name: "@precinct/quire", Version: "0.1.0", Title: "Quire"},
		{Name: "@precinct/muniment", Version: "0.1.0", Title: "Muniment"},
		{Name: "@precinct/pstack", Version: "0.1.0", Title: "pstack"},
		{Name: "@precinct/pi", Version: "0.1.0", Title: "Pi"},
		{Name: "@precinct/dsh", Version: "0.1.0", Title: "dsh"},
		{Name: "@precinct/codex", Version: "0.1.0", Title: "Codex"},
		{Name: "@precinct/claude-code", Version: "0.1.0", Title: "Claude Code"},
		{Name: "@precinct/github-cli", Version: "0.1.0", Title: "GitHub"},
		{Name: "@precinct/feishu-cli", Version: "0.1.0", Title: "飞书"},
		{Name: "@acme/custom-cli", Version: "0.1.0", Title: "Custom CLI"},
		{Name: "@acme/notion-sync", Version: "0.1.0", Title: "Notion Sync"},
	}
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()

	if screens := os.Getenv("ALCOVE_RUNTIME_SCREENS"); screens != "" {
		if err := os.MkdirAll(screens, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(screens, "04-plugin-icons.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRuntimeRowDirectInstallButton(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	until(t, tt, s, func() bool { return s.page == PageSettings })

	const plugin = "@precinct/dsh"
	pageJSON := `{"id":"dsh-setup","type":"settings_page","title":"dsh","sections":[{"title":"托管二进制管理","fields":[{"id":"install_managed","type":"button","label":"安装运行时"}]}]}`
	if err := s.Register(plugin, sidecar.Contribution{
		ID:   "dsh-setup",
		Type: "settings_page",
		Raw:  json.RawMessage(pageJSON),
	}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.plugins = []host.Installed{{
		Name:         plugin,
		Version:      "0.1.0",
		Title:        "dsh",
		Sidecar:      "bin/dsh",
		Capabilities: []string{"runtime_provider", "settings_page"},
	}}
	s.sidecars = map[string]sidecar.Status{plugin: {State: sidecar.Running}}
	s.availRuntimes = []alrt.ProviderInfo{
		{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true},
	}
	s.agents.report = &agents.Report{}
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	tt.Frame()

	if !tt.HasText("安装运行时") {
		t.Fatalf("expected direct 安装运行时 button on unready runtime row: %v", tt.Texts())
	}

	// Simulate async sidecar progress update in 「操作状态」 after onUiAction returns.
	progressJSON := `{"id":"dsh-setup","type":"settings_page","title":"dsh","sections":[{"title":"操作状态","description":"正在下载并校验运行时…"},{"title":"托管二进制管理","fields":[{"id":"install_managed","type":"button","label":"安装运行时"}]}]}`
	if err := s.Update(plugin, "dsh-setup", json.RawMessage(progressJSON)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("正在安装运行时") || !tt.HasText("正在下载并校验运行时…") {
		t.Fatalf("expected installing progress on collapsed row: %v", tt.Texts())
	}
	if tt.HasText("安装 dsh 运行时") {
		t.Fatalf("expected install button hidden while installing: %v", tt.Texts())
	}

	// Simulate async sidecar failure in 「操作状态」: error must surface on the collapsed row.
	failJSON := `{"id":"dsh-setup","type":"settings_page","title":"dsh","sections":[{"title":"操作状态","description":"操作失败：release download returned HTTP 502"},{"title":"托管二进制管理","fields":[{"id":"install_managed","type":"button","label":"安装运行时"}]}]}`
	if err := s.Update(plugin, "dsh-setup", json.RawMessage(failJSON)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("安装失败") || !tt.HasText("操作失败：release download returned HTTP 502") {
		t.Fatalf("expected failure status and error message on collapsed row: %v", tt.Texts())
	}
	if !tt.HasText("安装运行时") {
		t.Fatalf("expected retry install button after failure: %v", tt.Texts())
	}
}

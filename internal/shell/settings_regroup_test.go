package shell

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// The settings' left directory shows its group headings, and a click on a
// page opens it.
func TestSettingsGroups(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	for _, g := range []string{"执行者与模型", "设备与连接", "扩展", "外观与通用"} {
		if !tt.HasText(g) {
			t.Errorf("no group %q; texts: %v", g, tt.Texts())
		}
	}
	if err := tt.Click("模型服务"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.prefs.tab != tabModel {
		t.Fatalf("clicking 模型服务 opened tab %d", s.prefs.tab)
	}
	if !tt.HasText("添加服务") {
		t.Fatalf("model page not shown; texts: %v", tt.Texts())
	}
}

// The old deep links (the command palette's settings entries) still open
// their pages.
func TestSettingsDeepLinks(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	for _, tc := range []struct {
		key  string
		tab  int
		text string
	}{
		{"settings-model", tabModel, "添加服务"},
		{"settings-agents", tabAgents, "重新检测"},
		{"settings-plugins", tabPlugins, "从文件安装"},
	} {
		s.mu.Lock()
		var run func()
		for _, cmd := range s.commands() {
			if cmd.key == tc.key {
				run = cmd.run
			}
		}
		if run != nil {
			s.page, s.prefs.tab = "", -1
			run()
		}
		s.mu.Unlock()
		if run == nil {
			t.Fatalf("no command %q", tc.key)
		}
		tt.Frame()
		if s.page != PageSettings || s.prefs.tab != tc.tab {
			t.Fatalf("%s opened page %q tab %d, want settings tab %d", tc.key, s.page, s.prefs.tab, tc.tab)
		}
		if !tt.HasText(tc.text) {
			t.Fatalf("%s did not open its page; texts: %v", tc.key, tt.Texts())
		}
	}
}

// Saving a custom service collapses its form, lists the service first and
// lights it for a moment.
func TestSettingsCustomSaveFeedback(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 1100)
	tt.Frame()
	if err := tt.Click("模型服务"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("自定义（兼容接口）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	s.form.label, s.form.baseURL, s.form.model = "公司网关", "https://llm.example.com/v1", "qwen3-coder"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(s.creds) == 1 })
	tt.Frame()
	s.mu.Lock()
	open := s.form.open
	id := s.creds[0].ID
	added := s.prefs.addedCred
	first := ""
	if len(s.orderedCreds()) > 0 {
		first = s.orderedCreds()[0].ID
	}
	s.mu.Unlock()
	if open {
		t.Errorf("form still open after save")
	}
	if tt.HasText("连接 自定义（兼容接口）") {
		t.Errorf("form's title still shown; texts: %v", tt.Texts())
	}
	if !tt.HasText("公司网关") {
		t.Errorf("service not listed; texts: %v", tt.Texts())
	}
	if added != id || first != id {
		t.Errorf("new service not lit or not first: added %q first %q id %q", added, first, id)
	}
	if !tt.HasText("刚连接") {
		t.Errorf("new service not highlighted; texts: %v", tt.Texts())
	}
}

// A save that fails keeps the form open and says why.
func TestSettingsCustomSaveError(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 1100)
	tt.Frame()
	if err := tt.Click("模型服务"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("自定义（兼容接口）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	s.form.label, s.form.baseURL, s.form.model = "坏网关", "not a url", "qwen3-coder"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.form.err != "" })
	tt.Frame()
	if len(s.creds) != 0 {
		t.Fatalf("a bad endpoint was saved: %d credentials", len(s.creds))
	}
	if !tt.HasText("连接 自定义（兼容接口）") {
		t.Errorf("form closed on failure; texts: %v", tt.Texts())
	}
	if !tt.HasText("is not an http") {
		t.Errorf("failure reason not shown; texts: %v", tt.Texts())
	}
}

// When the market plugin is too old for the index schema, the market page
// says what that means and what to do, instead of echoing the error.
func TestMarketIndexTooNew(t *testing.T) {
	s, tt := newShell(t)
	market := `{"id":"market","type":"settings_page","title":"插件市场","submit":false,"sections":[
		{"fields":[
			{"id":"index","type":"text","label":"索引地址","help":"索引签名不可信：unsupported index schemaVersion 2","value":"https://plugins.example.com/"},
			{"id":"refresh","type":"button","label":"刷新"}]}]}`
	if err := s.Register("@precinct/dovetail", sidecar.Contribution{ID: "market", Type: "settings_page", Raw: json.RawMessage(market)}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.plugins = []host.Installed{{Name: "@precinct/dovetail", Version: "0.1.0", Sidecar: "bin/dovetail", Capabilities: []string{"settings_page", "plugin_install"}}}
	s.sidecars = map[string]sidecar.Status{"@precinct/dovetail": {State: sidecar.Running}}
	s.page = pageView + "@precinct/dovetail#market"
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("市场插件版本太旧，读不了新版市场索引") {
		t.Fatalf("no explanation; texts: %v", tt.Texts())
	}
	if tt.HasText("schemaVersion 2") {
		t.Errorf("raw error still echoed; texts: %v", tt.Texts())
	}
	for _, action := range []string{"更新 Dovetail 插件", "从文件安装"} {
		if !tt.HasText(action) {
			t.Errorf("no %q action; texts: %v", action, tt.Texts())
		}
	}
}

// TestSettingsRegroupScreens draws the regrouped settings and a just-saved
// custom service into $ALCOVE_SETTINGS_SCREENS, for review.
func TestSettingsRegroupScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SETTINGS_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SETTINGS_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 800)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		s.mu.Lock()
		s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek 个人", Provider: "deepseek-official"}}
		s.settings.DefaultCredential = "c1"
		s.page, s.prefs.tab = PageSettings, tabModel
		s.mu.Unlock()
		shot("settings-groups")
		s.mu.Lock()
		s.creds = append(s.creds, credentials.Credential{ID: "c3", Label: "公司网关", Provider: credentials.Custom, BaseURL: "https://llm.example.com/v1", API: "openai-completions", Model: "qwen3-coder"})
		s.prefs.addedCred = "c3"
		s.form = credForm{}
		s.mu.Unlock()
		shot("settings-model-saved")
	}
}

package shell

import (
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// The settings' left directory shows its group headings, and a click on a
// page opens it.
func TestSettingsGroups(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	for _, g := range []string{"执行者与模型", "设备", "外观与通用"} {
		if !tt.HasText(g) {
			t.Errorf("no group %q; texts: %v", g, tt.Texts())
		}
	}
	if tt.HasText("扩展") {
		t.Errorf("the removed 扩展 group is still there; texts: %v", tt.Texts())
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
		{"settings-agents", tabAgents, "默认运行时"},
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

// The old settings › 插件 entry opens 通用 with the plugins section open.
func TestPluginsDeepLink(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	s.mu.Lock()
	var run func()
	for _, cmd := range s.commands() {
		if cmd.key == "settings-plugins" {
			run = cmd.run
		}
	}
	s.page, s.prefs.tab = "", -1
	if run != nil {
		run()
	}
	s.mu.Unlock()
	if run == nil {
		t.Fatal("no settings-plugins command")
	}
	tt.Frame()
	if s.page != PageSettings || s.prefs.tab != tabPlugins {
		t.Fatalf("settings-plugins opened page %q tab %d", s.page, s.prefs.tab)
	}
	if !tt.HasText("从文件安装") {
		t.Fatalf("plugin section not shown; texts: %v", tt.Texts())
	}
}

// Best-effort: the installed plugins are managed under 通用 › 插件, which
// openPlugins opens with the section shown.
func TestPluginsOpenMarket(t *testing.T) {
	s, tt := marketShell(t, "3 个插件")
	s.mu.Lock()
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()
	if s.page != PageSettings || s.prefs.tab != tabPlugins {
		t.Fatalf("openPlugins opened page %q tab %d", s.page, s.prefs.tab)
	}
	if !tt.HasText("从文件安装") {
		t.Fatalf("plugin section not shown; texts: %v", tt.Texts())
	}
}

// openAddService opens 添加服务 when it starts folded: it folds itself once a
// service is connected, so a test with one connected has to open it again.
func openAddService(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if tt.HasText("自定义（兼容接口）") {
		return
	}
	if err := tt.Click("添加服务"); err != nil {
		t.Fatalf("添加服务 does not open: %v", err)
	}
	tt.Frame()
}

// openCustomForm opens 添加服务, if folded, and picks the custom endpoint.
func openCustomForm(t *testing.T, tt *ui.Tester) {
	t.Helper()
	openAddService(t, tt)
	if err := tt.Click("自定义（兼容接口）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

// Saving a custom service collapses its form, says it is connected, lists
// the service first and lights it. A custom endpoint's /models is not asked
// for, so a 404 does not turn into a red failure.
func TestSettingsCustomSaveFeedback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	s, tt := newShell(t)
	tt.SetSize(1100, 1100)
	if _, err := s.App.Creds.Add("DeepSeek 个人", "deepseek-official", "", "sk-x", "deepseek-v4-flash"); err != nil {
		t.Fatal(err)
	}
	s.reload()
	until(t, tt, s, func() bool { return len(s.creds) == 1 })
	tt.Frame()
	if err := tt.Click("模型服务"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	openCustomForm(t, tt)
	s.mu.Lock()
	s.form.label, s.form.baseURL, s.form.model = "公司网关", srv.URL+"/v1", "qwen3-coder"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(s.creds) == 2 })
	tt.Frame()
	var id string
	s.mu.Lock()
	open := s.form.open
	_, picked := s.picks[id]
	for _, cr := range s.creds {
		if cr.Label == "公司网关" {
			id = cr.ID
		}
	}
	_, picked = s.picks[id]
	s.mu.Unlock()
	if open {
		t.Errorf("form still open after save")
	}
	if picked {
		t.Errorf("a custom endpoint's picker opened; it has no model list")
	}
	if tt.HasText("连接 自定义（兼容接口）") {
		t.Errorf("form's title still shown; texts: %v", tt.Texts())
	}
	if tt.HasText("获取失败") {
		t.Errorf("a custom endpoint's missing /models shows as a failure; texts: %v", tt.Texts())
	}
	if !tt.HasText("已连接「公司网关」") {
		t.Errorf("no connected confirmation; texts: %v", tt.Texts())
	}
	if !tt.HasText("刚连接") {
		t.Errorf("new service not marked; texts: %v", tt.Texts())
	}
	// The new service is above the older one on screen.
	newR, ok := tt.Find("公司网关")
	oldR, ok2 := tt.Find("DeepSeek 个人")
	if !ok || !ok2 {
		t.Fatalf("services not both listed: %v", tt.Texts())
	}
	if newR.Y >= oldR.Y {
		t.Errorf("new service is not first: 公司网关 y=%v, DeepSeek 个人 y=%v", newR.Y, oldR.Y)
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
	openCustomForm(t, tt)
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

// Two clicks on 保存 still make one credential. The gateway holds its
// answer until both clicks are in, so the second lands while the first
// save is under way however fast the machine is.
func TestSettingsCustomSaveOnce(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		http.NotFound(w, r)
	}))
	defer srv.Close()
	defer open()
	s, tt := newShell(t)
	tt.SetSize(1100, 1100)
	tt.Frame()
	if err := tt.Click("模型服务"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	openCustomForm(t, tt)
	s.mu.Lock()
	s.form.label, s.form.baseURL, s.form.model = "公司网关", srv.URL+"/v1", "qwen3-coder"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	early := len(s.creds)
	s.mu.Unlock()
	if early != 0 {
		t.Fatalf("saved before the gateway answered: %d credentials", early)
	}
	open()
	until(t, tt, s, func() bool { return len(s.creds) == 1 })
	time.Sleep(200 * time.Millisecond)
	tt.Frame()
	s.mu.Lock()
	n := len(s.creds)
	s.mu.Unlock()
	if n != 1 {
		t.Fatalf("double click saved %d credentials", n)
	}
}

// marketShell opens @precinct/dovetail's market page with its index field's
// help set to help.
func marketShell(t *testing.T, help string) (*Shell, *ui.Tester) {
	t.Helper()
	s, tt := newShell(t)
	market := `{"id":"market","type":"settings_page","title":"插件市场","submit":false,"sections":[
		{"fields":[
			{"id":"index","type":"text","label":"索引地址","help":` + jsonStr(help) + `,"value":"https://plugins.example.com/"},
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
	return s, tt
}

func jsonStr(s string) string { b, _ := json.Marshal(s); return string(b) }

// When the market plugin is too old for the index schema, the market page
// explains it and offers the update it can act on, or a file install.
func TestMarketIndexTooNew(t *testing.T) {
	s, tt := marketShell(t, "索引签名不可信：unsupported index schemaVersion 2")
	s.Updater = &fakeUpdater{}
	tt.Frame()
	if !tt.HasText("市场插件版本太旧，读不了新版市场索引") {
		t.Fatalf("no explanation; texts: %v", tt.Texts())
	}
	if tt.HasText("schemaVersion 2") {
		t.Errorf("raw error still echoed; texts: %v", tt.Texts())
	}
	for _, action := range []string{"检查 Alcove 更新", "从文件安装"} {
		if !tt.HasText(action) {
			t.Errorf("no %q action; texts: %v", action, tt.Texts())
		}
	}
	if err := tt.Click("检查 Alcove 更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.page != PageSettings || s.prefs.tab != tabOther {
		t.Fatalf("update action opened page %q tab %d", s.page, s.prefs.tab)
	}
	until(t, tt, s, func() bool { return !s.updates.checked.IsZero() })
}

// Without an updater the market page only offers the file install.
func TestMarketIndexNoUpdater(t *testing.T) {
	s, tt := marketShell(t, "索引签名不可信：unsupported index schemaVersion 2")
	s.Updater = nil
	tt.Frame()
	if tt.HasText("检查 Alcove 更新") {
		t.Errorf("update action offered without an updater; texts: %v", tt.Texts())
	}
	if !tt.HasText("从文件安装") {
		t.Errorf("no file install action; texts: %v", tt.Texts())
	}
}

// A signature failure that is not a schemaVersion refusal is not called too
// old; its own reason stays on the page.
func TestMarketIndexOtherSignatureError(t *testing.T) {
	_, tt := marketShell(t, "索引签名不可信：no trusted key signs this index (key id abc)")
	tt.Frame()
	if tt.HasText("市场插件版本太旧，读不了新版市场索引") {
		t.Errorf("a non-version signature error says the plugin is too old; texts: %v", tt.Texts())
	}
	if !tt.HasText("no trusted key") {
		t.Errorf("the real signature reason is gone; texts: %v", tt.Texts())
	}
}

// TestSettingsRegroupScreens draws the regrouped settings, a custom service
// saved through the page, and the market's index notice into
// $ALCOVE_SETTINGS_SCREENS, for review.
func TestSettingsRegroupScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SETTINGS_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SETTINGS_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	shot := func(tt *ui.Tester, name, suffix string) {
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	for _, dark := range []bool{false, true} {
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 800)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		if _, err := s.App.Creds.Add("DeepSeek 个人", "deepseek-official", "", "sk-x", "deepseek-v4-flash"); err != nil {
			t.Fatal(err)
		}
		s.reload()
		until(t, tt, s, func() bool { return len(s.creds) == 1 && s.page == PageSettings })
		tt.Frame()
		if err := tt.Click("模型服务"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		shot(tt, "settings-groups", suffix)
		openCustomForm(t, tt)
		s.mu.Lock()
		s.form.label, s.form.baseURL, s.form.model = "公司网关", srv.URL+"/v1", "qwen3-coder"
		s.mu.Unlock()
		tt.Frame()
		if err := tt.Click("保存"); err != nil {
			t.Fatal(err)
		}
		until(t, tt, s, func() bool { return len(s.creds) == 2 })
		tt.Frame()
		shot(tt, "settings-model-saved", suffix)

		ms, mt := marketShell(t, "索引签名不可信：unsupported index schemaVersion 2")
		ms.Updater = &fakeUpdater{}
		mt.SetDark(dark)
		mt.SetScale(2)
		mt.SetSize(1280, 800)
		mt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		shot(mt, "settings-market-note", suffix)
	}
}

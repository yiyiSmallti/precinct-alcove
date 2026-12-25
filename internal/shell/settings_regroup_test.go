package shell

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// The settings' left directory shows its group headings over the pages that
// share one, and a click on a page opens it.
func TestSettingsGroups(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	for _, g := range []string{"执行者与模型", "设备与用量", "外观与通用"} {
		if !tt.HasText(g) {
			t.Errorf("no group %q; texts: %v", g, tt.Texts())
		}
	}
	if tt.HasText("扩展") {
		t.Errorf("the removed 扩展 group is still there; texts: %v", tt.Texts())
	}
	// 设备 and 用量 share a heading, and a click opens each.
	for _, tc := range []struct {
		label string
		tab   int
	}{
		{"设备", tabDevices},
		{"用量", tabUsage},
	} {
		if !tt.HasText(tc.label) {
			t.Fatalf("no page %q; texts: %v", tc.label, tt.Texts())
		}
		if err := tt.Click(tc.label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if s.prefs.tab != tc.tab {
			t.Fatalf("clicking %q opened tab %d", tc.label, s.prefs.tab)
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

// A heading never repeats the one page under it.
func TestSettingsNoRepeatedHeading(t *testing.T) {
	labels := map[int]string{}
	tabs := (&Shell{}).settingsTabs()
	for i, tb := range tabs {
		labels[i] = tb.label
	}
	for _, g := range settingsNavGroups {
		if len(g.tabs) == 1 && g.title != "" && g.title == labels[g.tabs[0]] {
			t.Errorf("group %q heads the page of the same name", g.title)
		}
	}
}

// A ZCode sign-in on the GLM Coding gateway's form: the form offers it, the
// in-flight wait says so, and the key the poll gives connects the service
// on its own.
func TestSettingsZCodeLogin(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	tt.Click("模型服务")
	tt.Frame()
	if err := tt.Click("智谱 GLM（Coding 套餐）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("ZCode 登录") {
		t.Fatalf("the form has no ZCode 登录; texts: %v", tt.Texts())
	}
	// A sign-in in flight whose page is open says so; one still opening says
	// so too.
	run := &zcodeLoginUI{login: "zai_cn", cancel: func() {}}
	s.mu.Lock()
	s.form.zcode = run
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("正在打开 ZCode 的登录页") {
		t.Fatalf("the form says nothing of the opening; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	run.flow = &credentials.ZCodeFlow{}
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("已在浏览器打开 ZCode 的登录页") {
		t.Fatalf("the form says nothing of the sign-in; texts: %v", tt.Texts())
	}
	// A failed one stays open and says so.
	s.mu.Lock()
	s.zcodeDone(s.form.gen, run, func() {}, nil, errors.New("在 Z.ai 中国（国内）的登录被取消了"))
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("ZCode 登录失败") || !tt.HasText("被取消") {
		t.Fatalf("the form says nothing of the failure; texts: %v", tt.Texts())
	}
	// The form is still open after a failure: another sign-in connects. The
	// key the poll gives fills the form and connects the account.
	run2 := &zcodeLoginUI{login: "bigmodel", cancel: func() {}, flow: &credentials.ZCodeFlow{}}
	s.mu.Lock()
	s.form.zcode = run2
	s.zcodeDone(s.form.gen, run2, func() {}, &credentials.ZCodeAuth{
		Key: "id1.sec1", Email: "zc@example.com", Plan: "GLM Coding Pro",
	}, nil)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.form.provider == "" })
	if len(s.creds) != 1 || s.creds[0].Provider != credentials.ZaiCodingCN {
		t.Fatalf("creds: %+v", s.creds)
	}
	key, err := s.App.Creds.Key(s.creds[0].ID)
	if err != nil || key != "id1.sec1" {
		t.Fatalf("key %q err %v", key, err)
	}
	if s.creds[0].Label != "zc@example.com" {
		t.Fatalf("label %q", s.creds[0].Label)
	}
	st, _ := s.App.Settings()
	if st.DefaultCredential != s.creds[0].ID {
		t.Fatalf("default credential %q", st.DefaultCredential)
	}
	// A late answer of a closed form fills nothing.
	s.mu.Lock()
	gen := s.form.gen
	s.dropForm()
	s.zcodeDone(gen, run2, func() {}, &credentials.ZCodeAuth{Key: "k", Email: "e"}, nil)
	s.mu.Unlock()
	tt.Frame()
	if len(s.creds) != 1 {
		t.Fatalf("a late answer connected another service: %+v", s.creds)
	}
}

// delayedTransport is a stub HTTP transport: ZCode's cli/init and cli/poll
// answers, one per ask, each when the gate lets it, whatever the URL asks for.
type delayedTransport struct {
	mu      sync.Mutex
	bodies  []string
	gate    chan struct{} // each request takes one before it answers; closed lets all through
	asks    int
	done    int
	gotPath []string
}

func (t *delayedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.asks++
	t.gotPath = append(t.gotPath, req.URL.Path)
	body := `{"code":200,"msg":"","data":null}`
	if len(t.bodies) > 0 {
		body, t.bodies = t.bodies[0], t.bodies[1:]
	}
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.done++
		t.mu.Unlock()
	}()
	select {
	case <-t.gate:
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(body))}, nil
}

// count reads one of the transport's counters, which its requests write.
func (t *delayedTransport) count(n *int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return *n
}

// startZCode itself: the cli/init goes in the worker (a slow one freezes
// nothing and shows the opening line), the browser opens when it is there,
// and the poll finishing connects the account. A canceled one connects
// nothing.
func TestSettingsZCodeLoginStart(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	tt.Click("模型服务")
	tt.Frame()
	if err := tt.Click("智谱 GLM（Coding 套餐）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	browser := ""
	kept := openURL
	openURL = func(raw string) { browser = raw }
	t.Cleanup(func() { openURL = kept })
	keptClient := startZCodeClient
	t.Cleanup(func() { startZCodeClient = keptClient })
	// A canceled one leaves nothing in flight and fills nothing. The slow
	// init's ask is in flight before the cancel, so what is exercised is a
	// canceled wait, not a send that never started.
	slow := &delayedTransport{gate: make(chan struct{}), bodies: []string{
		`{"code":200,"msg":"","data":{"flow_id":"flow2","authorize_url":"https://auth.z.ai/authorize?client=zcode","poll_interval_sec":1}}`,
	}}
	startZCodeClient = &http.Client{Transport: slow}
	s.mu.Lock()
	s.startZCode(credentials.ZCodeLogins[0])
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("正在打开 ZCode 的登录页") {
		t.Fatalf("the form says nothing of the opening; texts: %v", tt.Texts())
	}
	until(t, tt, s, func() bool { return slow.count(&slow.asks) > 0 })
	s.mu.Lock()
	s.cancelZCode()
	cleared := s.form.zcode == nil
	s.mu.Unlock()
	if !cleared {
		t.Fatal("取消登录 left the sign-in in flight")
	}
	tt.Frame()
	if tt.HasText("正在打开 ZCode 的登录页") || tt.HasText("已在浏览器打开 ZCode 的登录页") {
		t.Fatalf("the form still says the sign-in is in flight; texts: %v", tt.Texts())
	}
	// The dead flow's worker posts and fills nothing.
	close(slow.gate)
	until(t, tt, s, func() bool { return slow.count(&slow.done) > 0 })
	s.mu.Lock()
	key, label, n := s.form.key, s.form.label, len(s.creds)
	s.mu.Unlock()
	if key != "" || label != "" || n != 0 {
		t.Fatalf("a canceled sign-in filled the form: key %q label %q creds %d", key, label, n)
	}
	// A sign-in whose page opens connects the account when the poll is done:
	// cli/init, the ready poll, the account's organizations, its key's list,
	// the key's secret, and the plan it serves.
	tr := &delayedTransport{
		gate: make(chan struct{}, 1),
		bodies: []string{
			`{"code":200,"msg":"","data":{"flow_id":"flow1","authorize_url":"https://auth.z.ai/authorize?client=zcode","poll_interval_sec":1}}`,
			`{"code":200,"msg":"","data":{"status":"ready","token":"sess-1","bigmodel":{"access_token":"tok-bm"},"user":{"email":"zc@example.com"}}}`,
			`{"code":200,"msg":"","data":{"organizations":[{"organizationId":"org1","organizationName":"默认机构","projects":[{"projectId":"p1","projectName":"默认项目","projectType":1}]}]}}`,
			`{"code":200,"msg":"","data":[{"name":"zcode-api-key","apiKey":"id1"}]}`,
			`{"code":200,"msg":"","data":{"secretKey":"sec1"}}`,
			`{"code":200,"msg":"","data":[{"status":"VALID","productName":"GLM Coding Pro"}]}`,
		},
	}
	startZCodeClient = &http.Client{Transport: tr}
	s.mu.Lock()
	s.startZCode(credentials.ZCodeLogins[0])
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("正在打开 ZCode 的登录页") {
		t.Fatalf("the form says nothing of the opening; texts: %v", tt.Texts())
	}
	tr.gate <- struct{}{} // cli/init only
	until(t, tt, s, func() bool { return s.form.zcode != nil && s.form.zcode.flow != nil })
	if browser == "" {
		t.Fatal("no sign-in page opened")
	}
	if !tt.HasText("已在浏览器打开 ZCode 的登录页") {
		t.Fatalf("the form says nothing of the sign-in; texts: %v", tt.Texts())
	}
	// The poll finishing connects the account on its own.
	close(tr.gate)
	until(t, tt, s, func() bool { return s.form.provider == "" })
	if len(s.creds) != 1 || s.creds[0].Provider != credentials.ZaiCodingCN || s.creds[0].Label != "zc@example.com" {
		t.Fatalf("creds: %+v", s.creds)
	}
	if k, err := s.App.Creds.Key(s.creds[0].ID); err != nil || k != "id1.sec1" {
		t.Fatalf("key %q err %v", k, err)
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
		{"settings-agents", tabAgents, "默认执行者"},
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

// The settings-plugins command opens the unified 插件 page.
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
	if s.page != PagePlugins {
		t.Fatalf("settings-plugins opened page %q, want %q", s.page, PagePlugins)
	}
	if !tt.HasText("从文件安装…") {
		t.Fatalf("plugin page not shown; texts: %v", tt.Texts())
	}
}

// openPlugins opens the unified 插件 page showing both installed and available plugins.
func TestPluginsOpenMarket(t *testing.T) {
	s, tt := marketShell(t, "3 个插件")
	s.mu.Lock()
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()
	if s.page != PagePlugins {
		t.Fatalf("openPlugins opened page %q, want %q", s.page, PagePlugins)
	}
	for _, want := range []string{"已安装", "未安装", "从文件安装…", "插件从哪里来"} {
		if !tt.HasText(want) {
			t.Fatalf("unified plugin page missing %q; texts: %v", want, tt.Texts())
		}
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

// Two clicks on 保存 still make one credential.
func TestSettingsCustomSaveOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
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
	// A double click lands twice on the same spot: once the first starts
	// the save, the button no longer reads 保存, so aim at where it was.
	r, ok := tt.Find("保存")
	if !ok {
		t.Fatalf("no 保存; texts: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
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

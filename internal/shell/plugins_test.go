package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// fakeCalls records what the shell sends to sidecars.
type fakeCalls struct {
	mu      sync.Mutex
	inputs  []string // id|text
	actions []string // contribution|action|payload
	failIn  int      // InboxInput calls to fail
}

func (f *fakeCalls) UIAction(_ context.Context, plugin, id, action string, payload json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, plugin+"|"+id+"|"+action+"|"+string(payload))
	return nil
}

func (f *fakeCalls) InboxInputFiles(_ context.Context, plugin, id, text string, ts time.Time, _ []sidecar.InboxFile) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, id+"|"+text)
	if f.failIn > 0 {
		f.failIn--
		return sidecar.ErrNotRunning
	}
	return nil
}

func (f *fakeCalls) got() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.inputs...), append([]string(nil), f.actions...)
}

func withPlugin(s *Shell, caps ...string) *fakeCalls {
	f := &fakeCalls{}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sidecarCalls = f
	s.plugins = []host.Installed{{Name: "@precinct/daily", Version: "0.1.0", Capabilities: caps, Sidecar: "bin/daily"}}
	s.sidecars["@precinct/daily"] = sidecar.Status{State: sidecar.Running}
	return f
}

func TestPluginInboxConversation(t *testing.T) {
	s, tt := newShell(t)
	f := withPlugin(s, "inbox", "settings_page")
	tt.Frame()
	// A plugin holding inbox gets a conversation view on the rail.
	if err := tt.Click("日常助手"); err != nil {
		t.Fatalf("no sidebar entry: %v (%v)", err, tt.Texts())
	}
	tt.Frame()
	s.Inbox("@precinct/daily", json.RawMessage(`{"id":"m1","kind":"message","text":"早上好，**今天**有 2 个提醒","ts":"2026-11-01T08:00:00Z"}`))
	s.Inbox("@precinct/daily", json.RawMessage(`{"id":"c1","kind":"card","card":{"title":"提醒","body":"十点开会","actions":[{"id":"done","label":"知道了","style":"primary"},{"id":"snooze","label":"稍后"}]}}`))
	// The same id again replaces the item in place.
	s.Inbox("@precinct/daily", json.RawMessage(`{"id":"m1","kind":"message","text":"早上好，今天有 3 个提醒","ts":"2026-11-01T08:00:00Z"}`))
	tt.Frame()
	if !tt.HasText("早上好，今天有 3 个提醒") || !tt.HasText("十点开会") {
		t.Fatalf("items not shown: %v", tt.Texts())
	}
	if n := len(s.chats["@precinct/daily"].entries); n != 2 {
		t.Errorf("%d entries, want 2", n)
	}
	if err := tt.Click("知道了"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { _, a := f.got(); return len(a) == 1 })
	if _, a := f.got(); a[0] != "@precinct/daily|c1|done|{}" {
		t.Errorf("card action %q", a[0])
	}

	// Input that does not get through is marked and resent, under the same
	// id, once the sidecar is running again.
	f.mu.Lock()
	f.failIn = 1
	f.mu.Unlock()
	s.mu.Lock()
	s.chats["@precinct/daily"].input = "明天九点提醒我交周报"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return tt.HasText("未送达") })
	s.OnSidecarState("@precinct/daily", sidecar.Status{State: sidecar.Running})
	until(t, tt, s, func() bool { in, _ := f.got(); return len(in) == 2 })
	in, _ := f.got()
	if in[0] != in[1] || !strings.HasSuffix(in[0], "|明天九点提醒我交周报") {
		t.Errorf("resend %v", in)
	}
	until(t, tt, s, func() bool { return !tt.HasText("未送达") && !tt.HasText("发送中…") })
}

func TestInboxRejectsBadItems(t *testing.T) {
	s, _ := newShell(t)
	if err := s.Inbox("p", json.RawMessage(`{"id":"x","kind":"video"}`)); err == nil {
		t.Error("unknown kind accepted")
	}
	if err := s.Inbox("p", json.RawMessage(`{"id":"x","kind":"card"}`)); err == nil {
		t.Error("card without card accepted")
	}
}

func TestPluginSettingsPage(t *testing.T) {
	s, tt := newShell(t)
	f := withPlugin(s, "settings_page", "sidebar_item")
	page := `{"id":"main","type":"settings_page","title":"偏好","sections":[{"title":"通用","fields":[
		{"id":"name","type":"text","label":"称呼","value":"小李"},
		{"id":"quiet","type":"toggle","label":"夜间免打扰","value":true},
		{"id":"tone","type":"select","label":"语气","value":"brief","options":[{"value":"brief","label":"简洁"},{"value":"warm","label":"亲切"}]},
		{"id":"token","type":"secretRef","label":"日历 token"},
		{"id":"test","type":"button","label":"测试连接"}]}]}`
	s.Register("@precinct/daily", sidecar.Contribution{ID: "main", Type: "settings_page", Raw: json.RawMessage(page)})
	s.Register("@precinct/daily", sidecar.Contribution{ID: "nav", Type: "sidebar_item", Raw: json.RawMessage(`{"id":"nav","type":"sidebar_item","title":"日常"}`)})
	tt.Frame()
	if err := tt.Click("日常"); err != nil {
		t.Fatalf("sidebar item: %v (%v)", err, tt.Texts())
	}
	tt.Frame()
	// What it does, the pages it brings and what it may do read on the first
	// screen: the permissions are not behind a drawer.
	if !tt.HasText("日常助手") || !tt.HasText("它的功能") || !tt.HasText("权限") || !tt.HasText("在设置里加自己的页面") || !tt.HasText("在左边栏加一个入口") {
		t.Fatalf("plugin page (what it is for, its pages and its permissions): %v", tt.Texts())
	}
	// The page that takes typing is the page's own: 页面 opens it, and the
	// overview does not hold a second copy of its form.
	if tt.HasText("称呼") {
		t.Fatalf("the overview embeds the page's form: %v", tt.Texts())
	}
	s.mu.Lock()
	s.page = pageView + "@precinct/daily#main"
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	form := s.forms["@precinct/daily#main"]
	form.values["tone"].text = "亲切"
	form.values["token"].text = "cal-secret"
	form.dirty = true
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { _, a := f.got(); return len(a) == 1 && !form.busy })
	_, a := f.got()
	parts := strings.SplitN(a[0], "|", 4)
	if parts[1] != "main" || parts[2] != "submit" {
		t.Fatalf("action %q", a[0])
	}
	var p struct {
		Values struct {
			Name  string            `json:"name"`
			Quiet bool              `json:"quiet"`
			Tone  string            `json:"tone"`
			Token map[string]string `json:"token"`
		} `json:"values"`
	}
	json.Unmarshal([]byte(parts[3]), &p)
	if p.Values.Name != "小李" || !p.Values.Quiet || p.Values.Tone != "warm" || p.Values.Token["ref"] == "" {
		t.Errorf("payload %s", parts[3])
	}
	if strings.Contains(parts[3], "cal-secret") {
		t.Error("secret value sent to the plugin")
	}
	if v, err := s.App.Creds.Secrets.Get(p.Values.Token["ref"]); err != nil || string(v) != "cal-secret" {
		t.Errorf("secret store: %q %v", v, err)
	}
	s.mu.Lock()
	tok := *form.values["token"]
	s.mu.Unlock()
	if !tt.HasText("已保存") || !tok.hasRef || tok.text != "" {
		t.Errorf("after save: %+v %v", tok, tt.Texts())
	}
	// A button field sends its own action.
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { _, a := f.got(); return len(a) == 2 && !form.busy })
	if _, a := f.got(); !strings.HasPrefix(a[1], "@precinct/daily|main|test|") {
		t.Errorf("button action %q", a[1])
	}
}

func TestPluginCollapsibleSection(t *testing.T) {
	s, tt := newShell(t)
	withPlugin(s, "settings_page")
	page := `{"id":"org","type":"settings_page","title":"加入组织","submit":false,"sections":[
		{"title":"加入组织","description":"粘贴链接或地址","fields":[
			{"id":"join_input","type":"text","label":"加入链接或组织地址"},
			{"id":"join_smart","type":"button","label":"加入组织","style":"primary"}
		]},
		{"title":"使用邀请码或修改设备名","collapsible":true,"fields":[
			{"id":"invite_code","type":"text","label":"一次性邀请码"}
		]}
	]}`
	s.Register("@precinct/daily", sidecar.Contribution{ID: "org", Type: "settings_page", Raw: json.RawMessage(page)})
	s.mu.Lock()
	s.page = pageView + "@precinct/daily#org"
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("加入组织") || !tt.HasText("使用邀请码或修改设备名") {
		t.Fatalf("missing expected texts: %v", tt.Texts())
	}
	if tt.HasText("一次性邀请码") {
		t.Fatalf("collapsible section fields should start hidden: %v", tt.Texts())
	}
	if tt.HasText("保存") {
		t.Fatalf("submit:false page should not render 保存: %v", tt.Texts())
	}
	if err := tt.Click("使用邀请码或修改设备名"); err != nil {
		t.Fatalf("expand collapsible section: %v", err)
	}
	tt.Frame()
	if !tt.HasText("一次性邀请码") {
		t.Fatalf("collapsible section did not expand: %v", tt.Texts())
	}
}

func TestPluginsPagePlan(t *testing.T) {
	s, tt := newShell(t)
	withPlugin(s, "inbox")
	s.mu.Lock()
	s.openPlugins()
	s.sidecars["@precinct/daily"] = sidecar.Status{State: sidecar.Crashed, LastError: "exit status 2", Stderr: "panic: boom"}
	p := &pkg.Package{Name: "@precinct/dovetail", Version: "0.1.0", Description: "插件市场"}
	p.Alcove = &pkg.Alcove{Capabilities: []string{"background"}}
	s.plan = &host.Plan{Package: p, SignedBy: 0, Problems: []pkg.Problem{{Code: "host-range", Message: "需要 Alcove 0.2 以上"}}}
	s.mu.Unlock()
	tt.Frame()
	for _, want := range []string{"安装 插件市场？", "签名有效", "在你不用它的时候也在后台跑", "需要 Alcove 0.2 以上",
		"崩溃次数过多，已停止", "exit status 2", "重新启动"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q: %v", want, tt.Texts())
		}
	}
	// The plugin's own page shows the crash output too.
	s.mu.Lock()
	s.page = pagePlugin + "@precinct/daily"
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("panic: boom") {
		t.Errorf("plugin page lacks stderr: %v", tt.Texts())
	}
	s.mu.Lock()
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()
	// A plan with problems cannot be installed.
	tt.Click("安装")
	tt.Frame()
	s.mu.Lock()
	busy := s.planBusy
	s.mu.Unlock()
	if busy {
		t.Error("installing a plan with problems")
	}
	tt.Click("取消")
	tt.Frame()
	if s.plan != nil {
		t.Error("plan kept after cancel")
	}
	// Uninstall asks once more.
	if err := tt.Click("卸载"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确认卸载") {
		t.Error("no confirmation")
	}
	tt.Click("不卸载")
	tt.Frame()
}

func TestSelectWithRepeatedLabels(t *testing.T) {
	s, tt := newShell(t)
	f := withPlugin(s, "settings_page")
	s.Register("@precinct/daily", sidecar.Contribution{ID: "p", Type: "settings_page", Raw: json.RawMessage(`{"sections":[{"fields":[
		{"id":"m","type":"select","label":"模型","value":"a","options":[{"value":"a","label":"快速"},{"value":"b","label":"快速"}]}]}]}`)})
	s.mu.Lock()
	s.page = pageView + "@precinct/daily#p"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { _, a := f.got(); return len(a) == 1 })
	if _, a := f.got(); !strings.HasSuffix(a[0], `{"values":{"m":"a"}}`) {
		t.Errorf("untouched select changed: %q", a[0])
	}
}

func TestBackgroundHook(t *testing.T) {
	s, _ := newShell(t)
	var got []bool
	s.OnBackground = func(on bool) { got = append(got, on) }
	write := func(recs map[string]host.Installed) {
		b, _ := json.Marshal(recs)
		if err := os.WriteFile(filepath.Join(s.App.Plugins.Dir, "installed.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		s.reloadPlugins()
	}
	write(map[string]host.Installed{"@precinct/x": {Name: "@precinct/x", Capabilities: []string{"settings_page"}}})
	write(map[string]host.Installed{"@precinct/daily": {Name: "@precinct/daily", Capabilities: []string{"inbox", "background"}}})
	write(map[string]host.Installed{"@precinct/daily": {Name: "@precinct/daily", Capabilities: []string{"inbox", "background"}}})
	write(map[string]host.Installed{})
	if fmt.Sprint(got) != "[true false]" {
		t.Errorf("background changes %v", got)
	}
}

// An alcove:// link for a plugin brings the window forward on that
// plugin's page; one for a plugin that is not installed changes nothing.
func TestOpenPluginFromLink(t *testing.T) {
	s, tt := newShell(t)
	withPlugin(s, "settings_page", "deep_link")
	tt.Frame()
	raised := 0
	s.OpenPlugin("@precinct/nope", func() { raised++ })
	until(t, tt, s, func() bool { return raised == 1 })
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page == pagePlugin+"@precinct/nope" {
		t.Fatal("opened the page of a plugin that is not installed")
	}
	s.OpenPlugin("@precinct/daily", func() { raised++ })
	until(t, tt, s, func() bool { return raised == 2 && s.page == pagePlugin+"@precinct/daily" })
}

// The unified 插件 page manages both installed plugins and uninstalled market
// plugins in one place, with filter tabs and actions for both.
func TestUnifiedPluginsPage(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1200, 960)
	f := &fakeCalls{}
	market := `{"id":"market","type":"settings_page","title":"插件市场","submit":false,"sections":[
		{"display":"card","title":"日常助手","caption":"@precinct/daily\n已安装 0.1.0 · 最新 0.2.0","description":"日常提醒和日程","fields":[{"id":"update:@precinct/daily","type":"button","label":"更新","style":"primary"}]},
		{"display":"card","title":"GitHub CLI","caption":"@precinct/github-cli\n最新 1.0.0","description":"管理 PR 和 Issue","fields":[{"id":"install:@precinct/github-cli","type":"button","label":"安装","style":"primary"}]},
		{"display":"card","title":"插件市场","caption":"@precinct/dovetail\n已安装 0.1.0","description":"浏览与安装插件","fields":[]},
		{"fields":[{"id":"index","type":"text","label":"索引地址","value":"https://plugins.example.com/"},{"id":"refresh","type":"button","label":"刷新"}]}
	]}`
	if err := s.Register(marketPlugin, sidecar.Contribution{ID: "market", Type: "settings_page", Raw: json.RawMessage(market)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Register(marketPlugin, sidecar.Contribution{ID: "market-nav", Type: "sidebar_item", Raw: json.RawMessage(`{"id":"market-nav","type":"sidebar_item","title":"插件市场","icon":"puzzle","viewId":"market"}`)}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.sidecarCalls = f
	s.plugins = []host.Installed{
		{Name: "@precinct/daily", Title: "日常助手", Version: "0.1.0", Sidecar: "bin/daily", Capabilities: []string{"inbox"}},
		{Name: marketPlugin, Title: "插件市场", Version: "0.1.0", Sidecar: "bin/dovetail", Capabilities: []string{"settings_page", "sidebar_item", "plugin_install"}},
	}
	s.sidecars = map[string]sidecar.Status{
		"@precinct/daily": {State: sidecar.Running},
		marketPlugin:      {State: sidecar.Running},
	}
	s.mu.Unlock()
	tt.Frame()

	// Clicking 侧栏 › 插件 opens the unified PagePlugins.
	if err := tt.Click("插件"); err != nil {
		t.Fatalf("click sidebar 插件: %v", err)
	}
	tt.Frame()
	if s.page != PagePlugins {
		t.Fatalf("sidebar 插件 opened %q, want %q", s.page, PagePlugins)
	}

	// Default 全部 view shows updatable, installed, and uninstalled plugins together.
	for _, want := range []string{"已安装 2 个 · 未安装 1 个 · 1 个有更新", "有更新", "日常助手", "GitHub CLI", "安装", "更新", "打开", "卸载", "插件从哪里来"} {
		if !tt.HasText(want) {
			t.Errorf("全部 view missing %q; texts: %v", want, tt.Texts())
		}
	}

	// Clicking 安装 on an uninstalled plugin card triggers the market sidecar action.
	if err := tt.Click("安装"); err != nil {
		t.Fatalf("click 安装: %v", err)
	}
	until(t, tt, s, func() bool { _, a := f.got(); return len(a) == 1 })
	if _, a := f.got(); !strings.HasPrefix(a[0], marketPlugin+"|market|install:@precinct/github-cli|") {
		t.Errorf("install action = %q", a[0])
	}

	// Switching to 已安装 hides uninstalled cards while keeping installed plugins.
	s.mu.Lock()
	s.pluginFilter = 1
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("日常助手") || !tt.HasText("卸载") {
		t.Errorf("已安装 filter missing installed plugins: %v", tt.Texts())
	}
	if tt.HasText("GitHub CLI") {
		t.Errorf("已安装 filter still shows uninstalled plugin: %v", tt.Texts())
	}

	// Switching to 未安装 hides installed management rows while showing uninstalled cards.
	s.mu.Lock()
	s.pluginFilter = 2
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("GitHub CLI") || !tt.HasText("插件从哪里来") {
		t.Errorf("未安装 filter missing available plugins: %v", tt.Texts())
	}
	if tt.HasText("卸载") {
		t.Errorf("未安装 filter still shows installed plugin actions: %v", tt.Texts())
	}

	// Opening an installed plugin detail page and clicking its back crumb returns to PagePlugins.
	s.mu.Lock()
	s.pluginFilter = 1
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("打开"); err != nil {
		t.Fatalf("click 打开: %v", err)
	}
	tt.Frame()
	if !strings.HasPrefix(s.page, pagePlugin) {
		t.Fatalf("expected plugin detail page, got %q", s.page)
	}
	if err := tt.Click("插件"); err != nil {
		t.Fatalf("click back crumb 插件: %v", err)
	}
	tt.Frame()
	if s.page != PagePlugins {
		t.Fatalf("back crumb returned to %q, want %q", s.page, PagePlugins)
	}

	// A button in the row does its own work and leaves the page in front; the
	// rest of the row opens the plugin.
	if err := tt.Click("卸载"); err != nil {
		t.Fatalf("click 卸载: %v", err)
	}
	tt.Frame()
	if s.page != PagePlugins || !tt.HasText("确认卸载") {
		t.Fatalf("卸载 in the row: page %q, texts: %v", s.page, tt.Texts())
	}
	if err := tt.Click("不卸载"); err != nil {
		t.Fatalf("click 不卸载: %v", err)
	}
	tt.Frame()
	if err := tt.Click("· @precinct/daily · 0.1.0"); err != nil {
		t.Fatalf("click the row: %v", err)
	}
	tt.Frame()
	if s.page != pagePlugin+"@precinct/daily" {
		t.Fatalf("the row opened %q", s.page)
	}
}

package shell

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestBrowserPermission(t *testing.T) {
	req := mygo.PermissionRequest{Origin: "https://example.org:8000", Permissions: []mygo.Permission{mygo.PermissionCamera, mygo.PermissionMicrophone}}
	if got := browserPermission(req); got != "允许 https://example.org:8000 使用相机、麦克风吗？" {
		t.Fatal(got)
	}
	for _, origin := range []string{"file:///a", "about:blank", "https://user@host", "null", ""} {
		req.Origin = origin
		if browserPermission(req) != "" {
			t.Fatal(origin)
		}
	}
	req.Origin = "https://example.org"
	req.Permissions = append(req.Permissions, "unexpected")
	if browserPermission(req) != "" {
		t.Fatal("unknown permission allowed")
	}
}

func TestBrowserDesignToDraft(t *testing.T) {
	var out webInspection
	if err := json.Unmarshal([]byte(`{"width":375,"height":667,"strokes":2,"items":[{"selector":"#a","html":"<input value='private' onclick='private' id='a'>","styles":"color: blue","react":"Form > Label"},{"selector":"#b","html":"<div>hello<script>private</script></div>"}]}`), &out); err != nil {
		t.Fatal(err)
	}
	prompt, err := out.prompt("https://user:private@demo.example/page?q=private#private", "调整间距")
	if err != nil || strings.Contains(prompt, "private") {
		t.Fatal(prompt, err)
	}
	for _, want := range []string{"https://demo.example/page", "调整间距", "2 笔", "元素 2 · #b", "Form > Label", "color: blue", "<div>hello"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %s in %s", want, prompt)
		}
	}
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PickFiles = func() ([]string, error) { return nil, nil }
	input := s.designInput(v)
	if input != &v.draft {
		t.Fatal("wrong new-task draft")
	}
	previous := refocusInput
	defer func() { refocusInput = previous; delete(composerGen, input) }()
	*input = "保留已有内容"
	if err := s.stageDesign(input, prompt, []byte("test-image")); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(*input, "保留已有内容\n\n网页设计批注") || len(composerAttach[input]) != 1 {
		t.Fatal(*input, composerAttach[input])
	}
	sent, err := s.withAttachments(input, *input)
	if err != nil {
		t.Fatal(err)
	}
	_, files := splitAttachments(sent)
	if len(files) != 1 {
		t.Fatal(files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || string(data) != "test-image" {
		t.Fatal(string(data), err)
	}
	if _, err := (webInspection{Width: 200, Height: 200}).prompt("https://demo.example", ""); err == nil {
		t.Fatal("empty selection accepted")
	}
}

func TestBrowserToolNavigation(t *testing.T) {
	s := New(nil)
	p := s.profileFor("one")
	if p != s.profileFor("one") || p == s.profileFor("two") {
		t.Fatal("wrong profile sharing")
	}
	tab := &browserTab{url: "https://example.org", webTools: webTools{profile: p, preview: true, panel: "design", note: "old", drawing: true, busy: true, entries: []string{"private"}}}
	s.browserLoaded(tab)
	if len(p.History) != 0 {
		t.Fatal("preview in history")
	}
	gen := tab.generation
	tab.resetTools()
	if tab.generation == gen || tab.panel != "" || tab.note != "" || tab.busy || tab.drawing || len(tab.entries) != 0 {
		t.Fatal("stale document state")
	}
}

func TestBrowserScreenshotScale(t *testing.T) {
	var data webInspection
	if err := json.Unmarshal([]byte(`{"width":100,"height":50,"items":[{"box":[-5,10,25,15]}]}`), &data); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 200, 100))); err != nil {
		t.Fatal(err)
	}
	cropped, err := data.screenshot(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.DecodeConfig(bytes.NewReader(cropped))
	if err != nil || img.Width != 40 || img.Height != 30 {
		t.Fatal(img, err)
	}
	data.Items[0].Box[0] = 200
	if _, err := data.screenshot(b.Bytes()); err == nil {
		t.Fatal("off-screen element was attached")
	}
	data.Strokes = 1
	all, err := data.screenshot(b.Bytes())
	if err != nil || !bytes.Equal(all, b.Bytes()) {
		t.Fatal("drawing was clipped")
	}
}

func TestBrowserToolbarsFitNarrowPane(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.PickFiles = func() ([]string, error) { return nil, nil }
	tab := &browserTab{webTools: webTools{profile: s.profileFor(""), reading: true}}
	tt := ui.NewTester(func(c *ui.Context) {
		pal := useTheme(c, s.settings.Appearance)
		ui.Column(c).Width(320).Children(func() { s.webPanel(c, pal, v, tab) })
	}, 640, 480)
	for panel, labels := range map[string][]string{
		"profile":   {"配置档名称", "创建并打开"},
		"design":    {"网页批注", "点选", "画笔", "加入对话", "退出设计模式"},
		"history":   {"搜索历史记录", "关闭浏览器工具"},
		"downloads": {"下载列表 · 本次运行", "关闭浏览器工具"},
		"console":   {"控制台", "网络", "清空"},
		"size":      {"视口宽度", "视口高度", "应用"},
		"find":      {"页内查找", "上一个匹配", "下一个匹配"},
	} {
		tab.panel = panel
		tt.Frame()
		tt.Frame()
		for _, label := range labels {
			r, ok := tt.Find(label)
			if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > 321 {
				t.Errorf("%s %s: %v; %v", panel, label, r, tt.Texts())
			}
		}
	}
}

func TestBrowserProfileSelection(t *testing.T) {
	s, _ := newShell(t)
	shared := s.profileFor("")
	if err := shared.AddProfile("设计"); err != nil {
		t.Fatal(err)
	}
	if err := shared.AddProfile("设计"); err == nil {
		t.Fatal("duplicate profile")
	}
	s.saveBrowser(shared)
	s.saves.pending.Wait()
	reloaded := &Shell{App: s.App}
	labels := reloaded.profileFor("").Profiles
	if len(labels) != 1 || labels[0] != "设计" {
		t.Fatal(labels)
	}
	team := tabIDBrowser("profile:" + labels[0])
	personal := tabIDBrowser("workspace")
	if browserScope("a", team) != browserScope("b", team) || browserScope("a", personal) == browserScope("b", personal) || browserScope("a", team) == browserScope("a", personal) ||
		browserScope("a", team) == browserScope("a", "web") {
		t.Fatal("incorrect profile scope")
	}
}

func TestBrowserDesignTaskSwitch(t *testing.T) {
	s, tt := newShell(t)
	v, a, b := taskDrafts(t, s, tt)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PickFiles = func() ([]string, error) { return nil, nil }
	first := s.designInput(v)
	if first != &a.input {
		t.Fatal("first task not selected")
	}
	s.openTask(v, "chat-b")
	if current := s.designInput(v); current != &b.input || current == first {
		t.Fatal("draft target did not follow task")
	}
}

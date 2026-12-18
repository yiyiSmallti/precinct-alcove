package shell

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
)

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func waitShellArtifacts(t *testing.T, tt interface{ Frame() }, s *Shell, cond func([]artifacts.Artifact) bool) []artifacts.Artifact {
	t.Helper()
	for deadline := 500; deadline > 0; deadline-- {
		list, _ := s.App.ListArtifacts()
		if cond(list) {
			return list
		}
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("artifact condition not met")
	return nil
}

func TestArtifactsAutoArchiveOnTurnEnd(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	root := t.TempDir()
	dir := filepath.Join(root, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte("# 文件报告\n\n来自文件"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "outside.md"), []byte("# 不该收录"), 0o600); err != nil {
		t.Fatal(err)
	}
	v := taskPage(t, s, dir)
	openPage(s, v, "chat-auto")
	r := &ev{sid: "chat-auto"}
	r.status(s, "running")
	r.user(s, "生成一组成果")
	reply := "看这些：\n\n```html\n<!doctype html><html><body><h1>网页</h1></body></html>\n```\n\n" +
		"```markdown\n# 说明文档\n正文\n```\n\n" +
		"```chart\n{\"type\":\"bar\",\"title\":\"数据\",\"labels\":[\"a\"],\"values\":[1]}\n```\n\n" +
		"```mermaid\ngraph TD\nA[开始] --> B[结束]\n```\n\n" +
		"```go\nignored()\n```\n"
	r.say(s, 1, 1, reply)
	r.tool(s, "w1", "write", `{"file_path":"report.md","content":"# 文件报告"}`, "ok", true)
	r.tool(s, "w2", "write", `{"file_path":"../outside.md","content":"# 不该收录"}`, "ok", true)
	tt.Frame()
	r.status(s, "idle")
	tt.Frame()

	list := waitShellArtifacts(t, tt, s, func(list []artifacts.Artifact) bool { return len(list) >= 5 })
	if len(list) != 5 {
		for _, a := range list {
			t.Logf("artifact: %s %s %s %q", a.ID, a.Kind, a.Language, a.SourceKey)
		}
		t.Fatalf("auto archive produced %d artifacts, want 5", len(list))
	}
	byKind := map[string]int{}
	var fileArtifact artifacts.Artifact
	for _, a := range list {
		byKind[a.Kind]++
		if strings.Contains(a.SourceKey, "outside") || strings.Contains(a.Title, "不该收录") {
			t.Errorf("path traversal file was archived: %+v", a)
		}
		if strings.HasPrefix(a.SourceKey, "task:chat-auto:file:") {
			fileArtifact = a
		}
	}
	if byKind[artifacts.KindHTML] != 1 || byKind[artifacts.KindMarkdown] != 2 || byKind[artifacts.KindChart] != 2 {
		t.Errorf("kind counts = %v", byKind)
	}
	if fileArtifact.ID == "" || fileArtifact.OriginalFileName != "report.md" || fileArtifact.Title != "report" {
		t.Errorf("file artifact = %+v", fileArtifact)
	}
	body, err := s.App.ArtifactVersionContent(fileArtifact.ID, 1)
	if err != nil || !strings.Contains(string(body), "来自文件") {
		t.Errorf("file artifact content = %q err=%v", body, err)
	}

	// The same assistant entry producing changed content appends a version;
	// unchanged blocks do not.
	s.mu.Lock()
	var htmlEntryKey string
	tk := v.tasks["chat-auto"]
	for _, e := range tk.session.Entries {
		if strings.Contains(e.Text, "<h1>网页</h1>") {
			htmlEntryKey = e.Key
			e.Text = strings.ReplaceAll(e.Text, "<h1>网页</h1>", "<h1>网页 v2</h1>")
		}
	}
	s.mu.Unlock()
	s.archiveTaskOutputs(v, tk)
	htmlKey := "task:chat-auto:block:" + htmlEntryKey + ":0:html"
	list = waitShellArtifacts(t, tt, s, func(list []artifacts.Artifact) bool {
		for _, a := range list {
			if a.SourceKey == htmlKey {
				return len(a.Versions) == 2
			}
		}
		return false
	})
	for _, a := range list {
		if a.SourceKey == htmlKey {
			v1, _ := s.App.ArtifactVersionContent(a.ID, 1)
			v2, _ := s.App.ArtifactVersionContent(a.ID, 2)
			if !strings.Contains(string(v1), "网页") || strings.Contains(string(v1), "v2") || !strings.Contains(string(v2), "网页 v2") {
				t.Errorf("versions = %q / %q", v1, v2)
			}
		}
	}
}

func TestArtifactsPageShowsSourceVersionsExportAndPublish(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	a, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", TaskID: "chat-1", SourceKey: "page", Title: "季度报告", Kind: artifacts.KindMarkdown, Content: []byte("# 第一版"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", TaskID: "chat-1", SourceKey: "page", Title: "季度报告", Kind: artifacts.KindMarkdown, Content: []byte("# 第二版"),
	}); err != nil {
		t.Fatal(err)
	}
	var methods []string
	s.App.Artifacts.HTTPClient = doerFunc(func(req *http.Request) (*http.Response, error) {
		methods = append(methods, req.Method+" "+req.URL.Path)
		body := ""
		switch req.Method {
		case http.MethodPost:
			body = `{"id":"g1","html_url":"https://gist.example.test/g1"}`
		case http.MethodDelete:
			body = ``
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: req}, nil
	})
	if err := s.App.SaveArtifactPublishConfig(artifacts.PublishConfig{
		Target: artifacts.TargetGist,
		Gist:   artifacts.GistConfig{APIBaseURL: "https://gist.example.test", FileName: "report.html"},
	}, "", "token-123"); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(t.TempDir(), "export.html")
	s.SaveFile = func(name string) (string, error) { return outPath, nil }
	var copied string
	s.CopyText = func(text string) { copied = text }

	s.openArtifacts()
	tt.Frame()
	until(t, tt, s, func() bool { return s.artifacts.loaded && s.artifacts.cfgLoaded })
	until(t, tt, s, func() bool { return s.artifacts.contentFor == artifactPreviewKey(a.ID, 2) })
	tt.Frame()
	for _, want := range []string{"季度报告", "Markdown", "第 2 版", "# 第二版", "当前环境不能内嵌预览", "导出单文件"} {
		if !tt.HasText(want) {
			t.Errorf("artifacts page missing %q; texts: %v", want, tt.Texts())
		}
	}

	// Switching the version shows the older source and exports that version.
	s.mu.Lock()
	s.artifacts.version = 1
	s.mu.Unlock()
	tt.Frame()
	until(t, tt, s, func() bool { return s.artifacts.contentFor == artifactPreviewKey(a.ID, 1) })
	tt.Frame()
	if !tt.HasText("# 第一版") {
		t.Errorf("version 1 source not shown; texts: %v", tt.Texts())
	}
	if err := tt.Click("导出单文件"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !s.artifacts.exportBusy && s.artifacts.exportStatus != "" })
	exported, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exported), "<h1>第一版</h1>") {
		t.Errorf("exported file = %s", exported)
	}

	// Publishing asks first, then shows a link with copy and retract actions.
	tt.Frame()
	if err := tt.Click("发布到 GitHub Gist"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.artifacts.publishAsk != "" })
	tt.Frame()
	if !tt.HasText("确认发布到「GitHub Gist」？") {
		t.Fatalf("missing publish confirmation; texts: %v", tt.Texts())
	}
	if err := tt.Click("确认发布"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !s.artifacts.publishBusy && s.artifacts.publishStatus != "" })
	tt.Frame()
	if !tt.HasText("https://gist.example.test/g1") || !tt.HasText("复制链接") {
		t.Fatalf("published link not shown; texts: %v", tt.Texts())
	}
	if err := tt.Click("复制链接"); err != nil {
		t.Fatal(err)
	}
	if copied != "https://gist.example.test/g1" {
		t.Errorf("copied = %q", copied)
	}
	if err := tt.Click("撤回"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认撤回"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		if s.artifacts.retractBusy || s.artifacts.retractStatus != "已撤回发布" {
			return false
		}
		for _, item := range s.artifacts.list {
			if item.ID == a.ID {
				_, ok := item.PublicationFor(artifacts.TargetGist)
				return !ok
			}
		}
		return false
	})
	tt.Frame()
	if strings.Join(methods, "|") != "POST /gists|DELETE /gists/g1" {
		t.Errorf("publish requests = %v", methods)
	}
	if tt.HasText("复制链接") {
		t.Errorf("publication link still shown after retract; texts: %v", tt.Texts())
	}
	// The preview unavailable hint is shown because headless has no WebView.
	if !tt.HasText("当前环境不能内嵌预览，导出单文件后可用浏览器查看。") {
		t.Errorf("missing preview hint; texts: %v", tt.Texts())
	}
}

func TestArtifactsPageDefaultTargetNone(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	if _, _, err := s.App.ArchiveArtifact(artifacts.AddInput{WorkspaceID: "w1", SourceKey: "none", Title: "页面", Kind: artifacts.KindHTML, Content: []byte("<h1>x</h1>")}); err != nil {
		t.Fatal(err)
	}
	s.openArtifacts()
	tt.Frame()
	until(t, tt, s, func() bool { return s.artifacts.loaded && s.artifacts.cfgLoaded })
	tt.Frame()
	if !tt.HasText("未配置发布目标") {
		t.Fatalf("default target should be none; texts: %v", tt.Texts())
	}
	if err := tt.Click("配置发布"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("发布设置") || !tt.HasText("成果默认只保存在本机") {
		t.Errorf("publish settings dialog not shown; texts: %v", tt.Texts())
	}
}

func TestProjectSecretsSettingsUI(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	v := taskPage(t, s, t.TempDir())
	wsID := v.ws.ID
	s.mu.Lock()
	s.page = PageSettings
	s.prefs.tab = tabOther
	s.prefs.open = map[string]bool{"other:project-secrets": true}
	s.mu.Unlock()
	tt.Frame()
	until(t, tt, s, func() bool { return s.projSecrets.loadedFor == wsID })
	tt.Frame()
	if !tt.HasText("项目密钥") || !tt.HasText("还没有项目密钥") {
		t.Fatalf("project secrets group not shown; texts: %v", tt.Texts())
	}
	clickScrolled(t, tt, "新增密钥", 900)
	tt.Frame()
	s.mu.Lock()
	if s.projSecrets.editing == nil {
		s.mu.Unlock()
		t.Fatal("new secret form did not open")
	}
	s.projSecrets.editing.name = "API_TOKEN"
	s.projSecrets.editing.literal = "ui-secret-value"
	s.projSecrets.editing.description = "界面测试"
	s.mu.Unlock()
	tt.Frame()
	clickScrolled(t, tt, "保存", 900)
	until(t, tt, s, func() bool {
		return s.projSecrets.editing == nil && len(s.projSecrets.entries) == 1 && s.projSecrets.entries[0].Name == "API_TOKEN"
	})
	tt.Frame()
	if !tt.HasText("API_TOKEN") || !tt.HasText("本机钥匙串") || !tt.HasText("界面测试") {
		t.Errorf("saved secret row missing; texts: %v", tt.Texts())
	}
	if tt.HasText("ui-secret-value") {
		t.Error("the secret value is shown in the interface")
	}
	clickScrolled(t, tt, "测试解析", 900)
	until(t, tt, s, func() bool { return !s.projSecrets.testing && s.projSecrets.testRes != nil })
	tt.Frame()
	if !tt.HasText("API_TOKEN 解析成功") {
		t.Errorf("test result missing; texts: %v", tt.Texts())
	}
	// Editing with an empty value keeps the stored secret.
	clickScrolled(t, tt, "编辑", 900)
	tt.Frame()
	s.mu.Lock()
	if s.projSecrets.editing == nil {
		s.mu.Unlock()
		t.Fatal("edit form did not open")
	}
	s.projSecrets.editing.description = "更新后的说明"
	s.mu.Unlock()
	clickScrolled(t, tt, "保存", 900)
	until(t, tt, s, func() bool {
		return s.projSecrets.editing == nil && len(s.projSecrets.entries) == 1 && s.projSecrets.entries[0].Description == "更新后的说明"
	})
	res, err := s.App.ResolveProjectSecrets(context.Background(), wsID, projectsecrets.StageRuntime, true)
	if err != nil || res.Env["API_TOKEN"] != "ui-secret-value" {
		t.Fatalf("edited secret lost its value: env=%+v err=%v", res.Env, err)
	}
	tt.Frame()
	// Deleting asks for confirmation.
	clickScrolled(t, tt, "删除", 900)
	tt.Frame()
	clickScrolled(t, tt, "确认删除", 900)
	until(t, tt, s, func() bool { return len(s.projSecrets.entries) == 0 })
	tt.Frame()
	if !tt.HasText("还没有项目密钥") {
		t.Errorf("empty state not restored; texts: %v", tt.Texts())
	}
}

func clickScrolled(t *testing.T, tt *ui.Tester, label string, height float32) {
	t.Helper()
	for range 60 {
		r, ok := tt.Find(label)
		if ok && r.H > 0 && r.Y >= 0 && r.Y+r.H <= height {
			if err := tt.Click(label); err != nil {
				t.Fatalf("click %q: %v", label, err)
			}
			return
		}
		dy := float32(160)
		if ok && r.Y < 0 {
			dy = -160
		}
		tt.Scroll(700, 400, 0, dy)
		tt.Frame()
	}
	t.Fatalf("%q does not come into view", label)
}

func TestArtifactsNavEntry(t *testing.T) {
	s, _ := newShell(t)
	foundPage, foundCmd := false, false
	for _, p := range s.recordPages() {
		if p.page == PageArtifacts {
			foundPage = true
		}
	}
	for _, c := range s.commands() {
		if c.key == "artifacts" && c.title == "成果" {
			foundCmd = true
		}
	}
	if !foundPage || !foundCmd {
		t.Errorf("artifacts entry: recordPages=%v command=%v", foundPage, foundCmd)
	}
}

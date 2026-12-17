package shell

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/development"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func exampleExtension(t *testing.T) *development.Snapshot {
	t.Helper()
	p, err := development.ReadDev("../../docs/examples/notes-plugin", pkg.Env{AlcoveVersion: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExtensionWindow(t *testing.T) {
	s, tt := newShell(t)
	p := exampleExtension(t)
	s.mu.Lock()
	s.plugins = []host.Installed{{Name: p.Name, Contributes: p.Contributions, SHA256: p.Revision}}
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("清单助手") || !tt.HasText("来源与开发") {
		t.Fatal(tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyL)
	tt.Frame()
	if !tt.HasText("前往看板") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("前往看板"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page != PageTasks {
		t.Fatal("panel command didn't navigate")
	}
}

func TestExtensionEditor(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"test.notes": "- [x] DONE abc\n"})
	p := exampleExtension(t)
	s.mu.Lock()
	s.plugins = []host.Installed{{Name: p.Name, Contributes: p.Contributions, SHA256: p.Revision}}
	lang := s.extensionLanguage("TEST.NOTES")
	s.mu.Unlock()
	tok, _ := lang.Tokenizer.Tokenize("NEXT // hi", 0, nil)
	if len(tok) != 3 || tok[0].Kind != editor.TokenKeyword || tok[2].Kind != editor.TokenComment {
		t.Fatal(tok)
	}
	openTreeFile(t, tt, "test.notes")
	until(t, tt, s, func() bool { fp := s.previewOf(v); return fp != nil && fp.custom != nil && fp.custom.loaded })
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), ""), "已完成 1 / 1") {
		t.Fatal(tt.Texts())
	}
	for _, label := range []string{"编辑", "插入待办", "保存"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	data, err := os.ReadFile(filepath.Join(dir, "test.notes"))
	if err != nil || !strings.Contains(string(data), "NEXT") || !tt.HasText("已保存文件") {
		t.Fatal(string(data), err, tt.Texts())
	}
}

func TestExtensionDevMode(t *testing.T) {
	s, tt := newShell(t)
	dir := filepath.Join(t.TempDir(), "dev")
	if err := development.Create(dir, "dev-test"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.watchDevelopment(dir)
	if s.ext.watch != nil {
		t.Fatal("loaded without developer mode")
	}
	s.page = extensionTools
	s.PickFolder = func() (string, error) { return dir, nil }
	s.mu.Unlock()
	defer func() { s.mu.Lock(); defer s.mu.Unlock(); s.stopDevelopment() }()
	tt.Frame()
	for _, label := range []string{"开启开发者模式", "加载开发目录…"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	until(t, tt, s, func() bool { return s.ext.watch != nil && s.ext.watch.pending != nil })
	tt.Frame()
	if !tt.HasText("开发者模式 · 插件已暂停，请检查或重新同意") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("同意并加载"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	file := filepath.Join(dir, "package.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	change := func(old, new string) {
		t.Helper()
		data = []byte(strings.ReplaceAll(string(data), old, new))
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(cond func(*devWatch) bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			s.mu.Lock()
			ok := cond(s.ext.watch)
			s.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("watch not refreshed")
	}
	change("我的面板\",\"items", "调试面板\",\"items")
	wait(func(w *devWatch) bool {
		return w.active != nil && w.active.Contributions.Panels[0].Title == "调试面板"
	})
	change("panel.open", "tasks.open")
	wait(func(w *devWatch) bool { return w.active == nil && w.pending != nil })
	s.mu.Lock()
	s.acceptSnapshot(s.ext.watch, nil, errors.New("broken"))
	if len(s.extensions()) > 0 || s.ext.watch.pending != nil {
		t.Fatal("invalid manifest still active")
	}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("关闭并卸载开发插件"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("开发工具") {
		t.Fatal("developer banner still visible")
	}
}

func TestExtensionSignedFolderUI(t *testing.T) {
	s, tt := newShell(t)
	dir := t.TempDir()
	archive := filepath.Join(dir, "plugin.tgz")
	if _, err := development.Pack("../../docs/examples/notes-plugin", archive, pkg.Env{AlcoveVersion: "0.1.0"}); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := sig.Sign(archive, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(archive+".sig", []byte(signature), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.App.Plugins.TrustedKeys = []ed25519.PublicKey{pub}
	s.PickFolder = func() (string, error) { return dir, nil }
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	click("来源与开发")
	click("选择本地文件夹…")
	until(t, tt, s, func() bool { return s.plan != nil || s.planErr != "" })
	if !tt.HasText("来源 · 本地文件夹 · " + dir) {
		t.Fatal(tt.Texts())
	}
	click("安装")
	until(t, tt, s, func() bool { return !s.planBusy })
	tt.Frame()
	if err = os.WriteFile(s.extensionPrefs(), []byte(`{"keep":{"a":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	click("主题 · 松林")
	click("图标 · 文稿")
	click("语言 · English")
	data, err := os.ReadFile(s.extensionPrefs() + ".bak")
	if err != nil || !strings.Contains(string(data), "keep") || !strings.Contains(string(data), "notes-helper#forest") {
		t.Fatal(string(data), err)
	}
	s.mu.Lock()
	s.ext.choices = nil
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.lastDark || s.extensionText("plugins", "插件") != "Plugins" || s.choice("icons") != "notes-helper#pages" {
		t.Fatal(s.ext.choices)
	}
}

func TestExtensionHookRPC(t *testing.T) {
	s, tt := newShell(t)
	f := withPlugin(s, "settings_page")
	s.mu.Lock()
	s.plugins[0].Contributes = &pkg.Contributions{Commands: []pkg.Command{{Named: pkg.Named{ID: "saved", Title: "保存通知"}, Action: "ui.action", Target: "page"}}, Hooks: []pkg.Hook{{Event: "editor.save.after", Command: "saved"}}}
	s.extensionEvent("editor.save.after")
	s.mu.Unlock()
	until(t, tt, s, func() bool { _, calls := f.got(); return len(calls) > 0 })
	_, calls := f.got()
	if calls[0] != `@precinct/daily|page|saved|{"event":"editor.save.after"}` {
		t.Fatal(calls)
	}
}

func TestExtensionObservation(t *testing.T) {
	x := &pkg.Contributions{Commands: []pkg.Command{{Named: pkg.Named{ID: "signal", Title: "事件"}, Action: "message", Text: "变化"}}}
	for _, event := range []string{"workspace.changed", "workspace.created", "workspace.create.after", "workspace.removed", "agent.status.changed", "editor.typography.changed"} {
		x.Hooks = append(x.Hooks, pkg.Hook{Event: event, Command: "signal"})
	}
	if err := x.Check(false, nil); err != nil {
		t.Fatal(err)
	}
	s := new(Shell)
	s.plugins = []host.Installed{{Name: "observer", Contributes: x}}
	tk := &taskView{session: &events.Session{Status: "running"}}
	s.views = map[string]*wsView{"other": {tasks: map[string]*taskView{"task": tk}}}
	step := func(font string, expected ...string) {
		t.Helper()
		s.ext.log = nil
		s.observeExtensions(s.extensions(), font)
		s.observeExtensions(s.extensions(), font)
		if len(s.ext.log) != len(expected) {
			t.Fatal(s.ext.log, expected)
		}
		for i, name := range expected {
			if !strings.Contains(s.ext.log[i], " "+name+" signal") {
				t.Fatal(s.ext.log)
			}
		}
	}
	step("one", "workspace.changed")
	step("one")
	s.workspaces = []workspace.Workspace{{ID: "first"}}
	s.curWS = "first"
	step("one", "workspace.changed", "workspace.created", "workspace.create.after")
	tk.session.Status = "done"
	step("two", "editor.typography.changed", "agent.status.changed")
	s.workspaces = nil
	step("two", "workspace.removed")
}

func TestExtensionBusyConsent(t *testing.T) {
	s, tt := newShell(t)
	answer := make(chan bool, 1)
	s.mu.Lock()
	s.planBusy = true
	s.planAnswer = answer
	s.plan = &host.Plan{Package: &pkg.Package{Name: "test-plugin", Version: "1.1.0", Alcove: &pkg.Alcove{Capabilities: []string{"browser"}}}, Replaces: &host.Installed{Name: "test-plugin", Version: "1.0.0"}}
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("权限或插件动作已变化，更新即重新授权") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	select {
	case ok := <-answer:
		if ok {
			t.Fatal("approved after cancel")
		}
	default:
		t.Fatal("bundled update stuck waiting for consent")
	}
}

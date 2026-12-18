package shell

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

// soon waits without drawing: what draws a web view needs a real window.
func soon(t *testing.T, s *Shell, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		ok := cond()
		s.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatal("never: " + what)
}

func eventLog(s *Shell, event string) (n int) {
	for _, line := range s.ext.log {
		if strings.Contains(line, " "+event+" ") {
			n++
		}
	}
	return n
}

func observer(targets ...string) host.Installed {
	x := &pkg.Contributions{Commands: []pkg.Command{{Named: pkg.Named{ID: "signal", Title: "事件"}, Action: "message", Text: "变化"}}}
	for _, event := range []string{"workspace.changed", "workspace.created", "workspace.create.after", "workspace.removed", "agent.status.changed"} {
		x.Hooks = append(x.Hooks, pkg.Hook{Event: event, Command: "signal"})
	}
	return host.Installed{Name: "observer", Targets: targets, Contributes: x}
}

// What was there when the window opened, or in a task opened from the list,
// has not just happened.
func TestExtensionColdStartIsQuiet(t *testing.T) {
	first, tt := newShell(t)
	tt.Frame()
	if _, err := first.App.CreateWorkspace(context.Background(), "旧工作区", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	s := New(first.App)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	s.plugins = []host.Installed{observer()}
	again := ui.NewTester(s.View, 1100, 760)
	again.Frame() // before anything was read
	s.Load()
	until(t, again, s, func() bool { return s.ext.listed && len(s.workspaces) > 0 })
	s.mu.Lock()
	s.plugins = []host.Installed{observer()}
	s.mu.Unlock()
	again.Frame()
	again.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ext.log) > 0 {
		t.Fatal(s.ext.log)
	}
}

func TestExtensionRemovalUndoIsQuiet(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.CreateWorkspace(context.Background(), "要移除的", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	until(t, tt, s, func() bool { return s.find(w.ID) != nil })
	s.mu.Lock()
	s.plugins = []host.Installed{observer()}
	v := &wsView{ws: *w, tasks: map[string]*taskView{}}
	s.views[w.ID] = v
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	s.ext.log = nil
	s.removeWorkspaceUndoable(v)
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	s.mu.Lock()
	if s.find(w.ID) == nil || eventLog(s, "workspace.removed")+eventLog(s, "workspace.created") > 0 {
		t.Fatal(s.ext.log)
	}
	// Let it go through, and it is told, once.
	s.removeWorkspaceUndoable(v)
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	if eventLog(s, "workspace.removed") > 0 {
		t.Fatal("told before the removal went through")
	}
	s.mu.Unlock()
	s.mu.Lock()
	s.commitUndo()
	s.mu.Unlock()
	// Not drawn meanwhile: the removal reads the installed plugins again, and
	// a frame between that and the observer's return would tell nobody.
	soon(t, s, "the removal goes through", func() bool { return s.views[w.ID] == nil && s.find(w.ID) == nil })
	s.mu.Lock()
	s.plugins = []host.Installed{observer()}
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if eventLog(s, "workspace.removed") != 1 || eventLog(s, "workspace.created") > 0 {
		t.Fatal(s.ext.log)
	}
}

// A plugin enabled for one organisation shows and runs nothing elsewhere.
func TestExtensionScopeInWindow(t *testing.T) {
	s, tt := newShell(t)
	p := exampleExtension(t)
	s.mu.Lock()
	s.plugins = []host.Installed{{Name: p.Name, Contributes: p.Contributions, SHA256: p.Revision, Targets: []string{"acme"}}}
	mine, org := workspace.Workspace{ID: "mine", Name: "我的"}, workspace.Workspace{ID: "org", Name: "组织", Owner: "acme"}
	s.workspaces, s.curWS = []workspace.Workspace{mine, org}, "mine"
	has := func() (nav, cmd bool) {
		return len(s.extensionNav()) > 0, slices.ContainsFunc(s.addExtensionCommands(nil), func(c command) bool { return c.sub == p.Name })
	}
	if nav, cmd := has(); nav || cmd || s.extensionEditor(mine.OwnerName(), "a.notes") != nil {
		t.Fatal("takes part in a personal workspace")
	}
	s.openPlugins()
	page := s.page
	s.mu.Unlock()
	tt.Frame()
	tt.Key(ui.Cmd|ui.Shift, ui.KeyL)
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != page {
		t.Fatal("its shortcut ran in a personal workspace")
	}
	s.curWS = "org"
	if nav, cmd := has(); !nav || !cmd || s.extensionEditor(org.OwnerName(), "a.notes") == nil {
		t.Fatal("missing from its own workspace")
	}
}

// A few kilobytes of nesting would indent to gigabytes.
func TestExtensionPreviewBounds(t *testing.T) {
	file := filepath.Join(t.TempDir(), "deep.json")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		"deep":  strings.Repeat("[", 9000) + strings.Repeat("]", 9000),
		"wide":  "[" + strings.Repeat(strings.Repeat("[", 400)+strings.Repeat("]", 400)+",", 200) + "1]",
		"lines": "[" + strings.Repeat("1,", 100000) + "1]",
	} {
		write(text)
		out, err := renderExtensionFile(file, "json")
		if err != nil || len(out) > maxPreviewText+1024 || !strings.HasSuffix(out, text) {
			t.Errorf("%s: %d bytes, %v", name, len(out), err)
		}
	}
	write(`{"a":["[[[\"",{}]}`)
	if out, err := renderExtensionFile(file, "json"); err != nil || !strings.Contains(out, "\n    \"[[[\\\"\"") {
		t.Error(out, err)
	}
	write(strings.Repeat("\n", maxPreviewLines+1))
	if _, err := renderExtensionFile(file, "lines"); err == nil {
		t.Error("numbered too many lines")
	}
}

func guardPlugin(onError string) host.Installed {
	return host.Installed{Name: "guard", Sidecar: "x", Targets: []string{workspace.Personal},
		Contributes: &pkg.Contributions{Hooks: []pkg.Hook{{Event: "editor.save.before", OnError: onError}}}}
}

func TestExtensionSaveHook(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "旧\n"})
	file := filepath.Join(dir, "a.txt")
	openTreeFile(t, tt, "a.txt")
	until(t, tt, s, func() bool {
		return s.previewOf(v) != nil && s.previewOf(v).path == file && s.previewOf(v).meta.Path != ""
	})
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	disk := func() string { b, _ := os.ReadFile(file); return string(b) }
	asked := make(chan mesh.PluginSaveHookRequest, 1)
	answer := make(chan func() (mesh.PluginSaveHookResponse, error), 1)
	s.mu.Lock()
	s.plugins = []host.Installed{guardPlugin("deny")}
	s.ext.saveHookCall = func(_ context.Context, req mesh.PluginSaveHookRequest) (mesh.PluginSaveHookResponse, error) {
		asked <- req
		return (<-answer)()
	}
	e := s.previewOf(v).edit
	save := func(text string) {
		e.buf.Set(text)
		s.saveFile(v, s.previewOf(v), saveAsk{})
	}
	save("新\n")
	s.mu.Unlock()
	req := <-asked
	if req.Path != "a.txt" || req.Text != "新\n" || req.WorkspaceID != v.ws.ID || disk() != "旧\n" {
		t.Fatalf("%+v, disk %q", req, disk())
	}
	// Typed while the plugin decides: what it decided on is saved, the rest
	// is not lost.
	s.mu.Lock()
	e.buf.Set("新二\n")
	s.mu.Unlock()
	answer <- func() (mesh.PluginSaveHookResponse, error) {
		return mesh.PluginSaveHookResponse{Text: "新（整理）\n"}, nil
	}
	until(t, tt, s, func() bool { return !e.saving })
	s.mu.Lock()
	if disk() != "新（整理）\n" || e.buf.String() != "新二\n" || !e.dirty() {
		t.Fatalf("disk %q, buffer %q", disk(), e.buf.String())
	}
	s.saveFile(v, s.previewOf(v), saveAsk{})
	s.mu.Unlock()
	<-asked
	answer <- func() (mesh.PluginSaveHookResponse, error) {
		return mesh.PluginSaveHookResponse{Text: "改写\n"}, nil
	}
	until(t, tt, s, func() bool { return !e.saving })
	s.mu.Lock()
	if disk() != "改写\n" || e.buf.String() != "改写\n" || e.dirty() {
		t.Fatalf("disk %q, buffer %q", disk(), e.buf.String())
	}
	for name, res := range map[string]func() (mesh.PluginSaveHookResponse, error){
		"denied": func() (mesh.PluginSaveHookResponse, error) {
			return mesh.PluginSaveHookResponse{Denied: "含密钥"}, nil
		},
		"unreachable": func() (mesh.PluginSaveHookResponse, error) {
			return mesh.PluginSaveHookResponse{}, errors.New("断了")
		},
	} {
		s.notice = ""
		save("不能存\n")
		s.mu.Unlock()
		<-asked
		answer <- res
		until(t, tt, s, func() bool { return !e.saving })
		s.mu.Lock()
		if disk() != "改写\n" || !e.dirty() || !strings.Contains(s.notice, "没有保存") {
			t.Fatalf("%s: disk %q, notice %q", name, disk(), s.notice)
		}
	}
	// One that only advises does not stand in the way when unreachable.
	s.plugins = []host.Installed{guardPlugin("")}
	save("照存\n")
	s.mu.Unlock()
	<-asked
	answer <- func() (mesh.PluginSaveHookResponse, error) {
		return mesh.PluginSaveHookResponse{}, errors.New("断了")
	}
	until(t, tt, s, func() bool { return !e.saving })
	if disk() != "照存\n" {
		t.Fatal(disk())
	}
}

// A notebook's cells show what a plugin made of them.
func TestExtensionSaveHookNotebook(t *testing.T) {
	text := `{"cells":[{"cell_type":"code","execution_count":null,"metadata":{},"outputs":[],"source":["one"]}],"metadata":{},"nbformat":4,"nbformat_minor":5}`
	nb, err := editorx.ParseNotebook(text)
	if err != nil {
		t.Fatal(err)
	}
	buf := editor.NewBuffer(text)
	e := &fileEdit{buf: buf, editExtras: editExtras{nbEdit: newNotebookEdit(nb, nil, buf)}}
	e.nbEdit.rev++
	e.nbEdit.take(e, strings.Replace(text, "one", "two", 1))
	e.buf.MarkSaved()
	e.savedEOL = e.buf.LineEnding()
	if e.nbEdit.sourceMode || e.nbEdit.nb.Cells[0].Source != "two" || e.dirty() {
		t.Fatalf("%+v", e.nbEdit)
	}
	e.nbEdit.take(e, "{")
	if !e.nbEdit.sourceMode || e.buf.String() != "{" || e.nbEdit.err == "" {
		t.Fatalf("not shown as source: %+v", e.nbEdit)
	}
}

func TestExtensionWebEditor(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"a.board": "一"})
	file := filepath.Join(dir, "a.board")
	openTreeFile(t, tt, "a.board")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file && !s.previewOf(v).starting })
	store := t.TempDir()
	if err := os.WriteFile(filepath.Join(store, "index.html"), []byte("<html></html>"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := host.Installed{Name: "board", StoreDir: store, Targets: []string{"acme"}, Contributes: &pkg.Contributions{
		Editors: []pkg.CustomEditor{{Named: pkg.Named{ID: "b", Title: "看板编辑器"}, FileMatch: pkg.FileMatch{Extensions: []string{".board"}}, Entry: "index.html"}}}}
	s.mu.Lock()
	s.plugins = []host.Installed{rec}
	if _, ed := s.webEditor(v, file); ed != nil {
		t.Fatal("an organisation's editor is given a personal file")
	}
	rec.Targets = []string{workspace.Personal}
	s.plugins = []host.Installed{rec}
	got, ed := s.webEditor(v, file)
	if ed == nil {
		t.Fatal("no editor for its own file")
	}
	fp := s.previewOf(v)
	s.beginWebEdit(v, fp, got, ed, false)
	s.mu.Unlock()
	soon(t, s, "the editor opens", func() bool { return fp.edit != nil && fp.edit.web != nil })
	s.mu.Lock()
	e := fp.edit
	sess := e.web.sess
	base := sess.Base()
	if s.webEditBase(sess.URL()) != base || s.webEditBase("https://example.org/") != "" {
		t.Fatal("the page's address is not its own")
	}
	s.mu.Unlock()
	edit := func(text string) {
		t.Helper()
		doPost(t, base+"edit?base=1", text)
	}
	edit("二")
	s.mu.Lock()
	if !e.dirty() || !s.askUnsaved(v, "other", 0) {
		t.Fatal("the page's edit is not an unsaved change")
	}
	e.next = nil
	s.ext.saveHookCall = func(_ context.Context, req mesh.PluginSaveHookRequest) (mesh.PluginSaveHookResponse, error) {
		return mesh.PluginSaveHookResponse{Text: req.Text + "！"}, nil
	}
	s.plugins = append(s.plugins, guardPlugin(""))
	saved := false
	s.saveFile(v, fp, saveAsk{then: func() { saved = true }})
	s.mu.Unlock()
	soon(t, s, "the save", func() bool { return saved })
	if b, _ := os.ReadFile(file); string(b) != "二！" {
		t.Fatalf("disk %q", b)
	}
	if doc, _ := sess.Content(); string(doc) != "二！" || sess.Dirty() {
		t.Fatalf("page has %q", doc)
	}
	// Another program writes the file: an unchanged page follows it.
	later := time.Now().Add(5 * time.Second)
	os.WriteFile(file, []byte("外面"), 0600)
	os.Chtimes(file, later, later)
	soon(t, s, "the page follows the file", func() bool { doc, _ := sess.Content(); return string(doc) == "外面" })
	s.mu.Lock()
	s.endEdit(v, fp)
	s.mu.Unlock()
	soon(t, s, "the page's server ends", func() bool { return s.webEditBase(base) == "" })
}

// Appearance work (a font to read, a file to write) is not done by a frame.
func TestExtensionAppearanceOffUI(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	store := t.TempDir()
	font := pkg.Font{Family: "Mono", Path: "mono.ttf"}
	rec := host.Installed{Name: "fonts", SHA256: "1", StoreDir: store, Contributes: &pkg.Contributions{Fonts: []pkg.Font{font}}}
	if err := os.WriteFile(filepath.Join(store, "mono.ttf"), []byte("not a font"), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.plugins = []host.Installed{rec}
	s.applyChoice(rec, "font", "fonts#Mono", &font)
	// Still holding the window's lock: nothing has been read or saved yet.
	if !s.ext.applying || s.choice("font") != "" {
		t.Fatal("chosen before the font was read")
	}
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.ext.applying })
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.choice("font") != "" || s.notice == "" {
		t.Fatal("a broken font was chosen:", s.notice)
	}
	if _, err := os.Stat(s.extensionPrefs()); err == nil {
		t.Fatal("and kept")
	}
	// A font chosen earlier draws with the usual one until it is there.
	if name := s.extensionFont(rec, font); name != "" {
		t.Fatal(name)
	}
}

// The resident host's window has the same ways in; the host does the work.
func TestExtensionHostInstallEntry(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.hostID, s.remote.activeID, s.remote.local = "desk", "desk", &localSnapshot{}
	s.PickFolder = func() (string, error) { return "", nil }
	s.page = extensionTools
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("选择本地文件夹…") || !tt.HasText("检查 Git 来源") {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	s.prepareSource("/somewhere", false)
	if !s.planBusy {
		t.Fatal("nothing was asked")
	}
	s.mu.Unlock()
	// No host answers here: that is said, and nothing is prepared locally.
	until(t, tt, s, func() bool { return !s.planBusy })
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.planErr == "" || s.plan != nil {
		t.Fatal(s.planErr)
	}
}

func TestExtensionReviewText(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.plan = &host.Plan{Source: "Git · https://example.org/b.git @ 1", Replaces: &host.Installed{Name: "guard", Version: "1.0.0", Source: host.BundledSource},
		Package: &pkg.Package{Name: "guard", Version: "1.1.0", Alcove: &pkg.Alcove{Profiles: []string{"personal"}, Contributes: guardPlugin("deny").Contributes}}}
	s.mu.Unlock()
	tt.Frame()
	text := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"来源已改变 · 原来源 " + host.BundledSource, "读取、改写或拒绝保存的文本 · 插件出错时拒绝操作", "启用范围 personal"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q not in %s", want, text)
		}
	}
}

func doPost(t *testing.T, url, body string) {
	t.Helper()
	res, err := http.Post(url, "text/plain", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatal(res.Status)
	}
}

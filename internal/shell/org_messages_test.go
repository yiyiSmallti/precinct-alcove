package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

func TestOrgWriteLines(t *testing.T) {
	if got := orgReadOnlyLine("云端任务"); got != "这个组织工作区现在只读：写入权在云端任务。" {
		t.Fatal(got)
	}
	if got := orgReadOnlyLine(""); !strings.HasPrefix(got, "这个组织工作区现在只读：") || !strings.Contains(got, "本机没有写入权") {
		t.Fatal(got)
	}
	if got := orgBlockedLine("组织策略不允许在本机运行组织工作区"); got != "组织暂不允许在本机运行：组织策略不允许在本机运行组织工作区" {
		t.Fatal(got)
	}
}

// An org workspace whose owner does not answer cannot run here: the
// conversation says so over the composer, in the one template.
func TestOrgWorkspaceConversationSaysWhy(t *testing.T) {
	s, tt := newShell(t)
	w, err := s.App.CreateWorkspace(t.Context(), "组织资料", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.App.Workspaces.SetOwner(w.ID, app.CloisterOwner); err != nil {
		t.Fatal(err)
	}
	s.Load()
	hold(tt, s, func() { s.newTask(w.ID) })
	want := orgBlockedLine("组织插件没有应答，请在插件设置里检查它是否在运行")
	until(t, tt, s, func() bool { return s.orgWrites[w.ID] != nil && s.orgWrites[w.ID].ok })
	tt.Frame()
	if !tt.HasText(want) {
		t.Fatalf("no line %q: %v", want, tt.Texts())
	}
}

func TestOrgFilesReadOnlyWhy(t *testing.T) {
	s, _ := newShell(t)
	personal, err := s.App.CreateWorkspace(t.Context(), "自己的", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.App.CreateWorkspace(t.Context(), "组织的", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.App.Workspaces.SetOwner(org.ID, app.CloisterOwner); err != nil {
		t.Fatal(err)
	}
	org, _ = s.App.Workspaces.Find(org.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	ov, pv := &wsView{ws: *org}, &wsView{ws: *personal}
	if got := s.filesWritable(ov, nil); got != orgFilesManaged() {
		t.Fatalf("file tree: %q", got)
	}
	if got := gitReadOnlyWhy(s, ov, nil); got != orgFilesManaged() {
		t.Fatalf("git: %q", got)
	}
	if s.filesWritable(pv, nil) != "" || gitReadOnlyWhy(s, pv, nil) != "" {
		t.Fatal("a personal folder is read-only")
	}
}

func TestOrgUninstallWarning(t *testing.T) {
	s, _ := newShell(t)
	for _, name := range []string{"甲项目", "乙项目"} {
		w, err := s.App.CreateWorkspace(t.Context(), name, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.App.Workspaces.SetOwner(w.ID, app.CloisterOwner); err != nil {
			t.Fatal(err)
		}
	}
	s.Load()
	s.mu.Lock()
	defer s.mu.Unlock()
	got := s.orgUninstallWarning(app.CloisterOwner)
	if !strings.HasPrefix(got, "卸载前请先在组织设置里退出组织；") || !strings.Contains(got, "甲项目") || !strings.Contains(got, "乙项目") {
		t.Fatal(got)
	}
	if s.orgUninstallWarning("@precinct/daily") != "" {
		t.Fatal("warned for another plugin")
	}
}

// Not joined, the settings have a way in: the plugin market without the
// organization plugin, its join page with it; joined, none.
func TestJoinOrganizationEntry(t *testing.T) {
	s, tt := newShell(t)
	hold(tt, s, func() { s.page, s.prefs.tab = PageSettings, tabOther })
	if !tt.HasText("要加入组织，先在插件市场安装「组织」插件。") {
		t.Fatalf("no entry: %v", tt.Texts())
	}
	boardClick(t, tt, "去插件市场")
	s.mu.Lock()
	page, filter := s.page, s.pluginFilter
	s.mu.Unlock()
	if page != PagePlugins || filter != 2 {
		t.Fatalf("went to %s (filter %d)", page, filter)
	}
	hold(tt, s, func() {
		s.plugins = []host.Installed{{Name: cloisterPluginName, Sidecar: "bin/cloister", Capabilities: []string{"settings_page"}}}
		s.page, s.prefs.tab = PageSettings, tabOther
	})
	boardClick(t, tt, "加入组织…")
	s.mu.Lock()
	page = s.page
	s.mu.Unlock()
	if page != pagePlugin+cloisterPluginName {
		t.Fatalf("went to %s", page)
	}
	dir := filepath.Join(s.App.Layout.Root, "cloister")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"server":"https://org.example.com","device_state":"approved"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	hold(tt, s, func() {
		s.refreshCloisterStateLocked()
		s.page, s.prefs.tab = PageSettings, tabOther
	})
	if tt.HasText("加入组织") || tt.HasText("加入组织…") {
		t.Fatal("joined, still offered to join")
	}
}

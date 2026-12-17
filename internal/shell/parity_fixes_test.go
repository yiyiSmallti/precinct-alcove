package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestShortcutFileProblemsSurviveOtherEdits(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("快捷键")
	path := filepath.Join(s.App.Layout.Root, "keybindings.json")
	if err := os.WriteFile(path, []byte(`{"palette":["Mod+P","Nope"],"tasks":["Mod+N"],"new":"x"}`), 0600); err != nil {
		t.Fatal(err)
	}
	click("重新读取快捷键文件")
	if !strings.Contains(s.keys.problem, "命令面板") || !strings.Contains(s.keys.problem, "新任务") {
		t.Fatalf("problems %q", s.keys.problem)
	}
	// Editing another command leaves the two bad entries' warnings in place.
	click("禁用看板 · 任务")
	if s.shortcutHint("tasks") != "" || !strings.Contains(s.keys.problem, "命令面板") || !strings.Contains(s.keys.problem, "新任务") {
		t.Fatalf("problems after other edit %q", s.keys.problem)
	}
	// Fixing the bad command itself clears its warning, not the other one's.
	s.mu.Lock()
	d, _ := shortcutByID("palette")
	err := s.keys.save(d, []chord{{ui.Cmd, ui.KeyP}})
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s.keys.problem, "命令面板") || !strings.Contains(s.keys.problem, "新任务") {
		t.Fatalf("problems after fixing one %q", s.keys.problem)
	}
}

func TestShortcutRecorderRejectsInputEditing(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("快捷键")
	click("录制命令面板")
	tt.Key(ui.Cmd, ui.KeyLeft)
	tt.Frame()
	if s.keys.recorder == nil || !tt.HasText("输入框中") {
		t.Fatalf("input editing key accepted: %v", tt.Texts())
	}
	tt.Key(ui.Alt, ui.KeyF4)
	tt.Frame()
	if s.keys.recorder == nil || !tt.HasText("Alt+F4") {
		t.Fatalf("Alt+F4 accepted: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if s.keys.recorder != nil || s.shortcutHint("palette") != keyHint("K", false) {
		t.Fatal("cancelled recording changed binding")
	}
}

func TestBoardFindShortcutIsConfigurable(t *testing.T) {
	setup := func(t *testing.T) (*Shell, *ui.Tester) {
		s, tt := newShell(t)
		v := taskPage(t, s, t.TempDir())
		openPage(s, v, "chat-find")
		s.mu.Lock()
		s.page = PageTasks
		s.mu.Unlock()
		tt.Frame()
		return s, tt
	}
	s, tt := setup(t)
	d, ok := shortcutByID("find")
	if !ok {
		t.Fatal("board search is not in the shortcut table")
	}
	s.mu.Lock()
	err := s.keys.save(d, []chord{{ui.Cmd, ui.KeyG}})
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("旧键")
	tt.Frame()
	if s.boardSearch != "" {
		t.Fatalf("old hardcoded Mod+F still acts: %q", s.boardSearch)
	}
	tt.Key(ui.Cmd, ui.KeyG)
	tt.Type("新键")
	tt.Frame()
	if s.boardSearch != "新键" {
		t.Fatalf("configured shortcut did not focus search: %q", s.boardSearch)
	}

	s2, tt2 := setup(t)
	s2.mu.Lock()
	err = s2.keys.save(d, []chord{})
	s2.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	tt2.Frame()
	tt2.Key(ui.Cmd, ui.KeyF)
	tt2.Type("x")
	tt2.Frame()
	if s2.boardSearch != "" {
		t.Fatalf("disabled board search still focused: %q", s2.boardSearch)
	}
}

func TestSettingJumpUsesUniqueRowTargets(t *testing.T) {
	for _, tc := range []struct {
		query, target string
	}{
		{"API 密钥", "model:websearch:key"},
		{"接口地址", "model:websearch:url"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			s, tt := newShell(t)
			tt.Frame()
			p, _ := credentials.ProviderOf(credentials.Custom)
			s.mu.Lock()
			s.settings.WebSearch = app.WebSearch{Kind: credentials.SearchAPIs[0].ID}
			s.form = credForm{provider: p.Name, open: true, protocol: credentials.Protocols[0].Name}
			s.page, s.prefs.tab = PageSettings, tabModel
			s.mu.Unlock()
			tt.Frame()
			if err := tt.Click("搜索设置"); err != nil {
				t.Fatal(err)
			}
			tt.Type(tc.query)
			tt.Frame()
			tt.Key(0, ui.KeyEnter)
			for range 4 {
				tt.Frame()
			}
			s.mu.Lock()
			target, y := s.finder.target, s.finder.scroll.Y
			s.mu.Unlock()
			if target != tc.target || y <= 0 {
				t.Fatalf("jump target %q scroll %v, want %q below the open form", target, y, tc.target)
			}
		})
	}
}

func TestSettingsSearchCoversLayersAndRunningRuntimes(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	v.layer.checked = true
	v.layer.info = app.LayerInfo{Eligible: true, Initialized: true}
	list := matchCommands(s.settingCommands(), "会话层")
	s.mu.Unlock()
	if len(list) == 0 || list[0].source != "setting" || !strings.Contains(list[0].title, "会话层") {
		t.Fatalf("layer setting not found: %v", list)
	}
	s.mu.Lock()
	list[0].run()
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	tab, open, target := s.prefs.tab, s.isSectionOpen("other:advanced", false), s.finder.target
	s.mu.Unlock()
	if tab != tabOther || !open || target != "layer:"+v.ws.ID {
		t.Fatalf("layer jump tab=%d open=%v target=%q", tab, open, target)
	}

	s2, tt2 := newShell(t)
	s2.mu.Lock()
	s2.page, s2.prefs.tab = PageSettings, tabOther
	s2.remote.activeID = "remote"
	s2.remote.remoteRuntimes = []alrt.Info{{Key: alrt.Key{Kind: alrt.KindIndex, Cwd: "/tmp"}, ID: "run-1"}}
	list = matchCommands(s2.settingCommands(), "正在运行的执行者")
	s2.mu.Unlock()
	if len(list) == 0 || list[0].key != "pref:执行者:agents:running" {
		t.Fatalf("running runtimes setting not found: %v", list)
	}
	s2.mu.Lock()
	list[0].run()
	s2.mu.Unlock()
	tt2.Frame()
	s2.mu.Lock()
	tab, open, target = s2.prefs.tab, s2.isSectionOpen("agents:running", false), s2.finder.target
	s2.mu.Unlock()
	if tab != tabAgents || !open || target != "agents:running" {
		t.Fatalf("runtime jump tab=%d open=%v target=%q", tab, open, target)
	}
}

func TestPaletteFileListingIsBoundedAndShared(t *testing.T) {
	dir := t.TempDir()
	for i := range 12 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.go", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, truncated, err := listFilesLimited(t.Context(), dir, 5, 100)
	if err != nil || len(files) != 5 || !truncated {
		t.Fatalf("file cap: %d %v %v", len(files), truncated, err)
	}
	files, truncated, err = listFilesLimited(t.Context(), dir, 100, 3)
	if err != nil || len(files) > 3 || !truncated {
		t.Fatalf("entry cap: %d %v %v", len(files), truncated, err)
	}
	files, truncated, err = listFilesLimited(t.Context(), dir, 100, 100)
	if err != nil || len(files) != 12 || truncated {
		t.Fatalf("complete listing marked truncated: %d %v %v", len(files), truncated, err)
	}
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	files, truncated, err = listFilesLimited(expired, dir, 100, 100)
	if !errors.Is(err, context.DeadlineExceeded) || files != nil || truncated {
		t.Fatalf("expired listing: %v %v %v", files, truncated, err)
	}

	s, _ := newShell(t)
	s.openPalette()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// A superseded query may return before the listing, but the shared walk
	// still finishes and fills the cache for the next letter.
	_, _, _ = s.palette.cache.list(ctx, dir)
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.palette.cache.mu.Lock()
		n := len(s.palette.cache.files[dir])
		s.palette.cache.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("listing did not finish after its query was cancelled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	got, partial, err := s.palette.cache.list(t.Context(), dir)
	if err != nil || len(got) != 12 || partial {
		t.Fatalf("cached listing: %d %v %v", len(got), partial, err)
	}
}

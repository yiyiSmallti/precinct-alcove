package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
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

func TestInboxHidesTerminalWaitWhenTaskHasApprovalOrQuestion(t *testing.T) {
	s := &Shell{}
	ws := workspace.Workspace{ID: "ws", Name: "项目"}
	tk := &taskView{meta: tasks.Task{ID: "chat-1", Title: "任务"}, session: events.NewSession("chat-1"), open: map[string]bool{}}
	tk.term = &termState{needsTerminal: true, why: "在终端里确认"}
	v := &wsView{ws: ws, tasks: map[string]*taskView{"chat-1": tk}}
	s.workspaces = []workspace.Workspace{ws}
	s.views = map[string]*wsView{"ws": v}
	count := func() (approvals, questions, terms int) {
		for _, e := range s.inboxEntries() {
			switch e.kind {
			case kindApproval:
				approvals++
			case kindQuestion:
				questions++
			case kindTerm:
				terms++
			}
		}
		return
	}
	v.approvals = []*approval{{req: alrt.ApprovalRequest{RequestID: "a1", SessionID: "chat-1", ToolName: "bash", Reason: "运行命令"}}}
	if a, q, tm := count(); a != 1 || q != 0 || tm != 0 {
		t.Fatalf("with approval: approvals=%d questions=%d terms=%d", a, q, tm)
	}
	v.approvals = nil
	v.questions = []*question{{req: alrt.QuestionRequest{RequestID: "q1", SessionID: "chat-1", Questions: []alrt.Question{{ID: "1", Question: "选哪个？"}}}}}
	if a, q, tm := count(); a != 0 || q != 1 || tm != 0 {
		t.Fatalf("with question: approvals=%d questions=%d terms=%d", a, q, tm)
	}
	v.questions = nil
	if a, q, tm := count(); a != 0 || q != 0 || tm != 1 {
		t.Fatalf("without ask: approvals=%d questions=%d terms=%d", a, q, tm)
	}
}

func TestPickAudioSavesBeforePreviewAndSkipsZeroVolume(t *testing.T) {
	s, _ := newShell(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "good.wav")
	wav, err := synthesizeNotificationWAV(app.NotificationSoundBeep, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var calls atomic.Int32
	s.mu.Lock()
	s.settings.Notifications.Volume = app.IntPtr(100)
	s.PickAudio = func() (string, error) { return good, nil }
	s.notifications.playSoundFn = func(sound, path string, volume int) error {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return nil
	}
	s.mu.Unlock()
	s.pickNotificationAudio()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		saved := s.notificationSettings().Sound == app.NotificationSoundCustom &&
			s.notificationSettings().CustomSoundPath == good && !s.notifications.pickingAudio
		s.mu.Unlock()
		if saved {
			break
		}
		if time.Now().After(deadline) {
			unblock()
			t.Fatal("picked file was not saved and released before preview finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		unblock()
		t.Fatal("preview did not start")
	}
	unblock()
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("preview calls = %d", calls.Load())
	}

	good2 := filepath.Join(dir, "good2.wav")
	if err := os.WriteFile(good2, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	calls.Store(0)
	s.mu.Lock()
	s.settings.Notifications.Volume = app.IntPtr(0)
	s.PickAudio = func() (string, error) { return good2, nil }
	s.notifications.playSoundFn = func(sound, path string, volume int) error {
		calls.Add(1)
		return nil
	}
	s.mu.Unlock()
	s.pickNotificationAudio()
	deadline = time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		saved := s.notificationSettings().Sound == app.NotificationSoundCustom &&
			s.notificationSettings().CustomSoundPath == good2 && !s.notifications.pickingAudio
		s.mu.Unlock()
		if saved {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("zero-volume pick was not saved")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatalf("zero volume still previewed %d times", calls.Load())
	}
}

func TestNotificationClickConnectionFailureClearsPendingTask(t *testing.T) {
	s, _ := newShell(t)
	local := newMeshNode(t, "A", "")
	s.mu.Lock()
	s.App.Mesh = local
	s.remote.pendingTaskSession = "chat-1"
	s.remote.pendingTaskDevice = "missing"
	s.mu.Unlock()
	s.SwitchToDevice("missing")
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		pending, switching := s.remote.pendingTaskSession, s.remote.switching
		s.mu.Unlock()
		if !switching && pending == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pending task stayed %q (switching=%v, notice=%q)", pending, switching, s.notice)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAutomationLinearFormChoiceAndToggle(t *testing.T) {
	s, tt := newShell(t)
	f := &autoForm{autoEditor: newAutoEditor(), bot: bots.IndexID, prompt: "看一眼"}
	f.mode, f.opts.Event, f.opts.Place, f.grace = "event", "linear.mentioned", "OPS", "45"
	f.opts.IncludeSelf = true
	in, err := s.automationInput(f)
	if err != nil || !in.Options.IncludeSelf {
		t.Fatalf("linear IncludeSelf = %v, %v", in.Options.IncludeSelf, err)
	}
	f.opts.Event = "github.comment"
	if in, err = s.automationInput(f); err != nil || in.Options.IncludeSelf {
		t.Fatalf("non-PR GitHub IncludeSelf = %v, %v", in.Options.IncludeSelf, err)
	}
	s.mu.Lock()
	f.opts.Event, f.opts.IncludeSelf = "linear.mentioned", true
	s.openAutomationsPage()
	s.autos.editing = f
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("包括我自己") {
		t.Fatalf("linear form has no include-self switch; texts=%v", tt.Texts())
	}
}

func TestRemoteSnapshotKeepsWorkspaceWithUnsavedEdits(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"a.txt": "a\n"})
	fp := editFile(t, s, tt, v, dir, "a.txt")
	put(s, fp, "a1\n")
	s.mu.Lock()
	s.hostID = "H"
	s.mu.Unlock()
	showDevice(t, s, "H", app.Settings{})
	s.mu.Lock()
	s.views[v.ws.ID] = v // the host's view of that workspace, with this edit open
	s.mu.Unlock()
	snap := remoteSnap("b1")
	s.mu.Lock()
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "H"}, snap)
	kept := s.views[v.ws.ID] == v
	notice := s.notice
	hasWS := false
	for _, w := range s.workspaces {
		if w.ID == v.ws.ID {
			hasWS = true
		}
	}
	closed := fp.edit.closed
	s.mu.Unlock()
	if !kept || !hasWS || closed || !strings.Contains(notice, "还没保存") {
		t.Fatalf("unsaved workspace: kept=%v listed=%v editClosed=%v notice=%q", kept, hasWS, closed, notice)
	}
	s.mu.Lock()
	fp.edit.buf.Undo()
	if fp.edit.dirty() {
		s.mu.Unlock()
		t.Fatal("edit still dirty after undo")
	}
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "H"}, snap)
	removed := s.views[v.ws.ID] == nil
	closed = fp.edit.closed
	s.mu.Unlock()
	if !removed || !closed {
		t.Fatalf("clean removed workspace: removed=%v editClosed=%v", removed, closed)
	}
}

func TestStopNotificationSoundPlayersEndsRunningPlayer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell player process is POSIX here")
	}
	done := make(chan error, 1)
	go func() {
		done <- runNotificationCommand(context.Background(), func(ctx context.Context) *exec.Cmd {
			return exec.CommandContext(ctx, "sh", "-c", "sleep 30")
		})
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		running := false
		activeSoundPlayers.Range(func(_, _ any) bool { running = true; return false })
		if running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("player never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopNotificationSoundPlayers()
	select {
	case err := <-done:
		if err != nil { // cut short, not unable to play
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("player kept running after quit")
	}
}

// TestNarrowPreviewKeepsEdit: beside the file tree the preview's bar drops
// what it can do without, so that 编辑 stays on screen.
func TestNarrowPreviewKeepsEdit(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 800)
	v, dir := editWS(t, s, tt, map[string]string{"one.txt": "one\n"})
	openTreeFile(t, tt, "one.txt")
	file := filepath.Join(dir, "one.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == file })
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if !s.previewOf(v).tight {
		t.Fatal("a preview beside the tree is not laid out for a narrow pane")
	}
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("编辑 is out of reach: %v", err)
	}
}

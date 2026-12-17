package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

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

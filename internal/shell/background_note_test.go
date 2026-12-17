package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// A task that is still running in the background but not back yet says so
// above its composer, and stops saying so once it is.
func TestBackgroundNote(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	meta := tasks.Task{ID: "chat-bg", Title: "后台任务", Runtime: "index"}
	s.index[v.ws.ID] = append(s.index[v.ws.ID], meta)
	s.addTask(v, meta)
	v.current = meta.ID
	s.mu.Unlock()
	const note = "任务仍在后台运行，正在重新连接：运行时尚未就绪"
	s.BackgroundNote(v.ws.ID, []string{"chat-bg"}, note)
	until(t, tt, s, func() bool { return s.daemon.notes[v.ws.ID+"/chat-bg"] == note })
	tt.Frame()
	if !tt.HasText(note) {
		t.Fatalf("missing note: %v", tt.Texts())
	}
	s.BackgroundNote(v.ws.ID, []string{"chat-bg"}, "")
	until(t, tt, s, func() bool { return len(s.daemon.notes) == 0 })
	tt.Frame()
	if tt.HasText(note) {
		t.Fatal("note stays after the task came back")
	}
}

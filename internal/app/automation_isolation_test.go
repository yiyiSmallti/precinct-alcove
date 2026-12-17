package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestAutomationGateChild is a runtime whose turns end once the gate file is
// there. It answers with the model it was started on.
func TestAutomationGateChild(t *testing.T) {
	gate := os.Getenv("ALCOVE_AUTOMATION_GATE")
	if gate == "" {
		return
	}
	in, out := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout)
	notify := func(method string, params any) {
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	}
	var model string
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage
			Method string
			Params struct{ SessionID, Model string }
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || len(msg.ID) == 0 {
			continue
		}
		var result any
		id := msg.Params.SessionID
		switch msg.Method {
		case "initialize":
			model = msg.Params.Model
			result = map[string]any{"serverInfo": map[string]string{"name": "gate", "version": "1"}}
		case "session/prompt":
			notify("session.status", map[string]string{"sessionId": id, "status": "running"})
			result = map[string]any{"messageId": "m1", "running": true}
		case "session/wait":
			for {
				if _, err := os.Stat(gate); err == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			notify("session.event", map[string]any{"sessionId": id, "event": map[string]any{"type": "assistant/message", "seq": 1, "data": map[string]any{"turn": 1, "step": 1, "message": map[string]any{"content": []any{map[string]string{"type": "text", "text": model}}}}}})
			notify("session.event", map[string]any{"sessionId": id, "event": map[string]any{"type": "turn/end", "seq": 2, "data": map[string]any{"reason": map[string]string{"kind": "completed"}}}})
			notify("session.status", map[string]string{"sessionId": id, "status": "idle"})
		}
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		if msg.Method == "shutdown" {
			os.Exit(0)
		}
	}
	os.Exit(0)
}

// A run on credential A is busy in the folder while one on the default
// credential B starts there, and the owner opens an ordinary task.
func TestAutomationRunsKeepTheirOwnModel(t *testing.T) {
	a, _ := autoTestApp(t)
	if err := a.Bridge.Start(t.Context(), "gate-"+a.Identity.ID[:8]); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(t.TempDir(), "open")
	if err = a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "gatetest", Plugin: "@precinct/test", Command: exe, Args: []string{"-test.run=^TestAutomationGateChild$"}, Env: []string{"ALCOVE_AUTOMATION_GATE=" + gate}}); err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Create("工作区", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const modelA, modelB = "deepseek-v4-pro", "deepseek-v4-flash"
	credB, err := a.Creds.Add("B", "deepseek-official", "http://127.0.0.1:9", "sk-b", modelB)
	if err != nil {
		t.Fatal(err)
	}
	credA, err := a.Creds.Add("A", "deepseek-official", "http://127.0.0.1:9", "sk-a", modelA)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = credB.ID
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	try := func(o AutomationOptions) board.Card {
		t.Helper()
		o.Runtime = "gatetest"
		c, err := a.TryAutomation(context.Background(), AutomationInput{Bot: bots.IndexID, Prompt: "读取模型", Workspace: w.ID, Options: o})
		if err != nil {
			t.Fatal(err)
		}
		awaitAuto(t, func() bool {
			p := a.autoProcess("task-auto-" + c.ID)
			return p != nil && p.Busy()
		})
		return c
	}
	slow := try(AutomationOptions{Credential: credA.ID, Model: modelA})
	other := try(AutomationOptions{})
	onA, onB := a.autoProcess("task-auto-"+slow.ID), a.autoProcess("task-auto-"+other.ID)
	if onA == onB || onA.Spec.Credential != credA.ID || onB.Spec.Credential != credB.ID {
		t.Fatalf("runs share a process: %q %q", onA.Spec.Credential, onB.Spec.Credential)
	}
	plain, err := a.OpenTaskRuntime(t.Context(), w.ID, &tasks.Task{ID: "chat-owner", Runtime: "gatetest"})
	if err != nil {
		t.Fatal(err)
	}
	if plain == onA || plain == onB || plain.Spec.Credential != credB.ID {
		t.Fatal("an ordinary task joined an automation's process")
	}
	task, _ := a.Tasks.Get(w.ID, "task-auto-"+slow.ID)
	if same, err := a.OpenTaskRuntime(t.Context(), w.ID, &task); err != nil || same != onA {
		t.Fatal("a message to the running task would open a second process", err)
	}
	if err = os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{slow.ID: modelA, other.ID: modelB} {
		awaitAuto(t, func() bool { c, _ := a.Board.Get(id); return board.Terminal(c.State) })
		if c, _ := a.Board.Get(id); c.State != board.Done || c.Note != want {
			t.Errorf("want %s: %+v", want, c)
		}
		awaitAuto(t, func() bool { return a.autoProcess("task-auto-"+id) == nil })
	}
	for _, p := range []*alrt.Process{onA, onB} {
		select {
		case <-p.Exited():
		case <-time.After(12 * time.Second):
			t.Fatal("a finished run left its process behind")
		}
	}
}

func TestAutomationCommandStaysInConfirmedFolder(t *testing.T) {
	a, now := autoTestApp(t)
	first, second := t.TempDir(), t.TempDir()
	w, err := a.Workspaces.Create("默认", first)
	if err != nil {
		t.Fatal(err)
	}
	in := AutomationInput{Workspace: w.ID, Folder: w.Dir, Cron: "0 * * * *", Options: AutomationOptions{Precheck: "echo x > ran"}}
	r := saveTestRule(t, a, in)
	if err = a.Workspaces.Move(w.ID, second); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	a.tickAuto(t.Context(), r)
	awaitAuto(t, func() bool {
		rows, _ := a.AutomationHistory(r.Bot, r.Trigger.ID, "", 5)
		return len(rows) == 1 && board.Terminal(rows[0].State) || len(rows) == 1 && strings.Contains(rows[0].Remark, "已更换")
	})
	ran := filepath.Join(second, "ran")
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("ran in the new folder without being confirmed")
	}
	if at := a.Automations()[0]; !strings.Contains(at.Problem, "重新保存") {
		t.Fatalf("the page says nothing: %q", at.Problem)
	}
	// The form still showed the old folder when it was confirmed.
	in.ID, in.Bot, in.Prompt = r.Trigger.ID, r.Bot, "检查"
	if _, err = a.SaveAutomation(in); err == nil {
		t.Fatal("saved against a folder the owner did not see")
	}
	moved, err := a.Workspaces.Find(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	in.Folder = moved.Dir
	r = saveTestRule(t, a, in)
	*now = now.Add(time.Hour)
	a.tickAuto(t.Context(), r)
	awaitAuto(t, func() bool { _, err := os.Stat(ran); return err == nil })
}

func TestAutomationRerunKeepsItsOwnSettings(t *testing.T) {
	a, now := autoTestApp(t)
	one, err := a.Workspaces.Create("甲", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	two, err := a.Workspaces.Create("乙", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	finish := func(id string) {
		t.Helper()
		if _, err := a.Board.Update(id, func(c *board.Card) error { c.State = board.Done; return nil }); err != nil {
			t.Fatal(err)
		}
		a.pumpAutoResults(t.Context())
		awaitAuto(t, func() bool {
			a.bots.auto.mu.Lock()
			defer a.bots.auto.mu.Unlock()
			_, waiting := a.bots.auto.pending[id]
			return !waiting
		})
	}
	r := saveTestRule(t, a, AutomationInput{Name: "改文件", Prompt: "在甲里改文件", Workspace: one.ID, Cron: "0 * * * *"})
	*now = now.Add(time.Hour)
	a.tickAuto(t.Context(), r)
	rows, _ := a.AutomationHistory(r.Bot, r.Trigger.ID, "", 5)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	old := rows[0].CardID
	finish(old)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	edited := AutomationInput{ID: r.Trigger.ID, Name: "别的", Prompt: "在乙里做别的", Workspace: two.ID, Cron: "0 * * * *", Options: AutomationOptions{Results: "webhook"}, ResultURL: srv.URL + "/one"}
	r = saveTestRule(t, a, edited)
	if err = a.AutomationAction(t.Context(), r.Bot, r.Trigger.ID, old, true); err != nil {
		t.Fatal(err)
	}
	rows, _ = a.AutomationHistory(r.Bot, r.Trigger.ID, "", 5)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	again := rows[0].CardID
	if again == old {
		again = rows[1].CardID
	}
	c, _ := a.Board.Get(again)
	a.bots.auto.mu.Lock()
	d := a.bots.auto.pending[again]
	a.bots.auto.mu.Unlock()
	if c.WorkspaceID != one.ID || c.Title != "改文件" || !strings.Contains(c.Body, "在甲里改文件") || d.Results == "webhook" || d.URLKey != "" {
		t.Fatalf("mixed run %+v %+v", c, d)
	}
	finish(again)

	// A run whose destination is gone is refused, not sent to the new one.
	*now = now.Add(time.Hour)
	a.tickAuto(t.Context(), r)
	rows, _ = a.AutomationHistory(r.Bot, r.Trigger.ID, "", 1)
	finish(rows[0].CardID)
	edited.ResultURL = srv.URL + "/two"
	r = saveTestRule(t, a, edited)
	if err = a.AutomationAction(t.Context(), r.Bot, r.Trigger.ID, rows[0].CardID, true); err == nil || !strings.Contains(err.Error(), "已移除") {
		t.Fatal("rerun to another destination", err)
	}
}

// Reading the history while a run is being written, for the race detector.
func TestAutomationHistoryWhileBotFinishes(t *testing.T) {
	a, now := autoTestApp(t)
	r := saveTestRule(t, a, AutomationInput{Cron: "0 * * * *"})
	*now = now.Add(time.Hour)
	a.tickAuto(t.Context(), r)
	rows, _ := a.AutomationHistory(r.Bot, r.Trigger.ID, "", 1)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	started := *now
	if _, err := a.Board.Update(rows[0].CardID, func(c *board.Card) error {
		c.State, c.Runs = board.Running, []board.Run{{Started: started}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				a.AutomationHistory(r.Bot, r.Trigger.ID, "", 5)
			}
		}
	}()
	for i := range 50 {
		if _, err := a.Board.Update(rows[0].CardID, func(c *board.Card) error {
			c.Runs[0].Ended, c.Runs[0].Result = started.Add(time.Duration(i)), board.Done
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
	close(stop)
	<-done
}

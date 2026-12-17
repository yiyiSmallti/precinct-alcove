//go:build !windows

package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/aivault"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// historyRuntime answers as a native executor: HISTORY_AGENTS maps its
// sessions to the agent's ("" when it does not tell).
type historyRuntime struct{ agents map[string]string }

func historyNote(line string) {
	if f, err := os.OpenFile(os.Getenv("HISTORY_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(line + "\n")
		f.Close()
	}
}

func (h *historyRuntime) Notify(string, json.RawMessage) {}
func (h *historyRuntime) Request(_ context.Context, method string, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	json.Unmarshal(params, &req)
	switch method {
	case "initialize":
		return map[string]any{"serverInfo": map[string]string{"name": "history", "version": "1"}, "capabilities": map[string]any{}}, nil
	case "shutdown":
		go os.Exit(0)
		return map[string]any{}, nil
	case "session/resume":
		historyNote("resume " + req.SessionID)
		return map[string]any{"sessionId": req.SessionID, "agentSessionId": h.agents[req.SessionID]}, nil
	case "session/release":
		historyNote("release " + req.SessionID)
		return map[string]any{}, nil
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method}
}

// TestHistoryRuntimeProcess is not a test: the executor the tests start.
func TestHistoryRuntimeProcess(t *testing.T) {
	if os.Getenv("HISTORY_LOG") == "" {
		t.Skip("started by TestAIHistoryNativeTask")
	}
	h := &historyRuntime{}
	json.Unmarshal([]byte(os.Getenv("HISTORY_AGENTS")), &h.agents)
	jsonrpc.New(os.Stdin, os.Stdout, h).Serve(context.Background())
	os.Exit(0)
}

// historyPrograms puts a login shell and a claude on the PATH that keeps
// running and notes how it was started in log.
func historyPrograms(t *testing.T, log string) {
	t.Helper()
	bin := t.TempDir()
	for name, text := range map[string]string{
		"login":  "#!/bin/sh\nexec /bin/sh -c \"$3\"\n",
		"claude": "#!/bin/sh\necho \"claude $*\" >> '" + log + "'\nexec sleep 60\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("SHELL", filepath.Join(bin, "login"))
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
}

// storedPage is taskPage on a project of the store's, as a runtime and a
// reload need it.
func storedPage(t *testing.T, s *Shell, dir string) *wsView {
	t.Helper()
	w, err := s.App.CreateWorkspace(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.focus(w.ID)
	return s.view(w.ID)
}

// The history finds the session of a task of the user's own claude: it is
// handed over, never started beside the task.
func TestAIHistoryNativeTask(t *testing.T) {
	setup := func(t *testing.T, told map[string]string) (*Shell, *ui.Tester, *wsView, aivault.Session, func() string) {
		t.Helper()
		log := filepath.Join(t.TempDir(), "log")
		historyPrograms(t, log)
		s, tt := newShell(t)
		t.Cleanup(s.App.Close)
		t.Cleanup(s.HangUpTerminals)
		if err := s.App.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.agents.report = &agents.Report{}
		agentsJSON, _ := json.Marshal(told)
		if err := s.App.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "claude-code-native", Title: "Claude Code（本机）", Plugin: "@precinct/test",
			Command: os.Args[0], Args: []string{"-test.run=^TestHistoryRuntimeProcess$"}, Mode: "native", ReadOnly: true,
			Env: []string{"HISTORY_LOG=" + log, "HISTORY_AGENTS=" + string(agentsJSON)}}); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		v := storedPage(t, s, dir)
		row := aivault.Session{Agent: "claude", ID: "agent-1", Dir: dir, Title: "检查库存", Updated: time.Now(), Path: filepath.Join(dir, "none.jsonl"),
			Messages: []aivault.Message{{User: true, Text: "检查库存"}, {Text: "好"}}}
		return s, tt, v, row, func() string { b, _ := os.ReadFile(log); return string(b) }
	}
	add := func(v *wsView, s *Shell, id, said string) *taskView {
		s.mu.Lock()
		defer s.mu.Unlock()
		k := s.addTask(v, tasks.Task{ID: id, Title: said, Runtime: "claude-code-native"})
		k.session.Entries = append(k.session.Entries, &events.Entry{Kind: events.User, Text: said})
		return k
	}
	resume := func(s *Shell, tt *ui.Tester, row aivault.Session) {
		s.mu.Lock()
		s.history.selected = &aivault.Hit{Session: row, Message: -1}
		s.continueHistory(row, row.Dir, viewTerminal, "")
		s.mu.Unlock()
		until(t, tt, s, func() bool { return !s.history.busy })
	}
	terminals := func(v *wsView) (out []*taskView) {
		for _, tk := range v.tasks {
			if tk.isTerminal() {
				out = append(out, tk)
			}
		}
		return out
	}

	t.Run("handed over", func(t *testing.T) {
		s, tt, v, row, log := setup(t, map[string]string{"chat-other": "agent-2", "chat-mine": "agent-1", "chat-late": "agent-3"})
		k := add(v, s, "chat-mine", "改写过的话") // told by the runtime, not by what was said
		add(v, s, "chat-other", "别的事")       // newer: asked first
		resume(s, tt, row)
		until(t, tt, s, func() bool {
			if k.err != "" || s.history.problem != "" {
				t.Fatal(k.err, s.history.problem)
			}
			return k.meta.HeldBy != "" && k.meta.HeldBy != holdPending && strings.Contains(log(), "claude ")
		})
		s.mu.Lock()
		terms := terminals(v)
		if len(terms) != 1 || len(v.tasks) != 3 || terms[0].meta.ID != k.meta.HeldBy || terms[0].meta.Terminal.Task != k.meta.ID || terms[0].meta.Terminal.View != viewTerminal {
			t.Errorf("not handed over: %d tasks, held by %q", len(v.tasks), k.meta.HeldBy)
		}
		if k.meta.AgentSession != "agent-1" || v.tasks["chat-other"].meta.AgentSession != "agent-2" || v.tasks["chat-other"].meta.HeldBy != "" {
			t.Error("the agent sessions told were not kept")
		}
		s.mu.Unlock()
		got := log()
		if i, j := strings.Index(got, "release chat-mine"), strings.Index(got, "claude --resume agent-1"); i < 0 || j < i {
			t.Fatalf("claude started before the runtime let go:\n%s", got)
		}
		// Again, while the terminal has it: that terminal, not another.
		resume(s, tt, row)
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(terminals(v)) != 1 || v.current != k.meta.HeldBy || strings.Count(log(), "claude ") != 1 {
			t.Error("started twice")
		}
		// A scan asks the runtimes that run for the sessions not told yet.
		s.mu.Unlock()
		late := add(v, s, "chat-late", "后来的事")
		s.mu.Lock()
		late.runtimeID = s.App.Runtimes.List()[0].ID
		s.mu.Unlock()
		s.learnAgentSessions(t.Context())
		s.mu.Lock()
		if late.meta.AgentSession != "agent-3" {
			t.Error("the scan did not learn a running task's session")
		}
	})

	t.Run("busy", func(t *testing.T) {
		s, tt, v, row, log := setup(t, nil)
		k := add(v, s, "chat-mine", "检查库存")
		s.mu.Lock()
		k.session.Status = "running"
		s.mu.Unlock()
		resume(s, tt, row)
		s.mu.Lock()
		if !strings.Contains(s.history.problem, "正在执行") || len(v.tasks) != 1 || k.meta.HeldBy != "" {
			t.Errorf("took a session at work: %q", s.history.problem)
		}
		// A task at work whose session is not known yet may be it as well.
		k.session.Entries[0].Text = "别的事"
		s.mu.Unlock()
		resume(s, tt, row)
		s.mu.Lock()
		defer s.mu.Unlock()
		if !strings.Contains(s.history.problem, "还不能确认") || len(v.tasks) != 1 || log() != "" {
			t.Fatalf("%q\n%s", s.history.problem, log())
		}
	})

	t.Run("not told", func(t *testing.T) {
		s, tt, v, row, log := setup(t, nil)
		k := add(v, s, "chat-mine", "检查库存")
		resume(s, tt, row)
		s.mu.Lock()
		if !strings.Contains(s.history.problem, "没有说明会话编号") || len(v.tasks) != 1 {
			t.Errorf("%q", s.history.problem)
		}
		k.session.Entries[0].Text = "别的事" // nothing speaks for it now
		s.mu.Unlock()
		resume(s, tt, row)
		until(t, tt, s, func() bool { return strings.Contains(log(), "claude --resume agent-1") })
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(terminals(v)) != 1 || k.meta.HeldBy != "" {
			t.Fatal("an outside session was not resumed on its own")
		}
	})
}

// historyScan scans home into the history and waits for it.
func historyScan(t *testing.T, s *Shell, tt *ui.Tester, home string) map[string]bool {
	t.Helper()
	s.mu.Lock()
	s.history.scanner = &aivault.Scanner{Home: home, DataDir: s.App.Layout.Root}
	s.scanHistory()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.history.busy && !s.history.searching })
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bool{}
	for _, row := range s.history.sessions {
		out[row.ID] = true
	}
	return out
}

func TestAIHistoryOwnTasksLeftOut(t *testing.T) {
	s, tt := newShell(t)
	s.agents.report = &agents.Report{}
	v := taskPage(t, s, t.TempDir())
	home := t.TempDir()
	root := filepath.Join(home, ".claude", "projects", "p")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"native", "terminal", "failed", "outside"} {
		if err := os.WriteFile(filepath.Join(root, id+".jsonl"), []byte(`{"type":"user","message":{"content":"`+id+`"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-1", Title: "a", Runtime: "claude-code-native", AgentSession: "native"})
	for id, ended := range map[string]time.Time{"terminal": time.Now(), "failed": {}} {
		s.addTask(v, tasks.Task{ID: "term-" + id, Title: id, Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: termsess.Claude, AgentSession: id, Exited: true, EndedAt: ended}})
	}
	s.mu.Unlock()
	if got := historyScan(t, s, tt, home); fmt.Sprint(got) != "map[failed:true outside:true]" {
		t.Fatal(got)
	}
}

// A program that is not installed: the record stays in the history, and
// resuming again retries in the same task.
func TestAIHistoryResumeFailed(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	historyPrograms(t, log)
	claude := filepath.Join(filepath.Dir(os.Getenv("SHELL")), "claude")
	if err := os.Rename(claude, claude+".gone"); err != nil {
		t.Fatal(err)
	}
	s, tt := newShell(t)
	t.Cleanup(s.HangUpTerminals)
	s.agents.report = &agents.Report{}
	home, dir := t.TempDir(), t.TempDir()
	root := filepath.Join(home, ".claude", "projects", "p")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf(`{"type":"user","cwd":%q,"message":{"role":"user","content":"查猫粮"}}`+"\n", dir)
	if err := os.WriteFile(filepath.Join(root, "s-1.jsonl"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	historyScan(t, s, tt, home)
	s.mu.Lock()
	row := s.history.sessions[0]
	s.continueHistory(row, dir, viewConversation, "")
	s.mu.Unlock()
	var tk *taskView
	until(t, tt, s, func() bool {
		if s.history.problem != "" {
			t.Fatal(s.history.problem)
		}
		v := s.pageView()
		tk = nil
		if v != nil {
			tk = v.tasks[v.current]
		}
		// What was said is there all the same.
		return tk != nil && tk.term != nil && tk.term.missing && len(tk.session.Entries) == 1
	})
	if got := historyScan(t, s, tt, home); !got["s-1"] {
		t.Fatal("the record left the history")
	}
	if err := os.Rename(claude+".gone", claude); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.continueHistory(row, dir, viewConversation, "")
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		b, _ := os.ReadFile(log)
		return tk.term.term != nil && strings.Contains(string(b), "--resume s-1")
	})
	if n := len(s.pageView().tasks); n != 1 {
		t.Fatalf("%d tasks", n)
	}
	if historyScan(t, s, tt, home)["s-1"] {
		t.Fatal("listed beside the terminal session that has it")
	}
}

// Antigravity's chunk series shows in the conversation view.
func TestAIHistoryAntigravityChunks(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	historyPrograms(t, log)
	bin := filepath.Dir(os.Getenv("SHELL"))
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\necho \"agy $*\" >> '"+log+"'\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("ANTIGRAVITY_CLI_HOME", filepath.Join(home, ".gemini", "antigravity-cli"))
	chunks := filepath.Join(home, ".gemini/antigravity-cli/brain/conv-1/.system_generated/logs/chunks/transcript_full")
	if err := os.MkdirAll(chunks, 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(chunks, name), []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("chunk_2.jsonl", `{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","content":"<USER_REQUEST>问</USER_REQUEST>"}`)
	put("chunk_10.jsonl", `{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","content":"答"}`)
	s, tt := newShell(t)
	t.Cleanup(s.HangUpTerminals)
	s.agents.report = &agents.Report{}
	historyScan(t, s, tt, home)
	s.mu.Lock()
	s.continueHistory(s.history.sessions[0], dir, viewConversation, "")
	s.mu.Unlock()
	shown := func(want ...string) func() bool {
		return func() bool {
			if s.history.problem != "" {
				t.Fatal(s.history.problem)
			}
			v := s.pageView()
			if v == nil || v.tasks[v.current] == nil || v.tasks[v.current].term == nil || v.tasks[v.current].term.term == nil {
				return false
			}
			tk := v.tasks[v.current]
			var got []string
			for _, e := range tk.session.Entries {
				got = append(got, e.Text)
			}
			return termView(tk) == viewConversation && tk.term.ledgerReady && strings.Join(got, "|") == strings.Join(want, "|")
		}
	}
	until(t, tt, s, shown("问", "答"))
	s.mu.Lock()
	if from := s.pageView().tasks[s.pageView().current].term.ledgerFrom; from != 2 {
		t.Errorf("%d earlier entries kept from the ledger, want 2", from)
	}
	s.mu.Unlock()
	put("chunk_11.jsonl", `{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","content":"再问"}`)
	until(t, tt, s, shown("问", "答", "再问"))
}

// reload reads this device; the window may have gone to another meanwhile.
func TestReloadBehindRemote(t *testing.T) {
	s, _ := newShell(t)
	v := storedPage(t, s, t.TempDir())
	s.mu.Lock()
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "A"}, remoteSnap("a1"))
	page, views, index, settings := s.page, s.views, s.index, s.settings
	s.mu.Unlock()
	w, err := s.App.CreateWorkspace(t.Context(), "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.workspaces) != 1 || s.workspaces[0].ID != "a1" || s.page != page || s.curWS != "a1" || len(index) != len(s.index) || s.index[w.ID] != nil ||
		s.views["a1"] != views["a1"] || s.settings.SidebarGTD != settings.SidebarGTD || s.remote.activeID != "A" {
		t.Fatalf("this device's projects shown on another: %+v", s.workspaces)
	}
	s.restoreLocalLocked()
	if s.isRemote() || s.find(w.ID) == nil || s.find(v.ws.ID) == nil || s.curWS != v.ws.ID || s.views[v.ws.ID] != v || s.view(w.ID) == nil {
		t.Fatal("the project made meanwhile is missing after coming back")
	}
}

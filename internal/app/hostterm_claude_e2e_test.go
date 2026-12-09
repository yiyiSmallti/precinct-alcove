//go:build e2e && !windows

package app

// ADR 0017 第 2 期 决定 4 with Claude Code (e2e/faketerm as claude): a
// session on the resident host shows its conversation live to a window
// over the endpoint, and its permission request is answered from the
// window (first answer wins) and reaches the program as the hook's answer.
//
// Failure modes: the conversation only shows once the session ended; the
// request falls back to the terminal while a window could answer; the
// window's answer does not reach the program; the decision names the host
// instead of the device that answered.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestHostTerminalClaude(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH: the hooks need it")
	}
	work, err := os.MkdirTemp("", "hostterm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(work) })
	bin := filepath.Join(work, "bin")
	os.MkdirAll(bin, 0o755)
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "claude"), "./e2e/faketerm")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build faketerm: %v\n%s", err, out)
	}
	loginsh := filepath.Join(bin, "loginsh")
	os.WriteFile(loginsh, []byte("#!/bin/sh\n[ \"$1\" = -l ] && shift\nif [ \"$1\" = -c ]; then exec /bin/sh -c \"$2\"; fi\nexec /bin/sh\n"), 0o755)
	fake := filepath.Join(work, "fake")
	os.MkdirAll(fake, 0o755)
	t.Setenv("PATH", bin+":"+filepath.Dir(node)+":/usr/bin:/bin")
	t.Setenv("SHELL", loginsh)
	t.Setenv("FAKE_TERM_DIR", fake)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(work, "claude-home"))

	data := filepath.Join(work, "data")
	index := filepath.Join(work, "index.js")
	os.WriteFile(index, nil, 0o600)
	a, err := New(Config{DataDir: data, Node: node, IndexBin: index, Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	terms := NewHostTerminals(a)
	a.Terminals = terms
	defer terms.HangUp()
	if err := a.ServeWindows(ctx); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "ws")
	os.MkdirAll(dir, 0o755)
	w, _ := a.Workspaces.Create("项目", dir)
	rc, err := DialHost(ctx, data, make(pushes, 1024))
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	var started struct{ SessionID string }
	if err := rc.Call(ctx, mesh.MethodTerminalStart, mesh.TerminalStartRequest{WorkspaceID: w.ID, Program: "claude"}, &started); err != nil {
		t.Fatal(err)
	}
	sid := started.SessionID
	wait := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !cond(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				b, _ := os.ReadFile(filepath.Join(fake, "claude.input"))
				t.Fatalf("timed out waiting for %s (claude.input: %q)", what, b)
			}
		}
	}
	send := func(text string) {
		t.Helper()
		if err := rc.Call(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: w.ID, SessionID: sid, Text: text}, nil); err != nil {
			t.Fatal("send:", err)
		}
	}
	transcript := func() events.Snapshot {
		var res mesh.TranscriptResponse
		rc.Call(ctx, mesh.MethodTranscriptGet, mesh.TranscriptRequest{WorkspaceID: w.ID, TaskID: sid}, &res)
		return res.Snapshot
	}
	said := func(sub string) bool {
		for _, e := range transcript().Entries {
			if e.Kind == events.Assistant && strings.Contains(e.Text, sub) {
				return true
			}
		}
		return false
	}
	time.Sleep(time.Second)
	send("第一句")
	wait("the live conversation", func() bool { return said("收到：第一句") })

	// A permission request goes to the window.
	send("权限 清一下")
	var pending mesh.PendingApproval
	wait("the approval at the window", func() bool {
		var snap mesh.Snapshot
		rc.Call(ctx, mesh.MethodSnapshot, nil, &snap)
		for _, p := range snap.PendingApprovals {
			if p.Request.SessionID == sid {
				pending = p
				return true
			}
		}
		return false
	})
	if pending.WorkspaceID != w.ID || !strings.Contains(pending.Request.Reason, "rm -rf build") {
		t.Fatalf("the approval: workspace %q reason %q", pending.WorkspaceID, pending.Request.Reason)
	}
	if err := rc.Call(ctx, mesh.MethodApprovalAnswer, mesh.ApprovalAnswerRequest{RequestID: pending.Request.RequestID, Outcome: "allowed-once"}, nil); err != nil {
		t.Fatal(err)
	}
	wait("the program's allow", func() bool {
		b, _ := os.ReadFile(filepath.Join(fake, "claude.decisions"))
		return strings.Contains(string(b), "hook=allow")
	})
	wait("the turn after the answer", func() bool { return said("收到：权限 清一下") })
	if b, _ := os.ReadFile(filepath.Join(a.TerminalDir(sid), "decisions.jsonl")); !strings.Contains(string(b), `"outcome":"allow"`) || !strings.Contains(string(b), `"answeredIn":"alcove"`) ||
		!strings.Contains(string(b), `"device":"本机窗口"`) { // the device that answered, not the host
		t.Fatalf("the decision is not kept: %s", b)
	}

	// AskUserQuestion goes to the window as a question; the pick reaches claude.
	send("提问一下")
	var q mesh.PendingQuestion
	wait("the question at the window", func() bool {
		var snap mesh.Snapshot
		rc.Call(ctx, mesh.MethodSnapshot, nil, &snap)
		for _, p := range snap.PendingQuestions {
			if p.Request.SessionID == sid {
				q = p
				return true
			}
		}
		return false
	})
	if q.WorkspaceID != w.ID || len(q.Request.Questions) == 0 {
		t.Fatalf("question %+v", q)
	}
	if err := rc.Call(ctx, mesh.MethodQuestionAnswer, mesh.QuestionAnswerRequest{RequestID: q.Request.RequestID,
		Answers: []alrt.Answer{{ID: q.Request.Questions[0].ID, Selected: []string{"蓝色"}}}}, nil); err != nil {
		t.Fatal(err)
	}
	wait("claude's answer", func() bool {
		b, _ := os.ReadFile(filepath.Join(fake, "claude.input"))
		return strings.Contains(string(b), `ANSWER {"红色还是蓝色？":"蓝色"}`)
	})
	wait("the turn after the question", func() bool { return said("收到：提问一下") })

	// Stop during a turn interrupts it; the session lives on.
	send("慢慢来")
	time.Sleep(500 * time.Millisecond)
	if err := rc.Call(ctx, mesh.MethodTaskCancel, mesh.TaskCancelRequest{WorkspaceID: w.ID, SessionID: sid}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if infos := terms.RemoteTerminalInfos(); len(infos) != 1 || !infos[0].Alive {
		t.Fatalf("stop ended the session: %+v", infos)
	}
	send("还在吗")
	wait("a turn after the stop", func() bool { return said("收到：还在吗") })

	// Removing the workspace ends its session.
	if err := a.RemoveWorkspace(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	wait("the session to end with its workspace", func() bool {
		infos := terms.RemoteTerminalInfos()
		return len(infos) == 1 && !infos[0].Alive
	})
}

// TestHostTerminalResume: a Claude session survives a restart of the
// resident host as a task to go on with: the restarted host marks it ended,
// and resuming starts claude again with --resume on the same agent session,
// whose conversation goes on.
func TestHostTerminalResume(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH: the hooks need it")
	}
	work, err := os.MkdirTemp("", "hostresume-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(work) })
	bin := filepath.Join(work, "bin")
	os.MkdirAll(bin, 0o755)
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "claude"), "./e2e/faketerm")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build faketerm: %v\n%s", err, out)
	}
	loginsh := filepath.Join(bin, "loginsh")
	os.WriteFile(loginsh, []byte("#!/bin/sh\n[ \"$1\" = -l ] && shift\nif [ \"$1\" = -c ]; then exec /bin/sh -c \"$2\"; fi\nexec /bin/sh\n"), 0o755)
	fake := filepath.Join(work, "fake")
	os.MkdirAll(fake, 0o755)
	t.Setenv("PATH", bin+":"+filepath.Dir(node)+":/usr/bin:/bin")
	t.Setenv("SHELL", loginsh)
	t.Setenv("FAKE_TERM_DIR", fake)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(work, "claude-home"))
	data := filepath.Join(work, "data")
	index := filepath.Join(work, "index.js")
	os.WriteFile(index, nil, 0o600)
	secrets := &memSecrets{m: map[string][]byte{}}
	open := func() (*App, *HostTerminals, context.CancelFunc) {
		a, err := New(Config{DataDir: data, Node: node, IndexBin: index, Secrets: secrets})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		terms := NewHostTerminals(a)
		a.Terminals = terms
		terms.Recover()
		return a, terms, cancel
	}
	wait := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !cond(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	ctx := context.Background()
	a, terms, cancel := open()
	dir := filepath.Join(work, "ws")
	os.MkdirAll(dir, 0o755)
	w, _ := a.Workspaces.Create("项目", dir)
	sid, err := terms.Start(ctx, w.ID, "claude")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if err := terms.RemoteTerminalSend(ctx, w.ID, sid, "第一句"); err != nil {
		t.Fatal(err)
	}
	said := func(terms *HostTerminals, sub string) bool {
		snap, _ := terms.RemoteTerminalSnapshot(w.ID, sid)
		for _, e := range snap.Entries {
			if e.Kind == events.Assistant && strings.Contains(e.Text, sub) {
				return true
			}
		}
		return false
	}
	wait("the first turn", func() bool { return said(terms, "收到：第一句") })
	meta, _ := a.Tasks.Get(w.ID, sid)
	agent := meta.Terminal.AgentSession
	if agent == "" {
		t.Fatal("no agent session recorded")
	}
	// The host stops (its sessions end with it) and starts again.
	terms.HangUp()
	cancel()
	a.Close()
	a, terms, cancel = open()
	defer func() { terms.HangUp(); cancel(); a.Close() }()
	if meta, _ := a.Tasks.Get(w.ID, sid); !meta.Terminal.Exited {
		t.Fatal("the restarted host shows the session running")
	}
	if err := terms.Resume(ctx, w.ID, sid); err != nil {
		t.Fatal(err)
	}
	wait("claude resumed", func() bool {
		b, _ := os.ReadFile(filepath.Join(fake, "claude.args"))
		return strings.Contains(string(b), "--resume "+agent) || strings.Contains(string(b), "--resume\n"+agent)
	})
	time.Sleep(time.Second)
	if err := terms.RemoteTerminalSend(ctx, w.ID, sid, "接着说"); err != nil {
		t.Fatal(err)
	}
	wait("the turn after resuming", func() bool { return said(terms, "收到：接着说") })
}

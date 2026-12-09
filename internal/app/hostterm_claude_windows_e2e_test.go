//go:build e2e && windows

package app

// ADR 0017 第 2 期 on Windows with Claude Code (e2e/faketerm as claude.exe):
// the session runs in the resident host's pseudo-console, its hooks reach
// the host (node, the hook socket), the conversation shows live, and a
// permission request answered from a window reaches the program.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestHostTerminalClaudeWindows(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH: the hooks need it")
	}
	work, err := os.MkdirTemp("", "hostclaude-win-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(work) })
	bin := filepath.Join(work, "bin")
	os.MkdirAll(bin, 0o755)
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "claude.exe"), "./e2e/faketerm")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build faketerm: %v\n%s", err, out)
	}
	fake := filepath.Join(work, "fake")
	os.MkdirAll(fake, 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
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
	rc, err := DialHost(ctx, data, make(pushes, 4096))
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	var started struct{ SessionID string }
	if err := rc.Call(ctx, mesh.MethodTerminalStart, mesh.TerminalStartRequest{WorkspaceID: w.ID, Program: "claude"}, &started); err != nil {
		t.Fatal(err)
	}
	sid := started.SessionID
	logs := func() string {
		var b strings.Builder
		for _, f := range []string{"claude.input", "claude.hooks", "claude.args"} {
			x, _ := os.ReadFile(filepath.Join(fake, f))
			b.WriteString(f + ": " + string(x) + "\n")
		}
		return b.String()
	}
	wait := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(45 * time.Second); !cond(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s\n%s", what, logs())
			}
		}
	}
	said := func(sub string) bool {
		snap, _ := terms.RemoteTerminalSnapshot(w.ID, sid)
		for _, e := range snap.Entries {
			if e.Kind == events.Assistant && strings.Contains(e.Text, sub) {
				return true
			}
		}
		return false
	}
	send := func(text string) {
		t.Helper()
		if err := rc.Call(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: w.ID, SessionID: sid, Text: text}, nil); err != nil {
			t.Fatalf("send: %v\n%s", err, logs())
		}
	}
	send("第一句")
	wait("the live conversation", func() bool { return said("收到：第一句") })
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
	if err := rc.Call(ctx, mesh.MethodApprovalAnswer, mesh.ApprovalAnswerRequest{RequestID: pending.Request.RequestID, Outcome: "allowed-once"}, nil); err != nil {
		t.Fatal(err)
	}
	wait("the program's allow", func() bool {
		b, _ := os.ReadFile(filepath.Join(fake, "claude.decisions"))
		return strings.Contains(string(b), "hook=allow")
	})
}

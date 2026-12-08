//go:build e2e && !windows

// End-to-end check of ADR 0014 phase 3 (手机端终端会话): a paired phone
// (AlcoveKit via alcove-mobile-probe) connects over alcove-e2ee/1 to a real
// Alcove desktop running fake claude and codex in MyGo pseudo-terminals
// (e2e/faketerm). Verifies:
//  1. Discovering live terminal sessions in remote.snapshot.
//  2. Sending messages from mobile into the TUI and receiving structured
//     conversation updates (user, tool calls + output, edit diff, reply)
//     matching remote.transcript.get.
//  3. Answering PermissionRequest confirmation cards (allow & deny) from
//     mobile, recording decisions.jsonl with the phone's device name.
//  4. Answering AskUserQuestion cards from mobile.
//  5. Stopping an in-flight turn from mobile (Esc interrupt).
//  6. Watching the raw terminal screen read-only via MyGo terminal.Mirror
//     (initial VT frame + live incremental frames decoded by AlcoveKit's
//     TerminalScreen).
//  7. Blocking mobile sends while TUI waits on the user (needsTerminal) while
//     still letting mobile inspect the raw terminal screen.
//  8. Enforcing read-only mobile permissions: can read snapshot, conversation,
//     and Mirror raw screen, but cannot send, stop, approve, or answer.
//  9. Blind relay E2EE: Mirror VT frames and terminal messages over the relay
//     expose zero plaintext to the relay.
//
// 10. Exited terminal session: mobile sees exited state and saved history.vt.
// 11. Codex terminal session: conversation view + Mirror raw screen on mobile.
//
// Writes e2e/report/terminal-mobile.md.
package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type termProbeOut struct {
	OK           bool                        `json:"ok"`
	Error        string                      `json:"error"`
	RPCCode      int                         `json:"rpcCode"`
	DeviceID     string                      `json:"deviceId"`
	SafetyNumber string                      `json:"safetyNumber"`
	PhoneID      string                      `json:"phoneId"`
	Role         string                      `json:"role"`
	Transport    struct{ Kind, Addr string } `json:"transport"`
	Tasks        map[string][]struct {
		ID         string `json:"id"`
		Title      string `json:"title"`
		Runtime    string `json:"runtime"`
		IsTerminal bool   `json:"isTerminal"`
		Program    string `json:"program"`
	} `json:"tasks"`
	TerminalSessions []struct {
		WorkspaceID   string `json:"workspaceId"`
		SessionID     string `json:"sessionId"`
		Program       string `json:"program"`
		Status        string `json:"status"`
		Alive         bool   `json:"alive"`
		Ready         bool   `json:"ready"`
		NeedsTerminal bool   `json:"needsTerminal"`
		Why           string `json:"why"`
		Unreadable    string `json:"unreadable"`
		Cols          int    `json:"cols"`
		Rows          int    `json:"rows"`
		HasHistory    bool   `json:"hasHistory"`
	} `json:"terminalSessions"`
	PendingApprovals []struct {
		RequestID string `json:"requestId"`
		SessionID string `json:"sessionId"`
		Tool      string `json:"tool"`
		Reason    string `json:"reason"`
	} `json:"pendingApprovals"`
	SessionID         string                                              `json:"sessionId"`
	RuntimeID         string                                              `json:"runtimeId"`
	Updates           int                                                 `json:"updates"`
	SawRunning        bool                                                `json:"sawRunning"`
	Cancelled         bool                                                `json:"cancelled"`
	FinishedIdle      bool                                                `json:"finishedIdle"`
	Status            string                                              `json:"status"`
	Alive             bool                                                `json:"alive"`
	NeedsTerminal     bool                                                `json:"needsTerminal"`
	Why               string                                              `json:"why"`
	Approvals         []struct{ RequestID, Tool, Reason, Outcome string } `json:"approvals"`
	ResolvedApprovals []string                                            `json:"resolvedApprovals"`
	Questions         []struct {
		RequestID string `json:"requestId"`
		Count     int    `json:"count"`
	} `json:"questions"`
	ResolvedQuestions []string   `json:"resolvedQuestions"`
	Live              []probeRow `json:"live"`
	Saved             []probeRow `json:"saved"`
	SavedFound        bool       `json:"savedFound"`
	Cols              int        `json:"cols"`
	Rows              int        `json:"rows"`
	InitialSeq        uint64     `json:"initialSeq"`
	LastSeq           uint64     `json:"lastSeq"`
	Frames            int        `json:"frames"`
	ExitedSeen        bool       `json:"exitedSeen"`
	InitialText       string     `json:"initialText"`
	FinalText         string     `json:"finalText"`
	TranscriptFound   bool       `json:"transcriptFound"`
	WatchText         string     `json:"watchText"`
	SendCode          int        `json:"sendCode"`
	CancelCode        int        `json:"cancelCode"`
	ApproveCode       int        `json:"approveCode"`
	QuestionCode      int        `json:"questionCode"`
}

func runTermProbe(ctx context.Context, bin, state string, args ...string) (termProbeOut, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"--state", state}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	var out termProbeOut
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) == 0 || json.Unmarshal([]byte(lines[len(lines)-1]), &out) != nil {
		return out, fmt.Errorf("probe %s: %v (stdout %q, stderr %q)", args[0], runErr, stdout.String(), stderr.String())
	}
	if !out.OK {
		return out, errors.New(out.Error)
	}
	return out, nil
}

func TestMobileTerminalSessions(t *testing.T) {
	bin := os.Getenv("ALCOVE_E2E_MOBILE_PROBE")
	if bin == "" {
		cand := filepath.Join("..", "mobile", "AlcoveKit", ".build", "debug", "alcove-mobile-probe")
		if _, err := os.Stat(cand); err == nil {
			bin = cand
		}
	}
	if bin == "" {
		t.Skip("set ALCOVE_E2E_MOBILE_PROBE (or run `swift build` in mobile/AlcoveKit) to run mobile terminal e2e")
	}
	bin, _ = filepath.Abs(bin)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH: terminal hooks need it")
	}

	ctx := t.Context()
	r := &report{t: t, title: "ADR 0014 第 3 期：手机端终端会话 e2e", file: "terminal-mobile.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s · 假 `claude`、`codex`（e2e/faketerm）+ 真实 AlcoveKit（alcove-mobile-probe）", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	// Build fake claude & codex binaries + login shell wrapper.
	work := shortTemp(t)
	fakeBin := filepath.Join(work, "bin")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(fakeBin, "claude"), "./faketerm")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build faketerm: %v\n%s", err, out)
	}
	exe, err := os.ReadFile(filepath.Join(fakeBin, "claude"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeBin, "codex"), exe, 0o755); err != nil {
		t.Fatal(err)
	}
	loginsh := filepath.Join(fakeBin, "loginsh")
	if err := os.WriteFile(loginsh, []byte("#!/bin/sh\n[ \"$1\" = -l ] && shift\nif [ \"$1\" = -c ]; then exec /bin/sh -c \"$2\"; fi\nexec /bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeDir := filepath.Join(work, "fake")
	if err := os.MkdirAll(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+":/usr/bin:/bin")
	t.Setenv("SHELL", loginsh)
	t.Setenv("FAKE_TERM_DIR", fakeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(work, "claude-home"))
	t.Setenv("CODEX_HOME", filepath.Join(work, "codex-home"))

	wsDir := filepath.Join(work, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Boot a real Alcove desktop core + Shell (with E2EE mesh listener).
	bootDesk := func(name, listen, relayAddr string) (*app.App, *shell.Shell, *ui.Tester, string) {
		dir := shortTemp(t)
		index := filepath.Join(dir, "index.js")
		_ = os.WriteFile(index, nil, 0o600)
		sh := shell.New(nil)
		a, err := app.New(app.Config{
			DataDir:        filepath.Join(dir, "data"),
			AlcoveVersion:  "0.1.15",
			IndexBin:       index,
			Node:           node,
			Secrets:        newMemSecrets(),
			MeshListenAddr: listen,
			Answerer:       sh,
			SidecarUI:      sh,
		})
		if err != nil {
			t.Fatal(err)
		}
		sh.App = a
		a.Terminals = sh
		a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
		a.Identity.Device = name
		if relayAddr != "" {
			st, _ := a.Settings()
			st.Remote.RelayAddr = relayAddr
			if err := a.SaveSettings(st); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			sh.HangUpTerminals()
			a.Close()
		})
		ws, err := a.Workspaces.Create("终端项目", wsDir)
		if err != nil {
			t.Fatal(err)
		}
		sh.Load()
		tt := ui.NewTester(sh.View, 1280, 860)
		tt.Frame()
		return a, sh, tt, ws.ID
	}

	desk, sh, tt, wsID := bootDesk("Studio-Mac", "127.0.0.1:0", "")

	// Open a Claude Code terminal session via the desktop sidebar "+" menu.
	openTerminal := func(programLabel string) (string, error) {
		before := map[string]bool{}
		for _, info := range sh.RemoteTerminalInfos() {
			before[info.SessionID] = true
		}
		tt.Frame()
		if err := tt.Click("新建"); err != nil {
			return "", err
		}
		tt.Frame()
		if err := tt.Click("新会话"); err != nil {
			return "", err
		}
		tt.Frame()
		if err := tt.Click(programLabel); err != nil {
			return "", err
		}
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			for _, info := range sh.RemoteTerminalInfos() {
				if !before[info.SessionID] && info.Alive && info.Ready {
					return info.SessionID, nil
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		return "", fmt.Errorf("timed out waiting for %s terminal session to become ready", programLabel)
	}

	claudeSID, err := openTerminal("Claude Code")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Pair phone and discover terminal session in snapshot.
	phoneState := filepath.Join(shortTemp(t), "phone")
	code, _, err := desk.Mesh.GeneratePairingCode(10 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	paired, err := runTermProbe(ctx, bin, phoneState, "--name", "Test iPhone", "pair", code)
	var snapOut termProbeOut
	if err == nil {
		snapOut, err = runTermProbe(ctx, bin, phoneState, "snapshot")
		if err == nil {
			foundTask := false
			for _, tk := range snapOut.Tasks[wsID] {
				if tk.ID == claudeSID && tk.IsTerminal && tk.Program == "claude" {
					foundTask = true
				}
			}
			foundLive := false
			for _, ts := range snapOut.TerminalSessions {
				if ts.SessionID == claudeSID && ts.Alive && ts.Ready && ts.Status == "idle" {
					foundLive = true
				}
			}
			if !foundTask || !foundLive {
				err = fmt.Errorf("foundTask=%v foundLive=%v sessions=%+v", foundTask, foundLive, snapOut.TerminalSessions)
			}
		}
	}
	r.step("1. 配对后手机在快照里看到终端会话与实时状态", err, fmt.Sprintf("session=%s 安全码=%s", claudeSID, paired.SafetyNumber))
	if err != nil {
		t.FailNow()
	}

	// 2. Send message from mobile, verify live conversation view updates & transcript.
	chatOut, err := runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "请运行命令并改文件")
	if err == nil {
		hasUser, hasBash, hasEdit, hasReply := false, false, false, false
		for _, row := range chatOut.Live {
			switch {
			case row.Kind == "user" && strings.Contains(row.Text, "请运行命令并改文件"):
				hasUser = true
			case row.Kind == "tool" && strings.EqualFold(row.ToolName, "Bash") && strings.Contains(row.Result, "hi from claude"):
				hasBash = true
			case row.Kind == "tool" && strings.EqualFold(row.ToolName, "Edit"):
				hasEdit = true
			case row.Kind == "assistant" && strings.Contains(row.Text, "收到：请运行命令并改文件"):
				hasReply = true
			}
		}
		readme, _ := os.ReadFile(filepath.Join(wsDir, "README.md"))
		switch {
		case !hasUser || !hasBash || !hasEdit || !hasReply:
			err = fmt.Errorf("missing entries user=%v bash=%v edit=%v reply=%v rows=%+v", hasUser, hasBash, hasEdit, hasReply, chatOut.Live)
		case !chatOut.SavedFound || !sameRows(chatOut.Live, chatOut.Saved):
			err = fmt.Errorf("saved transcript mismatch found=%v live=%v saved=%v", chatOut.SavedFound, rowsSummary(chatOut.Live), rowsSummary(chatOut.Saved))
		case !strings.Contains(string(readme), "hello from claude"):
			err = fmt.Errorf("README.md not edited: %q", string(readme))
		}
	}
	r.step("2. 手机发消息进终端会话，对话视图实时收到用户消息、命令、改文件与回复", err, rowsSummary(chatOut.Live))

	// 3a. PermissionRequest confirmation card: Allow on mobile.
	allowOut, err := runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "请执行权限操作", "--approve", "allowed-once")
	if err == nil {
		decs, _ := os.ReadFile(filepath.Join(fakeDir, "claude.decisions"))
		savedDecs, _ := termsess.Decisions(desk.TerminalDir(claudeSID))
		hasAllowRow := false
		for _, d := range savedDecs {
			if d.Outcome == "allow" && d.AnsweredIn == "alcove" && d.Device == "Test iPhone" {
				hasAllowRow = true
			}
		}
		switch {
		case len(allowOut.Approvals) != 1:
			err = fmt.Errorf("approvals=%+v", allowOut.Approvals)
		case !strings.Contains(allowOut.Approvals[0].Reason, "rm -rf build"):
			err = fmt.Errorf("approval reason missing command: %q", allowOut.Approvals[0].Reason)
		case !strings.Contains(string(decs), "hook=allow"):
			err = fmt.Errorf("fake claude did not get hook=allow: %q", string(decs))
		case len(allowOut.ResolvedApprovals) == 0:
			err = errors.New("approval resolved notification not received")
		case !hasAllowRow:
			err = fmt.Errorf("decisions.jsonl missing mobile allow row: %+v", savedDecs)
		}
	}
	r.step("3a. 终端权限请求推送到手机，点允许后 hook 收到放行并记入 decisions.jsonl", err, fmt.Sprintf("approvals=%d", len(allowOut.Approvals)))

	// 3b. PermissionRequest confirmation card: Reject on mobile.
	denyOut, err := runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "再次权限操作", "--approve", "rejected")
	if err == nil {
		decs, _ := os.ReadFile(filepath.Join(fakeDir, "claude.decisions"))
		savedDecs, _ := termsess.Decisions(desk.TerminalDir(claudeSID))
		hasDenyRow := false
		for _, d := range savedDecs {
			if d.Outcome == "deny" && d.AnsweredIn == "alcove" && d.Device == "Test iPhone" {
				hasDenyRow = true
			}
		}
		if len(denyOut.Approvals) != 1 || !strings.Contains(string(decs), "hook=deny") || !hasDenyRow {
			err = fmt.Errorf("deny mismatch approvals=%d decs=%q rows=%+v", len(denyOut.Approvals), string(decs), savedDecs)
		}
	}
	r.step("3b. 终端权限请求在手机点拒绝后 hook 收到拒绝并记入 decisions.jsonl", err, "")

	// 4. AskUserQuestion on mobile.
	qOut, err := runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "请提问", "--choice", "蓝色")
	if err == nil {
		inp, _ := os.ReadFile(filepath.Join(fakeDir, "claude.input"))
		switch {
		case len(qOut.Questions) != 1:
			err = fmt.Errorf("questions=%+v", qOut.Questions)
		case !strings.Contains(string(inp), `ANSWER {"红色还是蓝色？":"蓝色"}`):
			err = fmt.Errorf("fake claude did not receive answer: %q", string(inp))
		case len(qOut.ResolvedQuestions) == 0:
			err = errors.New("question resolved notification not received")
		}
	}
	r.step("4. 终端提问卡片在手机提交选择后原样回到 agent", err, "")

	// 5. Stop running turn from mobile (Esc interrupt).
	cancelOut, err := runTermProbe(ctx, bin, phoneState, "term-cancel", "--workspace", wsID, "--session", claudeSID, "--text", "慢一点做")
	if err == nil {
		inp, _ := os.ReadFile(filepath.Join(fakeDir, "claude.input"))
		if !cancelOut.SawRunning || !cancelOut.Cancelled || !cancelOut.FinishedIdle || !strings.Contains(string(inp), "ESC") {
			err = fmt.Errorf("cancelOut=%+v input=%q", cancelOut, string(inp))
		}
	}
	r.step("5. 手机点停止发送中断键（Esc）打断运行中的终端回合", err, "")

	// 6. Raw terminal Mirror stream over mesh E2EE (initial frame + live incremental frame).
	watchOut, err := runTermProbe(ctx, bin, phoneState, "term-watch", "--workspace", wsID, "--session", claudeSID,
		"--send", "画面同步测试", "--expect", "收到：画面同步测试")
	if err == nil {
		switch {
		case !watchOut.Alive:
			err = errors.New("expected alive terminal")
		case !strings.Contains(watchOut.InitialText, "fake claude ready") && !strings.Contains(watchOut.InitialText, "收到：请运行命令并改文件"):
			err = fmt.Errorf("initial Mirror screen missing prior content: %q", watchOut.InitialText)
		case watchOut.Frames == 0 || watchOut.LastSeq <= watchOut.InitialSeq:
			err = fmt.Errorf("expected incremental Mirror frames, got frames=%d seq=%d->%d", watchOut.Frames, watchOut.InitialSeq, watchOut.LastSeq)
		case !strings.Contains(watchOut.FinalText, "收到：画面同步测试"):
			err = fmt.Errorf("final Mirror screen missing live output: %q", watchOut.FinalText)
		}
	}
	r.step("6. 手机按需订阅 Mirror 原样画面，初始帧与实时增量帧经 mesh 加密送达", err,
		fmt.Sprintf("%dx%d · 收到 %d 帧增量", watchOut.Cols, watchOut.Rows, watchOut.Frames))

	// 7. Waiting-in-terminal (needsTerminal): composer blocked while raw terminal screen shows prompt.
	waitOut, err := runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "等待一下", "--expect-needs-terminal")
	if err == nil {
		if !waitOut.NeedsTerminal {
			err = errors.New("expected needsTerminal=true")
		} else {
			// Sending while waiting must be rejected.
			if _, sendErr := runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "不应到达"); sendErr == nil {
				err = errors.New("send succeeded while terminal waited on user")
			}
			// Raw terminal watch still shows the waiting prompt.
			if err == nil {
				w2, wErr := runTermProbe(ctx, bin, phoneState, "term-watch", "--workspace", wsID, "--session", claudeSID)
				if wErr != nil {
					err = wErr
				} else if !strings.Contains(w2.InitialText, "Press any key to continue") {
					err = fmt.Errorf("mirror missing waiting prompt: %q", w2.InitialText)
				}
			}
		}
	}
	// Unblock fake claude by switching to terminal view and typing a key on desktop.
	_ = tt.Click("切到终端视图")
	tt.Frame()
	if err == nil {
		// Re-focus desktop terminal or send key via desktop UI: open a fresh session or send newline.
		// Press Enter in the desktop UI tester to unblock `<-in` in faketerm.
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			done := false
			for _, info := range sh.RemoteTerminalInfos() {
				if info.SessionID == claudeSID && !info.NeedsTerminal && info.Status == "idle" {
					done = true
				}
			}
			if done {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = tt.Click("切到对话视图")
		tt.Frame()
	}
	r.step("7. TUI 等人操作时手机收到 needsTerminal 并拦截发消息，切到原样画面可见提示", err, "")

	// 8. Read-only phone enforcement: can read snapshot, transcript, and Mirror, cannot send/stop/approve/answer.
	if err := desk.Mesh.SetPeerRole(paired.PhoneID, mesh.RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	roOut, err := runTermProbe(ctx, bin, phoneState, "term-readonly", "--workspace", wsID, "--session", claudeSID)
	if err == nil {
		switch {
		case roOut.Role != mesh.RoleReadOnly:
			err = fmt.Errorf("role=%q, want readonly", roOut.Role)
		case !roOut.TranscriptFound:
			err = errors.New("read-only phone could not read terminal transcript")
		case !strings.Contains(roOut.WatchText, "收到：画面同步测试"):
			err = fmt.Errorf("read-only phone could not watch Mirror screen: %q", roOut.WatchText)
		case roOut.SendCode != -32041 || roOut.CancelCode != -32041 || roOut.ApproveCode != -32041 || roOut.QuestionCode != -32041:
			err = fmt.Errorf("read-only rejection codes: send=%d cancel=%d approve=%d question=%d (want -32041)",
				roOut.SendCode, roOut.CancelCode, roOut.ApproveCode, roOut.QuestionCode)
		}
	}
	r.step("8. 只读手机能看对话与原样终端画面，发消息/停止/审批/回答均被 -32041 拒绝", err, "")
	// Restore full role for exit test.
	_ = desk.Mesh.SetPeerRole(paired.PhoneID, mesh.RoleFull)

	// 9. Exited terminal session: status becomes exited and Mirror returns saved history.vt.
	exitOut, err := runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "退出", "--expect-exit")
	if err == nil {
		if exitOut.Alive {
			err = errors.New("expected alive=false after exit")
		} else {
			// Give background SaveHistory a moment to flush history.vt.
			var histOut termProbeOut
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				tt.Frame()
				histOut, err = runTermProbe(ctx, bin, phoneState, "term-watch", "--workspace", wsID, "--session", claudeSID)
				if err == nil && !histOut.Alive && strings.Contains(histOut.InitialText, "画面同步测试") {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if err == nil && (histOut.Alive || !strings.Contains(histOut.InitialText, "画面同步测试")) {
				err = fmt.Errorf("exited history watch alive=%v text=%q", histOut.Alive, histOut.InitialText)
			}
		}
	}
	r.step("9. 终端退出后手机收到已退出状态，仍可查看保存的终端最后画面（history.vt）", err, "")

	// 10. Codex terminal session on mobile.
	codexSID, err := openTerminal("Codex")
	if err == nil {
		var cOut termProbeOut
		cOut, err = runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", codexSID, "--text", "Codex手机测试")
		if err == nil {
			hasReply := false
			for _, row := range cOut.Live {
				if row.Kind == "assistant" && strings.Contains(row.Text, "收到：Codex手机测试") {
					hasReply = true
				}
			}
			if !hasReply {
				err = fmt.Errorf("codex reply missing: %+v", cOut.Live)
			}
		}
		if err == nil {
			var cw termProbeOut
			cw, err = runTermProbe(ctx, bin, phoneState, "term-watch", "--workspace", wsID, "--session", codexSID)
			if err == nil && !strings.Contains(cw.InitialText, "fake codex") && !strings.Contains(cw.InitialText, "Codex手机测试") {
				err = fmt.Errorf("codex mirror missing output: %q", cw.InitialText)
			}
		}
	}
	r.step("10. Codex 终端会话在手机端显示对话视图、可发消息并可看原样画面", err, fmt.Sprintf("session=%s", codexSID))

	// 11. Blind relay E2EE verification for Mirror VT stream & terminal message.
	relaySrv := relay.NewServer()
	var tapMu sync.Mutex
	var relayed bytes.Buffer
	relaySrv.Tap = func(_, _ string, chunk []byte) {
		tapMu.Lock()
		relayed.Write(chunk)
		tapMu.Unlock()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go relaySrv.Serve(ln)
	t.Cleanup(func() { ln.Close(); relaySrv.Close() })

	natDesk, natSh, natTT, natWS := bootDesk("NAT-Mac", "-", ln.Addr().String())
	deadline := time.Now().Add(10 * time.Second)
	for !natDesk.Mesh.RelayConnected() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	// Open a Claude Code session on the relay-only desktop.
	natTT.Frame()
	_ = natTT.Click("新建")
	natTT.Frame()
	_ = natTT.Click("新会话")
	natTT.Frame()
	_ = natTT.Click("Claude Code")
	var natSID string
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		natTT.Frame()
		for _, info := range natSh.RemoteTerminalInfos() {
			if info.Alive && info.Ready {
				natSID = info.SessionID
			}
		}
		if natSID != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	const secretToken = "TOPSECRET-MIRROR-TOKEN-9942"
	var relayDetail string
	if natSID == "" {
		err = errors.New("relay desktop terminal did not start")
	} else {
		natCode, _, cerr := natDesk.Mesh.GeneratePairingCode(10 * time.Minute)
		if cerr != nil {
			err = cerr
		} else {
			relayPhone := filepath.Join(shortTemp(t), "relay-phone")
			_, err = runTermProbe(ctx, bin, relayPhone, "--name", "Relay iPhone", "pair", natCode)
			if err == nil {
				var rw termProbeOut
				rw, err = runTermProbe(ctx, bin, relayPhone, "term-watch", "--workspace", natWS, "--session", natSID,
					"--send", secretToken, "--expect", "收到："+secretToken)
				if err == nil {
					tapMu.Lock()
					rawBytes := relayed.Bytes()
					total := len(rawBytes)
					leaked := bytes.Contains(rawBytes, []byte(secretToken)) ||
						bytes.Contains(rawBytes, []byte(base64.StdEncoding.EncodeToString([]byte(secretToken))))
					tapMu.Unlock()
					switch {
					case rw.Transport.Kind != "relay":
						err = fmt.Errorf("transport=%q, want relay", rw.Transport.Kind)
					case !strings.Contains(rw.FinalText, "收到："+secretToken):
						err = fmt.Errorf("relay mirror missing secret reply: %q", rw.FinalText)
					case total == 0:
						err = errors.New("relay forwarded 0 bytes")
					case leaked:
						err = errors.New("relay observed plaintext terminal content!")
					}
					relayDetail = fmt.Sprintf("中继转发 %d 字节，%d 帧 Mirror，零明文泄露", total, rw.Frames)
				}
			}
		}
	}
	r.step("11. 经盲转发中继收发终端消息与 Mirror VT 画面，中继全程不可见明文", err, relayDetail)
}

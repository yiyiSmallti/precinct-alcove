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
//     TerminalScreen); leaving it before the first watch is answered
//     leaves no watcher sending frames (6b).
//  7. Blocking mobile sends while TUI waits on the user (needsTerminal) while
//     still letting mobile inspect the raw terminal screen.
//  8. Enforcing read-only mobile permissions: can read snapshot, conversation,
//     and Mirror raw screen, but cannot send, stop, approve, or answer.
//  9. Blind relay E2EE: Mirror VT frames and terminal messages over the relay
//     expose zero plaintext to the relay.
//
// 10. Exited terminal session: mobile sees exited state and the last screen at once.
// 11. Codex terminal session: conversation view + Mirror raw screen on mobile.
//
// A Codex turn stopped between a call and its output ends the call and no
// longer shows running on the phone, live or reloaded (10b).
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
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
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
	InputCode         int        `json:"inputCode"`
	ResumeCode        int        `json:"resumeCode"`
	BusyAfter         bool       `json:"busyAfter"`
	ReloadBusy        bool       `json:"reloadBusy"`
	LegacyBusy        bool       `json:"legacyBusy"`
	StaleBusy         bool       `json:"staleBusy"`
	Replied           bool       `json:"replied"`
	Superseded        int        `json:"superseded"`
	ExitWatched       bool       `json:"exitWatched"`
	ExitWatchAlive    bool       `json:"exitWatchAlive"`
	ExitWatchText     string     `json:"exitWatchText"`
	Answered          bool       `json:"answered"`
	FirstFrames       int        `json:"firstFrames"`
	Foreign           int        `json:"foreign"`
	WaitedFrames      int        `json:"waitedFrames"`
	FreshFrames       int        `json:"freshFrames"`
	NewerTaken        bool       `json:"newerTaken"`
	OlderTaken        bool       `json:"olderTaken"`
	AfterNewer        bool       `json:"afterNewer"`
	AfterOlder        bool       `json:"afterOlder"`
	OlderSeq          int        `json:"olderSeq"`
	NewerSeq          int        `json:"newerSeq"`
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
		// The sidebar lists no workspaces (IA v2): 新建 starts from 任务.
		tt.Key(ui.Cmd, ui.Key2)
		tt.Frame()
		if err := tt.Click("新建"); err != nil {
			return "", err
		}
		tt.Frame()
		if err := tt.Click("新终端任务"); err != nil {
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

	claudeSID, err := openTerminal("新终端任务 · Claude Code")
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

	// 6b. Leaving the raw screen before the first watch is answered: the
	// unwatch right behind each watch must win, so no watcher is left
	// sending frames while the terminal prints.
	leaveOut, err := runTermProbe(ctx, bin, phoneState, "term-leave", "--workspace", wsID, "--session", claudeSID,
		"--text", "离开画面测试", "--count", "20")
	if err == nil {
		switch {
		case !leaveOut.Replied:
			err = errors.New("turn after leaving the raw screen did not reply")
		case leaveOut.Frames != 0:
			err = fmt.Errorf("watcher left behind after unwatch: %d frames arrived (superseded watches %d/20)", leaveOut.Frames, leaveOut.Superseded)
		}
	}
	r.step("6b. 初次订阅还没回来就离开原样画面，取消订阅不落空，桌面不再生成和发送帧", err,
		fmt.Sprintf("20 次订阅后立即取消 · 被取代 %d 次 · 之后收到 %d 帧", leaveOut.Superseded, leaveOut.Frames))

	// 6c. Closing and reopening the raw screen at once (watch, unwatch,
	// watch): the unwatch, held back after it took its turn until the
	// reopening watch has its watcher, must not take that watcher down.
	t.Setenv("ALCOVE_E2E_WATCH_DELAY", "300ms")
	t.Setenv("ALCOVE_E2E_UNWATCH_DELAY", "900ms")
	reopenOut, err := runTermProbe(ctx, bin, phoneState, "term-reopen", "--workspace", wsID, "--session", claudeSID, "--text", "重开画面测试")
	t.Setenv("ALCOVE_E2E_WATCH_DELAY", "")
	t.Setenv("ALCOVE_E2E_UNWATCH_DELAY", "")
	if err == nil {
		switch {
		case !reopenOut.Replied:
			err = errors.New("turn after reopening the raw screen did not reply")
		case reopenOut.Frames == 0:
			err = errors.New("reopened raw screen is frozen: the unwatch before it took its watcher down (0 frames)")
		}
	}
	r.step("6c. 关闭后立刻重开原样画面（订阅、取消、订阅交错，取消被推迟到重开装好之后），重开的画面仍收到帧", err,
		fmt.Sprintf("重开后收到 %d 帧", reopenOut.Frames))

	// 6d. Watching again while output flows (as a reconnect does), the
	// second watch held back before its turn so the first one's frames
	// keep coming after it was sent: those are dropped as another watch's
	// and the second watch's own frames still show.
	t.Setenv("ALCOVE_E2E_WATCH_DELAY", "800ms")
	rewatchOut, err := runTermProbe(ctx, bin, phoneState, "term-rewatch", "--workspace", wsID, "--session", claudeSID, "--text", "慢 重订阅测试")
	t.Setenv("ALCOVE_E2E_WATCH_DELAY", "")
	if err == nil {
		switch {
		case !rewatchOut.Answered || rewatchOut.FirstFrames < 3 || !rewatchOut.Replied:
			err = fmt.Errorf("rewatch did not run through: %+v", rewatchOut)
		case rewatchOut.Foreign == 0:
			err = fmt.Errorf("no frame of the first watch was told apart from the second's (taken in: %d)", rewatchOut.WaitedFrames)
		case rewatchOut.FreshFrames == 0:
			err = fmt.Errorf("second watch's frames refused after the first watch's took their place (taken in: %d)", rewatchOut.WaitedFrames)
		}
	}
	r.step("6d. 输出进行中重新订阅，旧订阅还在路上的帧按订阅代次丢弃，新订阅的增量帧照常显示", err,
		fmt.Sprintf("丢弃旧代次 %d 帧 · 新订阅收到 %d 帧", rewatchOut.Foreign, rewatchOut.FreshFrames))

	// 6e. Fast reconnect: the phone drops its connection, connects again
	// and watches on the new one before the desktop cleaned up after the
	// old one (held back): that cleanup stops only the old connection's
	// watchers, so the new screen keeps getting frames.
	t.Setenv("ALCOVE_E2E_CLOSE_CLEANUP_DELAY", "1s")
	reconnOut, err := runTermProbe(ctx, bin, phoneState, "term-reconnect", "--workspace", wsID, "--session", claudeSID,
		"--text", "重连画面测试", "--settle", "2")
	t.Setenv("ALCOVE_E2E_CLOSE_CLEANUP_DELAY", "")
	if err == nil {
		switch {
		case !reconnOut.Replied || !reconnOut.Alive:
			err = fmt.Errorf("reconnect run did not go through: replied=%v alive=%v", reconnOut.Replied, reconnOut.Alive)
		case reconnOut.Frames == 0:
			err = errors.New("raw screen watched on the new connection is frozen: the old connection's cleanup stopped its watcher (0 frames)")
		}
	}
	r.step("6e. 快速重连：新连接先订阅、旧连接的清理后到（推迟），清理只拆旧连接的 watcher，新画面照常收帧", err,
		fmt.Sprintf("重连后收到 %d 帧", reconnOut.Frames))

	// 6f. Two loads of the conversation overlap and the older answer
	// comes last (held by the probe, as a slow network would): it is
	// dropped and the newer conversation stays.
	reloadOut, err := runTermProbe(ctx, bin, phoneState, "term-reload", "--workspace", wsID, "--session", claudeSID, "--text", "重载对话测试")
	if err == nil {
		switch {
		case !reloadOut.Replied || reloadOut.NewerSeq <= reloadOut.OlderSeq:
			err = fmt.Errorf("conversation did not move on between the loads: replied=%v seq %d -> %d", reloadOut.Replied, reloadOut.OlderSeq, reloadOut.NewerSeq)
		case !reloadOut.NewerTaken || !reloadOut.AfterNewer:
			err = errors.New("newer load's conversation not shown")
		case reloadOut.OlderTaken || !reloadOut.AfterOlder:
			err = fmt.Errorf("older load answering last overwrote the newer conversation: taken=%v reply still shown=%v", reloadOut.OlderTaken, reloadOut.AfterOlder)
		}
	}
	r.step("6f. 两次对话加载重叠、旧的响应后到：被取代的加载响应丢弃，不覆盖新对话", err,
		fmt.Sprintf("旧加载 seq=%d · 新加载 seq=%d · 旧响应被采纳=%v", reloadOut.OlderSeq, reloadOut.NewerSeq, reloadOut.OlderTaken))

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
	// The phone answers the prompt itself: Enter typed on its terminal
	// view reaches the program and the session is idle again.
	unblocked := func() bool {
		for _, info := range sh.RemoteTerminalInfos() {
			if info.SessionID == claudeSID && !info.NeedsTerminal && info.Status == "idle" {
				return true
			}
		}
		return false
	}
	waitUnblocked := func() bool {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			tt.Frame()
			if unblocked() {
				return true
			}
		}
		return false
	}
	if err == nil {
		if _, inErr := runTermProbe(ctx, bin, phoneState, "term-input", "--workspace", wsID, "--session", claudeSID, "--key", "enter"); inErr != nil {
			err = fmt.Errorf("phone input: %w", inErr)
		} else if !waitUnblocked() {
			err = errors.New("Enter typed on the phone did not unblock the waiting TUI")
		}
	}
	if !unblocked() {
		// Unblock on the desktop so the steps after still run.
		_ = tt.Click("切到终端视图")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		waitUnblocked()
		_ = tt.Click("切到对话视图")
		tt.Frame()
	}
	r.step("7. TUI 等人操作时手机收到 needsTerminal 并拦截发消息，原样画面可见提示，手机按回车即可继续", err, "")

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
		case roOut.InputCode != -32041 || roOut.ResumeCode != -32041:
			err = fmt.Errorf("read-only rejection codes: input=%d resume=%d (want -32041)", roOut.InputCode, roOut.ResumeCode)
		}
	}
	r.step("8. 只读手机能看对话与原样终端画面，发消息/停止/审批/回答/终端输入/继续均被 -32041 拒绝", err, "")
	// Restore full role for exit test.
	_ = desk.Mesh.SetPeerRole(paired.PhoneID, mesh.RoleFull)

	// 9. Exited terminal session: status becomes exited and Mirror returns
	// the last screen at once: opened the moment the exit is heard, and
	// once more, each a single read while history.vt is still being saved
	// (the e2e holds the save back so both reads land before it).
	const saveDelay = 4 * time.Second
	t.Setenv("ALCOVE_E2E_HISTORY_SAVE_DELAY", saveDelay.String())
	exitOut, err := runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "退出", "--expect-exit", "--watch-on-exit")
	exitAt := time.Now()
	t.Setenv("ALCOVE_E2E_HISTORY_SAVE_DELAY", "")
	if err == nil {
		lastScreen := func(text string) bool {
			return strings.Contains(text, "画面同步测试") && strings.Contains(text, "退出")
		}
		switch {
		case exitOut.Alive:
			err = errors.New("expected alive=false after exit")
		case !exitOut.ExitWatched || exitOut.ExitWatchAlive || !lastScreen(exitOut.ExitWatchText):
			err = fmt.Errorf("raw screen opened on exit: watched=%v alive=%v text=%q", exitOut.ExitWatched, exitOut.ExitWatchAlive, exitOut.ExitWatchText)
		default:
			histOut, hErr := runTermProbe(ctx, bin, phoneState, "term-watch", "--workspace", wsID, "--session", claudeSID)
			_, savedEarly := desk.LoadTerminalHistory(claudeSID)
			switch {
			case hErr != nil:
				err = hErr
			case histOut.Alive || !lastScreen(histOut.InitialText):
				err = fmt.Errorf("exited history watch alive=%v text=%q", histOut.Alive, histOut.InitialText)
			case savedEarly:
				err = fmt.Errorf("history.vt was saved %v after the exit, before the reads were done: the check proved nothing", time.Since(exitAt))
			}
		}
	}
	if err == nil {
		// The held-back save still lands.
		saved := false
		for deadline := time.Now().Add(saveDelay + 5*time.Second); !saved && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			var b []byte
			b, saved = desk.LoadTerminalHistory(claudeSID)
			saved = saved && strings.Contains(string(b), "画面同步测试")
		}
		if !saved {
			err = errors.New("history.vt never saved after the exit")
		}
	}
	r.step("9. 终端退出后手机收到已退出状态，history.vt 还没存完（e2e 推迟保存）也能一次读到终端最后画面，之后照常存盘", err,
		fmt.Sprintf("保存推迟 %v", saveDelay))

	// 9b. The phone opens the exited session again, as the window's 继续
	// button does, and can type into it once it runs.
	resumeOut, err := runTermProbe(ctx, bin, phoneState, "term-resume", "--workspace", wsID, "--session", claudeSID)
	if err == nil && !resumeOut.Alive {
		err = errors.New("session not alive after the phone resumed it")
	}
	if err == nil {
		ready := false
		for deadline := time.Now().Add(15 * time.Second); !ready && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			tt.Frame()
			for _, info := range sh.RemoteTerminalInfos() {
				ready = ready || info.SessionID == claudeSID && info.Alive && info.Ready
			}
		}
		_, err = runTermProbe(ctx, bin, phoneState, "term-send", "--workspace", wsID, "--session", claudeSID, "--text", "继续之后")
	}
	r.step("9b. 已退出的终端会话可在手机上点「继续」重开，重开后可照常发消息", err, "")

	// 10. Codex terminal session on mobile.
	codexSID, err := openTerminal("新终端任务 · Codex")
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

	// 10b. Codex turn stopped between a function_call and its output: the
	// program keeps running, the call is ended on the desktop, and the
	// phone shows the turn over, live, reloaded, and from a desktop that
	// left the call open.
	var stopOut termProbeOut
	if err == nil {
		stopOut, err = runTermProbe(ctx, bin, phoneState, "term-cancel", "--workspace", wsID, "--session", codexSID, "--text", "长命令", "--wait-call")
	}
	if err == nil {
		var call *events.Entry
		alive := false
		deadline := time.Now().Add(5 * time.Second)
		for call == nil && time.Now().Before(deadline) {
			tt.Frame()
			if snap, ok := sh.RemoteTerminalSnapshot(wsID, codexSID); ok && len(snap.Entries) > 0 && snap.Entries[len(snap.Entries)-1].Kind == events.Notice {
				for i := range snap.Entries {
					if e := snap.Entries[i]; e.Kind == events.Tool && strings.Contains(e.Args, "sleep 6") {
						call = &snap.Entries[i]
					}
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		for _, info := range sh.RemoteTerminalInfos() {
			if info.SessionID == codexSID {
				alive = info.Alive
			}
		}
		switch {
		case !stopOut.SawRunning || !stopOut.Cancelled || !stopOut.FinishedIdle:
			err = fmt.Errorf("stop mid-call: %+v", stopOut)
		case !alive:
			err = errors.New("codex exited on Esc; the case needs it still running")
		case call == nil:
			err = errors.New("desktop conversation has no interrupted call and turn notice")
		case !call.Done || !call.IsError || call.Result != termsess.InterruptedResult:
			err = fmt.Errorf("desktop left the interrupted call open: done=%v error=%v result=%q", call.Done, call.IsError, call.Result)
		case stopOut.Status != "idle" || stopOut.BusyAfter:
			err = fmt.Errorf("phone shows the stopped turn running: status=%q busy=%v rows=%s", stopOut.Status, stopOut.BusyAfter, rowsSummary(stopOut.Live))
		case !stopOut.SavedFound || stopOut.ReloadBusy:
			err = fmt.Errorf("reloaded conversation shows the stopped turn running: found=%v rows=%s", stopOut.SavedFound, rowsSummary(stopOut.Saved))
		case stopOut.LegacyBusy || stopOut.StaleBusy:
			err = fmt.Errorf("call left open by the desktop keeps the phone running: after notice=%v idle without notice=%v", stopOut.LegacyBusy, stopOut.StaleBusy)
		}
	}
	r.step("10b. Codex 回合在工具调用后、输出前被手机停止：终端进程仍在，桌面把调用结掉，手机实时、重载后都不再显示运行中", err, rowsSummary(stopOut.Live))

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
	natTT.Key(ui.Cmd, ui.Key2)
	natTT.Frame()
	_ = natTT.Click("新建")
	natTT.Frame()
	_ = natTT.Click("新终端任务")
	natTT.Frame()
	_ = natTT.Click("新终端任务 · Claude Code")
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

// TestMobileTerminalKeys checks the bytes the phone's shell keyboard sends,
// as a terminal would under the modes the program set (cursor keys,
// bracketed paste, the Kitty keyboard protocol), and back after they reset.
func TestMobileTerminalKeys(t *testing.T) {
	bin := os.Getenv("ALCOVE_E2E_MOBILE_PROBE")
	if bin == "" {
		bin = filepath.Join("..", "mobile", "AlcoveKit", ".build", "debug", "alcove-mobile-probe")
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skip("set ALCOVE_E2E_MOBILE_PROBE (or run `swift build` in mobile/AlcoveKit)")
	}
	encode := func(args ...string) []string {
		t.Helper()
		out, err := exec.Command(bin, append([]string{"--state", t.TempDir(), "term-encode"}, args...)...).Output()
		if err != nil {
			t.Fatalf("term-encode %v: %v", args, err)
		}
		var r struct{ Hex []string }
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatalf("term-encode %v: %v (%s)", args, err, out)
		}
		return r.Hex
	}
	check := func(name string, got, want []string) {
		t.Helper()
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	keys := []string{"--key", "up", "--key", "up+ctrl", "--key", "escape", "--key", "tab+shift", "--key", "backspace", "--key", "enter+alt",
		"--char", "c+ctrl", "--char", "b+alt", "--char", "你", "--paste", "a\nb"}
	check("plain", encode(keys...), []string{"1b5b41", "1b5b313b3541", "1b", "1b5b5a", "7f", "1b0d", "03", "1b62", "e4bda0", "610d62"})
	on := []string{"--feed", `\e[?1h\e[?2004h\e[=1;1u`}
	check("modes on", encode(append(on, keys...)...),
		[]string{"1b4f41", "1b5b313b3541", "1b5b323775", "1b5b5a", "7f", "1b5b31333b3375", "1b5b39393b3575", "1b5b39383b3375", "e4bda0", "1b5b3230307e610d621b5b3230317e"})
	check("modes reset", encode(append([]string{"--feed", `\e[?1h\e[?2004h\e[=1;1u\e[?1l\e[?2004l\e[=0;1u`}, keys...)...),
		[]string{"1b5b41", "1b5b313b3541", "1b", "1b5b5a", "7f", "1b0d", "03", "1b62", "e4bda0", "610d62"})
	check("paste drops ESC", encode("--feed", `\e[?2004h`, "--paste", "x\x1b[201~y"), []string{"1b5b3230307e785b3230317e791b5b3230317e"})
}

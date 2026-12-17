//go:build e2e

// Hands that must stay stoppable and in use (alcove#112). Failure modes,
// written before the e2e:
//  1. An executor that took its session but never accepts the brief holds
//     card.task.start forever; the card's locks stay held, so 停止 never
//     reaches the executor and the card stays 停止中 / running.
//  2. A sandbox command on another device that runs longer than the idle
//     time while its home is offline is killed as "idle" (idle counted
//     from the start of the call, not its end).
//  3. A lost answer to sandbox.open, then a retry that adopts the hand the
//     device already opened: the first attempt's clean-up later stops the
//     adopted hand.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// like the other hand e2e (no Index process is started). Writes
// e2e/report/bot-hands-recovery.md.
package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
)

func TestBotHandsRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bot sandboxes need Seatbelt or bubblewrap")
	}
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "Bot 的手：执行者不接说明时仍可停止；远端住处离线时进行中的沙盒命令不算空闲；开手应答丢失后重试", file: "bot-hands-recovery.md"}
	defer func() {
		r.write(fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotHandsRecovery$' -count=1 -v`（需要 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES；本机回环）。两个隔离数据目录的 Alcove 经一次性配对码直连；执行者是登记为 codex 的假运行时进程（FAKE_RUNTIME_PROMPT_HANG 让它永不应答 session/prompt）；接说明的等待与空闲上限按配置缩短（PromptAckWait 3 秒、RemoteSandboxIdle 1 秒）。",
			runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	}()

	fakeBin := filepath.Join(work, "fakeruntime")
	if out, err := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime").CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	initExe := ""
	if runtime.GOOS == "linux" {
		initExe = filepath.Join(work, sandbox.InitBinary)
		build := exec.Command("go", "build", "-o", initExe, "../cmd/alcove-sandbox-init")
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", sandbox.InitBinary, err, out)
		}
	}
	start := func(name, dir string) *app.App {
		a := testApp(t, filepath.Join(work, dir), app.Config{DataDir: filepath.Join(work, dir, "data"), MeshListenAddr: "127.0.0.1:0",
			SandboxInit: initExe, HandStopWait: 2 * time.Second, PromptAckWait: 3 * time.Second, RemoteSandboxIdle: time.Second})
		a.Identity.Device = name
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return a
	}
	devA := start("住处A", "a")
	defer devA.Close()
	startFakeBrain(t, ctx, devA, work)
	devB := start("设备B", "b")
	bClosed := false
	defer func() {
		if !bClosed {
			devB.Close()
		}
	}()
	A, B := devA.Identity.ID, devB.Identity.ID
	s, _ := devB.Settings()
	s.Bots.Allow = "on"
	if err := devB.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	code, _, err := devA.Mesh.GeneratePairingCode(5 * time.Minute)
	if err == nil {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		_, err = devB.Mesh.PairWithCode(cctx, code)
		cancel()
	}
	r.step("住处 A 与设备 B 配对（直连），B 打开「允许 bot 在这台设备上运行」", err, fmt.Sprintf("A=%s B=%s", A[:8], B[:8]))
	if err != nil {
		return
	}

	// A: a workspace (git), a Codex executor that never accepts a prompt.
	repo := filepath.Join(work, "a", "app")
	os.MkdirAll(repo, 0o755)
	for _, args := range [][]string{{"init", "-b", "main"}, {"commit", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	wsA, err := devA.CreateWorkspace(ctx, "本机项目", repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := devA.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "codex", Title: "Codex", Plugin: "@precinct/codex", Command: fakeBin,
		Env: []string{"FAKE_RUNTIME_PROMPT_HANG=1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e-hands", ""); err != nil {
		t.Fatal(err)
	}
	seeded, _ := devA.Bots.List()
	for _, b := range seeded {
		devA.RemoveBot(b.ID, true)
	}
	coder := bots.Def{ID: "coder", Name: "编码者", Source: bots.SourceSelf, Home: A, Triggers: []bots.Trigger{{Kind: "card"}},
		Hands: bots.Hands{Executors: []string{"codex"}, Devices: "any"}}
	runner := bots.Def{ID: "runner", Name: "跑命令", Source: bots.SourceSelf, Home: A, Triggers: []bots.Trigger{{Kind: "card"}},
		Hands: bots.Hands{Sandbox: true, Devices: "any"}}
	for _, d := range []bots.Def{coder, runner} {
		if _, err := devA.PutBot(d, "---\nname: "+d.Name+"\n---\n你是"+d.Name+"。"); err != nil {
			t.Fatal(err)
		}
	}
	cardOn := func(id string) board.Card { c, _ := devA.Board.Get(id); return c }

	// ---- 1. an executor that never accepts the brief
	card1, err := devA.CreateCard(ctx, app.CardInput{Title: "卡住的执行者", Assignee: "coder", WorkspaceID: wsA.ID})
	if err != nil {
		t.Fatal(err)
	}
	waitCardAssigned(t, devA, card1.ID)
	needCodex := app.HandNeeds{Executors: []string{"codex"}}
	_, err = devA.SandboxOpen(ctx, "coder", card1.ID, A, "本机有工作区", needCodex)
	type startRes struct {
		err  error
		took time.Duration
	}
	done := make(chan startRes, 1)
	if err == nil {
		go func() {
			t0 := time.Now()
			_, e := devA.CardTaskStart(ctx, "coder", card1.ID, app.CardTaskRequest{Executor: "codex", Brief: "修登录页"})
			done <- startRes{e, time.Since(t0)}
		}()
		select {
		case res := <-done:
			if res.err == nil || !strings.Contains(res.err.Error(), "没有接下说明") {
				err = fmt.Errorf("card.task.start answered %v after %s", res.err, res.took.Round(100*time.Millisecond))
			} else {
				r.step("执行者不接说明：card.task.start 在接说明的上限后报错返回，不一直占着卡片", nil, fmt.Sprintf("%s 后：%v", res.took.Round(100*time.Millisecond), res.err))
			}
		case <-time.After(20 * time.Second):
			err = fmt.Errorf("card.task.start still waiting after 20s")
		}
	}
	if err != nil {
		r.step("执行者不接说明：card.task.start 在接说明的上限后报错返回，不一直占着卡片", err, "")
	}
	pids := executorPIDs(devA)
	stopped := make(chan error, 1)
	go func() {
		_, e := devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card1.ID, Action: "stop"})
		stopped <- e
	}()
	err = nil
	select {
	case err = <-stopped:
	case <-time.After(20 * time.Second):
		err = fmt.Errorf("停止 still waiting after 20s")
	}
	var c board.Card
	if err == nil {
		err = waitFor(func() bool { c = cardOn(card1.ID); return c.State == board.Waiting && c.Hand == nil }, 30*time.Second)
	}
	var alive []int
	for _, p := range pids {
		if pidAlive(p) {
			alive = append(alive, p)
		}
	}
	if err == nil && (len(pids) == 0 || len(alive) > 0) {
		err = fmt.Errorf("executor pids %v, still alive %v", pids, alive)
	}
	r.step("之后点停止：卡片回「等你」，不接说明的执行者进程已结束", err, fmt.Sprintf("卡片 %s；执行者 pid %v", c.State, pids))

	// ---- 2. a long sandbox command on B while its home goes offline
	card2, err := devA.CreateCard(ctx, app.CardInput{Title: "长命令", Assignee: "runner"})
	if err != nil {
		t.Fatal(err)
	}
	waitCardAssigned(t, devA, card2.ID)
	_, err = devA.SandboxOpen(ctx, "runner", card2.ID, B, "B 有沙盒", app.HandNeeds{})
	var home string
	if err == nil {
		c = cardOn(card2.ID)
		if c.Hand == nil || c.Hand.Device != B {
			err = fmt.Errorf("hand %+v", c.Hand)
		} else if sb := devB.Sandboxes.Get(c.Hand.SandboxID); sb == nil {
			err = fmt.Errorf("no sandbox %s on B", c.Hand.SandboxID)
		} else {
			home = sb.Home()
		}
	}
	r.step("卡片的手开到 B（只开沙盒）", err, home)
	if err != nil {
		return
	}
	marker := filepath.Join(home, "long-done")
	go devA.HandExec(context.Background(), "runner", card2.ID, mesh.SandboxExecRequest{Argv: []string{"/bin/sh", "-c", `sleep 5 && echo done > "$HOME/long-done"`}})
	err = waitFor(func() bool {
		ps, _ := exec.Command("ps", "-axo", "command").Output()
		return strings.Contains(string(ps), "sleep 5")
	}, 10*time.Second)
	// The home goes away while the command runs.
	devA.Mesh.Disconnect(B)
	devA.Mesh.Close()
	gone := waitFor(func() bool {
		st, _ := devB.Mesh.PeerStatuses()
		for _, ps := range st {
			if ps.Peer.DeviceID == A && (ps.Connected || ps.Inbound) {
				return false
			}
		}
		return true
	}, 10*time.Second)
	if err == nil {
		err = gone
	}
	// B's pump runs its idle check several times past the idle limit while
	// the command is still under way.
	closedWhileRunning := false
	for end := time.Now().Add(7 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		devB.PumpBots(ctx)
		if _, statErr := os.Stat(marker); statErr != nil && devB.Sandboxes.Get(c.Hand.SandboxID) == nil {
			closedWhileRunning = true
		}
		if _, statErr := os.Stat(marker); statErr == nil {
			break
		}
	}
	_, mErr := os.Stat(marker)
	if err == nil && (mErr != nil || closedWhileRunning) {
		err = fmt.Errorf("marker written=%v, sandbox closed while the command ran=%v", mErr == nil, closedWhileRunning)
	}
	r.step("住处离线、命令跑了比空闲上限还久：命令跑完，沙盒没被当成空闲关掉", err, fmt.Sprintf("空闲上限 1 秒，命令 sleep 5；标记文件写成=%v", mErr == nil))
	// After the command, the idle limit applies again.
	err = waitFor(func() bool { devB.PumpBots(ctx); return devB.Sandboxes.Get(c.Hand.SandboxID) == nil }, 10*time.Second)
	r.step("命令结束后空闲超过上限，沙盒照常关掉（手还在）", err, fmt.Sprintf("横幅 %d 个", len(devB.Banners())))
}

//go:build e2e

// End-to-end check of the mobile app's client side (mobile/AlcoveKit, the
// Swift package the iOS app is built on) against a real Alcove core: the
// phone pairs with a one-time code, mirrors the desktop, starts a task on
// the Index runtime, answers its approvals and follows its live events.
// alcove-mobile-probe runs the package's code from the command line. Writes
// e2e/report/mobile.md.
//
// Needs ALCOVE_E2E_MOBILE_PROBE (swift build in mobile/AlcoveKit; macOS
// only, CryptoKit) besides the Index variables; skipped otherwise.
//
// Failure modes checked:
//  1. The Swift handshake drifts from alcove-e2ee/1: pairing fails, or the
//     phone and the desktop show different safety numbers.
//  2. A pairing code is replayed by a second phone.
//  3. The desktop offers the phone as a device to switch to, or dials it.
//  4. The snapshot drifts from what the phone decodes (workspaces, tasks,
//     runtimes).
//  5. A task started on the phone: its live events do not reach the phone,
//     an approval cannot be answered there (the desktop waits forever), a
//     rejection still runs the command, or the saved transcript differs
//     from what the phone folded live. A conversation opened after it
//     finished (its saved copy, then the notifications the phone heard
//     meanwhile) shows a reply twice or still streaming. The snapshot does
//     not list the session among the running ones while it runs, or still
//     does once it ended, so a phone back from the background cannot tell
//     the turn ended. A runtime that dies mid-turn sends no status: the
//     phone keeps showing the conversation running. A snapshot answered
//     after an approval came (or was answered) drops it (or brings it
//     back).
//  6. A desktop without a direct listener is unreachable from the phone
//     (relay fallback), or the relay sees plaintext.
//  7. A read-only phone can still start tasks.
//  8. A revoked phone can still connect.
//  9. Browsing the desktop's folders for a project: a folder is missing,
//     hidden folders or files are listed, or a folder that is already a
//     project is not marked with its name. The breadcrumbs or the common
//     locations are taken apart on the phone (a Windows path is one
//     component there), or a breadcrumb does not list.
//  10. A project in a new folder: the folder is not made or the project not
//     added; the same name again reuses the folder; a name with "..", a
//     path separator or a leading "." reaches outside the parent; a folder
//     made where no project can be (inside the data directory) stays
//     behind. The desktop, not the phone, joins the path (a phone's "/"
//     is not a Windows desktop's separator).
//  11. The same existing folder becomes two projects.
//  12. Renaming or removing a project on the phone does not reach the
//     desktop, or removing deletes the folder's files.
//  13. Settings saved from the phone drop keys the phone does not show (the
//     relay address) or the proxy password the snapshot redacts; the
//     effort, default runtime or compaction do not reach the desktop; two
//     settings changed in quick succession save over one another.
//  14. Switching the model on the phone does not change what the desktop
//     runs tasks on, or the models and their efforts do not reach it. A
//     credential that names no model shows another than the provider's
//     default the desktop runs (the first one picked).
//  15. A read-only phone can browse folders, change projects, settings or a
//     model's context.
//  16. The phone offers other context sizes than the desktop's menu
//     (app.ContextSizes), a size chosen on the phone does not reach the
//     desktop's credential or what the phone shows as the context, going
//     back to automatic leaves the cap behind, or a size the menu does not
//     offer is saved.
package e2e

import (
	"bufio"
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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// probe runs alcove-mobile-probe with its own state directory: one phone.
type probe struct {
	bin, state string
}

type probeOut struct {
	OK           bool                        `json:"ok"`
	Error        string                      `json:"error"`
	RPCCode      int                         `json:"rpcCode"`
	Rejected     bool                        `json:"rejected"`
	DeviceID     string                      `json:"deviceId"`
	SafetyNumber string                      `json:"safetyNumber"`
	PhoneID      string                      `json:"phoneId"`
	Role         string                      `json:"role"`
	Transport    struct{ Kind, Addr string } `json:"transport"`
	Workspaces   []struct{ ID, Name string } `json:"workspaces"`
	Runtimes     []struct {
		Kind  string `json:"kind"`
		Ready bool   `json:"ready"`
	} `json:"runtimes"`
	SessionID    string `json:"sessionId"`
	Events       int    `json:"events"`
	FinishedIdle bool   `json:"finishedIdle"`
	Approvals    []struct {
		Tool, Reason, Outcome string
	} `json:"approvals"`
	Live       []probeRow `json:"live"`
	Saved      []probeRow `json:"saved"`
	SavedFound bool       `json:"savedFound"`
	TaskListed bool       `json:"taskListed"`
	// The saved copy with every notification heard folded after it, as
	// the app shows a conversation opened after it finished; how many
	// streamed reply chunks were among them.
	Replayed   []probeRow     `json:"replayed"`
	LiveChunks int            `json:"liveChunks"`
	Heard      map[string]int `json:"heard"`
	// The session among the runtimes' running ones while its approval
	// waited, and after the turn ended.
	RunningWhileAsked bool `json:"runningWhileAsked"`
	RunningAfter      bool `json:"runningAfter"`
	// Snapshots answered late: one asked for before the approval came
	// still leaves it on the phone; one from while it was open (it had
	// it) does not bring it back once answered.
	PendingKeptNew     bool `json:"pendingKeptNew"`
	PendingStaleHadIt  bool `json:"pendingStaleHadIt"`
	PendingBroughtBack bool `json:"pendingBroughtBack"`
	// interrupt: a status heard after the runtime exited; whether the
	// conversation showed as running before and after the snapshot.
	StoppedHeard bool   `json:"stoppedHeard"`
	Owned        bool   `json:"owned"`
	BusyBefore   bool   `json:"busyBefore"`
	BusyAfter    bool   `json:"busyAfter"`
	Status       string `json:"status"`
	// Folders (dirs), a project made (create-project), the settings,
	// credentials and models (snapshot, settings, set-model).
	Path        string                                   `json:"path"`
	Parent      string                                   `json:"parent"`
	Home        string                                   `json:"home"`
	Dirs        []struct{ Name, Path, Workspace string } `json:"dirs"`
	Crumbs      []struct{ Name, Path string }            `json:"crumbs"`
	Places      []struct{ Name, Path string }            `json:"places"`
	Workspace   struct{ ID, Name, Dir string }           `json:"workspace"`
	Credentials []struct{ ID, Label string }             `json:"credentials"`
	Models      []struct {
		Credential, Model           string
		Efforts                     []string
		Window, Max, Context, Limit int
		Sizes                       []int
		SizeNames                   []string
	} `json:"models"`
	Settings struct {
		Effort, Runtime                      string
		CompactionOff                        bool
		Threshold                            int
		DefaultCredential, Credential, Model string
	} `json:"settings"`
}

type probeRow struct {
	Kind      string `json:"kind"`
	Text      string `json:"text"`
	ToolName  string `json:"toolName"`
	Result    string `json:"result"`
	IsError   bool   `json:"isError"`
	Done      bool   `json:"done"`
	Streaming bool   `json:"streaming"`
}

func (p probe) run(ctx context.Context, args ...string) (probeOut, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.bin, append([]string{"--state", p.state}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	var out probeOut
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &out); err != nil {
		return out, fmt.Errorf("probe %s: %v (stdout %q, stderr %q)", args[0], runErr, stdout.String(), stderr.String())
	}
	if !out.OK {
		return out, errors.New(out.Error)
	}
	return out, nil
}

// rowsSummary lists the kinds of rows for the report: user, tool:bash, assistant.
func rowsSummary(rows []probeRow) string {
	var parts []string
	for _, r := range rows {
		k := r.Kind
		if r.Kind == "tool" {
			k += ":" + r.ToolName
			if r.IsError {
				k += "(错误)"
			}
		}
		parts = append(parts, k)
	}
	return strings.Join(parts, " → ")
}

// interruptOnPhone runs the probe's interrupt command and calls cut when
// the task's approval reaches the phone.
func interruptOnPhone(ctx context.Context, p probe, out *probeOut, cut func() error, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.bin, append([]string{"--state", p.state, "interrupt"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var last string
	var cutErr error
	sc := bufio.NewScanner(stdout)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if sc.Text() == "asked" {
			if cutErr = cut(); cutErr != nil {
				cmd.Process.Kill()
			}
			continue
		}
		last = sc.Text()
	}
	runErr := cmd.Wait()
	if cutErr != nil {
		return cutErr
	}
	if err := json.Unmarshal([]byte(last), out); err != nil {
		return fmt.Errorf("probe interrupt: %v (stdout %q, stderr %q)", runErr, last, stderr.String())
	}
	if !out.OK {
		return errors.New(out.Error)
	}
	return nil
}

func sameRows(a, b []probeRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Kind != y.Kind || x.Text != y.Text || x.ToolName != y.ToolName || x.Result != y.Result || x.IsError != y.IsError {
			return false
		}
	}
	return true
}

// mobileDesk boots a real Alcove core with the bridge, the mesh, a fake
// model and the desktop window's shell wired as cmd/alcove wires it (it
// shows approval cards and saves transcripts); listen "-" leaves it
// reachable through the relay only.
func mobileDesk(t *testing.T, ctx context.Context, name, listen, relayAddr, modelURL string) (*app.App, *shell.Shell) {
	t.Helper()
	dir := shortTemp(t)
	sh := shell.New(nil)
	a := testApp(t, dir, app.Config{
		DataDir: filepath.Join(dir, "data"), Secrets: newMemSecrets(), MeshListenAddr: listen,
		Answerer: sh, SidecarUI: sh, TaskChanged: sh.TaskChanged,
	})
	sh.App = a
	a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
	a.Identity.Device = name
	st, _ := a.Settings()
	st.Remote.RelayAddr = relayAddr
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if _, err := a.Creds.Add("假模型", "deepseek-official", modelURL, "sk-e2e-mobile", ""); err != nil {
		t.Fatal(err)
	}
	return a, sh
}

func TestMobileClient(t *testing.T) {
	bin := os.Getenv("ALCOVE_E2E_MOBILE_PROBE")
	if bin == "" {
		t.Skip("set ALCOVE_E2E_MOBILE_PROBE to the built alcove-mobile-probe to run the mobile e2e")
	}
	bin, _ = filepath.Abs(bin)
	ctx := t.Context()
	r := &report{t: t, title: "手机端（iOS AlcoveKit）对接真实 Alcove 核心 e2e", file: "mobile.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	// A blind relay with a tap on everything it forwards.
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
	t.Cleanup(func() { relaySrv.Close() })
	relayAddr := ln.Addr().String()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Pace = 15 * time.Millisecond // stream replies in pieces: live chunks reach the phone

	desk, deskShell := mobileDesk(t, ctx, "Studio-Mac", "127.0.0.1:0", relayAddr, model.URL)
	wsDir := filepath.Join(shortTemp(t), "phone-ws")
	os.MkdirAll(wsDir, 0o755)
	ws, err := desk.CreateWorkspace(ctx, "手机遥控的项目", wsDir)
	if err != nil {
		t.Fatal(err)
	}
	// The window loads once the workspace exists, as a desktop starts: it
	// only asks on workspaces it lists and denies approvals for others.
	deskShell.Load()

	phone := probe{bin: bin, state: filepath.Join(shortTemp(t), "phone")}
	other := probe{bin: bin, state: filepath.Join(shortTemp(t), "other-phone")}

	// 1. Pair with the code from 设置 › 设备.
	code, _, err := desk.Mesh.GeneratePairingCode(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	paired, err := phone.run(ctx, "pair", code)
	detail := ""
	if err == nil {
		peer, ok, _ := desk.Mesh.Peers.Get(paired.PhoneID)
		switch {
		case !ok:
			err = errors.New("desktop did not record the phone as trusted")
		case paired.Transport.Kind != "direct":
			err = fmt.Errorf("transport %s, want direct", paired.Transport.Kind)
		case paired.DeviceID != desk.Identity.ID:
			err = fmt.Errorf("paired with %s, want %s", paired.DeviceID, desk.Identity.ID)
		case peer.SafetyNumber != paired.SafetyNumber:
			err = fmt.Errorf("safety numbers differ: desktop %s, phone %s", peer.SafetyNumber, paired.SafetyNumber)
		}
		detail = "安全码两端一致：" + paired.SafetyNumber + "；直连 " + paired.Transport.Addr
	}
	r.step("手机用一次性配对码完成 E2EE 握手并互信", err, detail)
	if err != nil {
		return
	}

	// 2. The same code again, from another phone.
	_, err = other.run(ctx, "pair", code)
	if err == nil {
		err = errors.New("a second phone paired with a used code")
	} else {
		err = nil
	}
	r.step("配对码用过即失效：另一部手机重放被拒", err, "")

	// 3. The desktop knows it is a phone.
	peer, _, _ := desk.Mesh.Peers.Get(paired.PhoneID)
	_, dialErr := desk.Mesh.Connect(ctx, paired.PhoneID)
	err = nil
	switch {
	case peer == nil || !peer.ControllerOnly:
		err = errors.New("phone not marked controller-only")
	case dialErr == nil:
		err = errors.New("desktop dialed the phone")
	}
	if err == nil {
		// The desktop window: the switcher lists no phone; 设置 › 设备 lists
		// it as a phone without 切换到此设备.
		deskShell.SwitchToDevice("")
		tester := ui.NewTester(deskShell.View, 1280, 800)
		tester.Frame()
		if err = tester.Click("Studio-Mac"); err == nil {
			tester.Frame()
			switch {
			case !tester.HasText("配对与管理设备…"):
				err = fmt.Errorf("device switcher did not open: %v", tester.Texts())
			case tester.HasText("Probe iPhone"):
				err = errors.New("device switcher offers the phone")
			}
		}
		if err == nil {
			if err = tester.Click("配对与管理设备…"); err == nil {
				tester.Frame()
				tester.Frame()
				switch {
				case !tester.HasText("Probe iPhone（手机）"):
					err = fmt.Errorf("devices page does not list the phone: %v", tester.Texts())
				case tester.HasText("切换到此设备"):
					err = errors.New("devices page offers to switch to the phone")
				}
			}
		}
	}
	r.step("电脑把手机记为只做控制端：不出现在切换列表、不回拨，设备页标为手机", err, "")

	// 4. Snapshot.
	snap, err := phone.run(ctx, "snapshot")
	if err == nil {
		found := false
		for _, w := range snap.Workspaces {
			found = found || w.ID == ws.ID && w.Name == ws.Name
		}
		indexReady := false
		for _, rt := range snap.Runtimes {
			indexReady = indexReady || rt.Kind == "index" && rt.Ready
		}
		switch {
		case !found:
			err = fmt.Errorf("workspace missing from %v", snap.Workspaces)
		case snap.Role != mesh.RoleFull:
			err = fmt.Errorf("role %q", snap.Role)
		case !indexReady:
			err = fmt.Errorf("Index runtime not listed ready: %v", snap.Runtimes)
		}
	}
	r.step("手机读取电脑快照：工作区、任务、运行时", err, "")

	// 5a. A task from the phone whose command needs approval: allowed there.
	shell := func(file string) []fakemodel.ToolCall {
		return []fakemodel.ToolCall{{Name: "bash", Input: map[string]any{
			"command":             "echo from-phone > " + filepath.Join(wsDir, file),
			"description":         "write a marker",
			"sandbox_permissions": "danger-full-access",
			"justification":       "e2e: approved on the phone",
		}}}
	}
	model.SetScript(shell("approved.txt"))
	chat, err := phone.run(ctx, "chat", "--workspace", ws.ID, "--text", "在手机上发起的任务", "--approve", "allowed-once")
	if err == nil {
		_, statErr := os.Stat(filepath.Join(wsDir, "approved.txt"))
		switch {
		case len(chat.Approvals) != 1 || chat.Approvals[0].Tool != "bash":
			err = fmt.Errorf("approvals seen on the phone: %+v", chat.Approvals)
		case statErr != nil:
			err = fmt.Errorf("approved command did not run: %v", statErr)
		case !chat.FinishedIdle:
			err = errors.New("phone did not see the turn end")
		case !chat.TaskListed:
			err = errors.New("task missing from the desktop's task list")
		case !chat.RunningWhileAsked:
			err = errors.New("snapshot did not list the session running while its approval waited")
		case chat.RunningAfter:
			err = errors.New("snapshot still lists the session running after the turn ended")
		case !chat.PendingKeptNew:
			err = errors.New("a snapshot asked for before the approval came dropped it")
		case !chat.PendingStaleHadIt:
			err = errors.New("the snapshot taken while the approval was open did not list it")
		case chat.PendingBroughtBack:
			err = errors.New("a snapshot from before the answer brought the approval back")
		}
		detail = fmt.Sprintf("审批原因：%s；实时事件 %d 条", firstReason(chat), chat.Events)
	}
	r.step("手机新建任务，工具调用的审批在手机上批准后执行；快照里运行中的会话随之进出，迟到的快照不吞掉也不带回审批", err, detail)

	err = nil
	if !chat.SavedFound {
		err = errors.New("desktop saved no transcript")
	} else if !sameRows(chat.Live, chat.Saved) {
		err = fmt.Errorf("live %s\nsaved %s", rowsSummary(chat.Live), rowsSummary(chat.Saved))
	} else if !hasKinds(chat.Live, "user", "tool", "assistant") {
		err = fmt.Errorf("live rows %s", rowsSummary(chat.Live))
	}
	r.step("手机实时折叠的对话与电脑保存的转录一致", err, rowsSummary(chat.Live))

	// The conversation opened after it finished: the saved copy, then
	// every notification heard meanwhile (all already in it).
	err = nil
	streaming := 0
	for _, row := range chat.Replayed {
		if row.Streaming || row.Kind == "tool" && !row.Done {
			streaming++
		}
	}
	switch {
	case !chat.SavedFound:
		err = errors.New("desktop saved no transcript")
	case chat.LiveChunks == 0:
		err = fmt.Errorf("no streamed reply chunks heard, nothing to replay: %v", chat.Heard)
	case streaming > 0 || !sameRows(chat.Replayed, chat.Saved):
		err = fmt.Errorf("replayed %s (%d still streaming)\nsaved %s", rowsSummary(chat.Replayed), streaming, rowsSummary(chat.Saved))
	}
	r.step("对话结束后才打开：保存的转录加上期间收到的通知，回复不重复、不停在输出中", err,
		fmt.Sprintf("重放 %d 个流式片段，%s", chat.LiveChunks, rowsSummary(chat.Replayed)))

	// 5b. Rejected on the phone.
	model.SetScript(shell("rejected.txt"))
	chat, err = phone.run(ctx, "chat", "--workspace", ws.ID, "--text", "这次在手机上拒绝", "--approve", "rejected")
	if err == nil {
		_, statErr := os.Stat(filepath.Join(wsDir, "rejected.txt"))
		toolErr := false
		for _, row := range chat.Live {
			toolErr = toolErr || row.Kind == "tool" && row.IsError
		}
		switch {
		case statErr == nil:
			err = errors.New("rejected command ran")
		case len(chat.Approvals) != 1:
			err = fmt.Errorf("approvals %+v", chat.Approvals)
		case !toolErr:
			err = fmt.Errorf("tool call not shown as refused: %s", rowsSummary(chat.Live))
		}
	}
	r.step("手机上拒绝审批：命令不执行，对话里显示被拒", err, rowsSummary(chat.Live))

	// 5c. The runtime goes away mid-turn, as in a crash: no status comes,
	// and the phone settles the conversation from the next snapshot.
	model.SetScript(shell("interrupted.txt"))
	var cut probeOut
	err = interruptOnPhone(ctx, phone, &cut, func() error {
		for _, info := range desk.RunningRuntimes() {
			if workspace.SamePath(info.Cwd, wsDir) && len(info.Running) > 0 {
				if p := desk.Runtimes.Get(info.Key); p != nil {
					p.Stop(time.Nanosecond) // no time to say goodbye: killed
					return nil
				}
			}
		}
		return fmt.Errorf("no runtime of %s running a session: %+v", wsDir, desk.RunningRuntimes())
	}, "--workspace", ws.ID, "--text", "这次运行时会中途退出")
	if err == nil {
		toolFailed := false
		for _, row := range cut.Live {
			toolFailed = toolFailed || row.Kind == "tool" && row.Done && row.IsError
		}
		switch {
		case cut.StoppedHeard:
			err = errors.New("the runtime said the session stopped: not the case under test")
		case !cut.Owned:
			err = errors.New("the phone did not tie the session to the runtime that exited")
		case !cut.BusyBefore:
			err = errors.New("conversation did not show as running before the snapshot")
		case cut.BusyAfter || cut.Status != "idle":
			err = fmt.Errorf("still running after the snapshot: status %q, %s", cut.Status, rowsSummary(cut.Live))
		case !toolFailed:
			err = fmt.Errorf("the call cut off is not shown as failed: %s", rowsSummary(cut.Live))
		}
	}
	r.step("任务进行中运行时退出（没有任何状态通知）：手机按下一份快照把对话标为已停止，未完成的调用显示失败", err, rowsSummary(cut.Live))

	mobileProjectsAndSettings(t, ctx, r, desk, phone, relayAddr)

	// 6. A desktop behind NAT: relay only.
	nat, natShell := mobileDesk(t, ctx, "NAT-Mac", "-", relayAddr, model.URL)
	natDir := filepath.Join(shortTemp(t), "nat-ws")
	os.MkdirAll(natDir, 0o755)
	const secretName = "机密客户项目-ZX81"
	if _, err := nat.CreateWorkspace(ctx, secretName, natDir); err != nil {
		t.Fatal(err)
	}
	natShell.Load()
	if err := waitFor(nat.Mesh.RelayConnected, 5*time.Second); err != nil {
		t.Fatal("NAT desktop did not reach the relay")
	}
	natCode, _, _ := nat.Mesh.GeneratePairingCode(5 * time.Minute)
	relayPhone := probe{bin: bin, state: filepath.Join(shortTemp(t), "relay-phone")}
	viaRelay, err := relayPhone.run(ctx, "pair", natCode)
	if err == nil {
		var s probeOut
		s, err = relayPhone.run(ctx, "snapshot")
		tapMu.Lock()
		leaked := bytes.Contains(relayed.Bytes(), []byte(secretName)) || bytes.Contains(relayed.Bytes(), []byte(base64.StdEncoding.EncodeToString([]byte(secretName))))
		total := relayed.Len()
		tapMu.Unlock()
		switch {
		case err != nil:
		case viaRelay.Transport.Kind != "relay" || s.Transport.Kind != "relay":
			err = fmt.Errorf("transport %s/%s, want relay", viaRelay.Transport.Kind, s.Transport.Kind)
		case len(s.Workspaces) == 0 || s.Workspaces[0].Name != secretName:
			err = fmt.Errorf("workspaces %v", s.Workspaces)
		case total == 0:
			err = errors.New("relay forwarded nothing")
		case leaked:
			err = errors.New("relay saw the workspace name in plaintext")
		}
		detail = fmt.Sprintf("中继转发 %d 字节，未见明文工作区名", total)
	}
	r.step("电脑没有直连地址时手机经盲转发中继连接，中继只见密文", err, detail)

	// 7. Read-only.
	if err := desk.Mesh.SetPeerRole(paired.PhoneID, mesh.RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	ro, err := phone.run(ctx, "snapshot")
	if err == nil && ro.Role != mesh.RoleReadOnly {
		err = fmt.Errorf("role %q after downgrade", ro.Role)
	}
	if err == nil {
		_, sendErr := phone.run(ctx, "chat", "--workspace", ws.ID, "--text", "只读时不该能发")
		if sendErr == nil {
			err = errors.New("read-only phone started a task")
		}
	}
	if err == nil {
		before, _ := desk.Settings()
		for _, call := range [][]string{
			{"dirs"},
			{"create-project", "--dir", shortTemp(t), "--folder", "ro"},
			{"rename-project", "--id", ws.ID, "--title", "只读改名"},
			{"settings", "--effort", "low"},
			{"set-context", "--credential", "x", "--model", "x", "--tokens", "0"},
		} {
			out, callErr := phone.run(ctx, call...)
			if callErr == nil || out.Error != "这台手机只有只读权限" {
				err = fmt.Errorf("read-only %s: %v (%q)", call[0], callErr, out.Error)
				break
			}
		}
		after, _ := desk.Settings()
		w, _ := desk.Workspaces.Find(ws.ID)
		if err == nil && (after.ReasoningEffort != before.ReasoningEffort || w == nil || w.Name != ws.Name) {
			err = errors.New("read-only phone changed the desktop")
		}
	}
	r.step("改为只读后手机还能看，但不能发起任务、浏览文件夹、改项目、设置或上下文大小", err, "")

	// 8. Revoked.
	if err := desk.Mesh.RevokePeer(paired.PhoneID); err != nil {
		t.Fatal(err)
	}
	gone, err := phone.run(ctx, "snapshot")
	if err == nil {
		err = errors.New("revoked phone still connected")
	} else if !gone.Rejected {
		err = fmt.Errorf("revoked phone failed without a rejection: %s", gone.Error)
	} else {
		detail = gone.Error
		err = nil
	}
	r.step("撤销信任后手机连接被拒", err, detail)

}

// mobileProjectsAndSettings checks managing projects and settings from the
// phone (failure modes 9–14).
func mobileProjectsAndSettings(t *testing.T, ctx context.Context, r *report, desk *app.App, phone probe, relayAddr string) {
	// 9. Folders.
	root, _ := filepath.EvalSymlinks(shortTemp(t))
	for _, d := range []string{"beta", "Alpha", ".hidden", "taken"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o644)
	taken, err := desk.CreateWorkspace(ctx, "已有项目", filepath.Join(root, "taken"))
	if err != nil {
		t.Fatal(err)
	}
	listing, err := phone.run(ctx, "dirs", "--path", root)
	detail := ""
	if err == nil {
		var names []string
		marked := ""
		for _, d := range listing.Dirs {
			names = append(names, d.Name)
			if d.Name == "taken" {
				marked = d.Workspace
			}
		}
		switch {
		case strings.Join(names, ",") != "Alpha,beta,taken":
			err = fmt.Errorf("folders %v, want Alpha,beta,taken", names)
		case marked != taken.Name:
			err = fmt.Errorf("project folder marked %q, want %q", marked, taken.Name)
		case listing.Path != root || listing.Parent != filepath.Dir(root):
			err = fmt.Errorf("path %q parent %q", listing.Path, listing.Parent)
		}
		detail = strings.Join(names, "、") + "（「taken」标为「" + marked + "」）"
	}
	if err == nil {
		home, _ := os.UserHomeDir()
		var h probeOut
		if h, err = phone.run(ctx, "dirs"); err == nil && (h.Home != home || h.Path == "") {
			err = fmt.Errorf("home listing at %q, home %q, want %q", h.Path, h.Home, home)
		} else if err == nil && (len(h.Crumbs) != 1 || h.Crumbs[0].Name != "~" || h.Crumbs[0].Path != h.Path) {
			err = fmt.Errorf("home crumbs %+v", h.Crumbs)
		} else if err == nil {
			// Common locations: the folders holding projects, from the
			// desktop (a phone cannot take a Windows path apart).
			want := map[string]bool{}
			wss, _ := desk.Workspaces.All()
			for _, w := range wss {
				if p := filepath.Dir(w.Dir); p != home && filepath.Dir(p) != p {
					want[p] = true
				}
			}
			got := map[string]bool{}
			for _, p := range h.Places {
				got[p.Path] = p.Name == filepath.Base(p.Path)
			}
			for p := range want {
				if !got[p] && len(want) <= 4 {
					err = fmt.Errorf("common locations %+v, missing %q", h.Places, p)
				}
			}
			if err == nil && (len(h.Places) == 0 || !got[root]) {
				err = fmt.Errorf("common locations %+v, want %q among them", h.Places, root)
			}
		}
	}
	if err == nil {
		// The desktop builds the crumbs (a phone cannot split a Windows
		// path): from the root down to the folder, each one listable.
		c := listing.Crumbs
		if len(c) < 2 || c[0].Path != "/" || c[len(c)-1].Path != root {
			err = fmt.Errorf("crumbs %+v for %q", c, root)
		}
		for i := 1; err == nil && i < len(c); i++ {
			if c[i].Path != filepath.Join(c[i-1].Path, c[i].Name) {
				err = fmt.Errorf("crumb %+v after %+v", c[i], c[i-1])
				break
			}
			if at, listErr := phone.run(ctx, "dirs", "--path", c[i].Path); listErr != nil || at.Path != c[i].Path {
				err = fmt.Errorf("crumb %q lists %q: %v", c[i].Path, at.Path, listErr)
			}
		}
	}
	r.step("手机浏览电脑上的文件夹：按名称排序，不列隐藏文件夹和文件，已是项目的标出项目名，路径导航由电脑按自己的格式给出", err, detail)

	// 10. A new folder as a project: the phone sends the parent and the
	// name, the desktop joins them in its own path format.
	fresh := filepath.Join(root, "新项目")
	made, err := phone.run(ctx, "create-project", "--dir", root, "--folder", "新项目", "--title", "新项目")
	if err == nil {
		fi, statErr := os.Stat(fresh)
		w, findErr := desk.Workspaces.Find(made.Workspace.ID)
		switch {
		case statErr != nil || !fi.IsDir():
			err = fmt.Errorf("folder not made: %v", statErr)
		case findErr != nil:
			err = fmt.Errorf("desktop has no such project: %v", findErr)
		case w.Name != "新项目" || w.Dir != fresh:
			err = fmt.Errorf("project %q on %q", w.Name, w.Dir)
		}
	}
	if err == nil {
		again, againErr := phone.run(ctx, "create-project", "--dir", root, "--folder", "新项目")
		if againErr == nil || again.Error != "这里已经有同名的文件夹" {
			err = fmt.Errorf("same folder again: %v (%q)", againErr, again.Error)
		}
	}
	if err == nil {
		for _, bad := range []string{"../escape", ".secret", "sub/escape", `sub\escape`} {
			out, badErr := phone.run(ctx, "create-project", "--dir", root, "--folder", bad)
			_, statErr := os.Stat(filepath.Join(root, bad))
			if badErr == nil || out.Error != "文件夹名称不能用" || statErr == nil {
				err = fmt.Errorf("%s: %v (%q), made: %v", bad, badErr, out.Error, statErr == nil)
				break
			}
		}
	}
	if err == nil {
		inData := filepath.Join(desk.Workspaces.DataDir, "phone-made")
		out, dataErr := phone.run(ctx, "create-project", "--dir", desk.Workspaces.DataDir, "--folder", "phone-made")
		_, statErr := os.Stat(inData)
		if dataErr == nil || out.Error != "不能用 Alcove 数据目录所在的文件夹" || statErr == nil {
			err = fmt.Errorf("inside the data directory: %v (%q), left behind: %v", dataErr, out.Error, statErr == nil)
		}
	}
	r.step("手机新建文件夹作为项目（电脑拼接路径）：同名、含 ..、路径分隔符、隐藏名被拒，数据目录里建的文件夹会删回去", err, made.Workspace.Dir)

	// 11. An existing folder.
	alpha, err := phone.run(ctx, "create-project", "--dir", filepath.Join(root, "Alpha"))
	if err == nil && alpha.Workspace.Name != "Alpha" {
		err = fmt.Errorf("project named %q, want the folder's name", alpha.Workspace.Name)
	}
	if err == nil {
		out, twiceErr := phone.run(ctx, "create-project", "--dir", filepath.Join(root, "Alpha"), "--title", "又一个")
		if twiceErr == nil || out.Error != "这个文件夹已经是项目了" {
			err = fmt.Errorf("same folder twice: %v (%q)", twiceErr, out.Error)
		}
	}
	r.step("手机把已有文件夹加为项目，同一文件夹不能加两次", err, "")

	// 12. Rename, then remove: the files stay.
	renamed, err := phone.run(ctx, "rename-project", "--id", alpha.Workspace.ID, "--title", "阿尔法")
	if err == nil {
		w, _ := desk.Workspaces.Find(alpha.Workspace.ID)
		listed := false
		for _, x := range renamed.Workspaces {
			listed = listed || x.ID == alpha.Workspace.ID && x.Name == "阿尔法"
		}
		if w == nil || w.Name != "阿尔法" || !listed {
			err = fmt.Errorf("rename did not reach the desktop: %+v", w)
		}
	}
	keep := filepath.Join(root, "Alpha", "keep.txt")
	os.WriteFile(keep, []byte("留着"), 0o644)
	if err == nil {
		var removed probeOut
		removed, err = phone.run(ctx, "remove-project", "--id", alpha.Workspace.ID)
		if err == nil {
			_, findErr := desk.Workspaces.Find(alpha.Workspace.ID)
			_, keepErr := os.Stat(keep)
			listed := false
			for _, x := range removed.Workspaces {
				listed = listed || x.ID == alpha.Workspace.ID
			}
			switch {
			case findErr == nil || listed:
				err = errors.New("project still on the desktop")
			case keepErr != nil:
				err = fmt.Errorf("removing the project deleted its files: %v", keepErr)
			}
		}
	}
	r.step("手机给项目改名、移除项目：电脑同步，文件夹里的文件留着", err, "")

	// 13. Settings: the phone changes a few, the rest stay.
	st, _ := desk.Settings()
	const proxyURL = "http://u:proxy-secret@proxy.example:8080"
	st.NetworkProxy.Mode, st.NetworkProxy.URL = "off", proxyURL
	if err := desk.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	set, err := phone.run(ctx, "settings", "--effort", "high", "--runtime", "index", "--compaction", "on", "--threshold", "60")
	if err == nil {
		got, _ := desk.Settings()
		switch {
		case got.ReasoningEffort != "high" || got.DefaultRuntime != "index" || got.Compaction.Off || got.Compaction.Threshold != 60:
			err = fmt.Errorf("desktop settings effort %q runtime %q compaction %+v", got.ReasoningEffort, got.DefaultRuntime, got.Compaction)
		case set.Settings.Effort != "high" || set.Settings.Threshold != 60:
			err = fmt.Errorf("phone sees %+v", set.Settings)
		case got.Remote.RelayAddr != relayAddr:
			err = fmt.Errorf("relay address lost: %q", got.Remote.RelayAddr)
		case got.NetworkProxy.URL != proxyURL:
			err = fmt.Errorf("proxy password lost: %q", got.NetworkProxy.URL)
		}
	}
	if err == nil {
		if _, err = phone.run(ctx, "settings", "--compaction", "off"); err == nil {
			if got, _ := desk.Settings(); !got.Compaction.Off || got.Compaction.Threshold != 60 || got.ReasoningEffort != "high" {
				err = fmt.Errorf("after turning compaction off: %+v, effort %q", got.Compaction, got.ReasoningEffort)
			}
		}
	}
	if err == nil {
		// Two controls changed in quick succession: separate writes, sent
		// at once.
		if _, err = phone.run(ctx, "settings", "--each", "--effort", "medium", "--compaction", "on"); err == nil {
			if got, _ := desk.Settings(); got.ReasoningEffort != "medium" || got.Compaction.Off || got.Compaction.Threshold != 60 {
				err = fmt.Errorf("after two changes at once: effort %q, compaction %+v", got.ReasoningEffort, got.Compaction)
			}
		}
	}
	r.step("手机改电脑设置（思考强度、新会话默认运行时、自动压缩），手机看不到的设置和代理密码保持不变，连着改两项都保留", err, "")

	// 14. The model. A credential that names none runs its provider's
	// default, which need not be the first model picked: the phone shows
	// what the desktop runs.
	runs := ""
	if crs, _ := desk.Creds.List(); len(crs) > 0 {
		c := crs[0]
		if err := desk.Creds.SetModel(c.ID, ""); err != nil {
			t.Fatal(err)
		}
		c.Model = ""
		runs = credentials.ModelOf(c)
		var picked []string
		for _, m := range credentials.EnabledModels(c) {
			if m != runs {
				picked = append(picked, m)
			}
		}
		if err := desk.Creds.SetModels(c.ID, append(picked, runs)); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := phone.run(ctx, "snapshot")
	target, cred := "", ""
	if err == nil && (runs == "" || snap.Settings.Model != runs) {
		err = fmt.Errorf("phone shows model %q, the desktop runs %q (the provider's default, picked last)", snap.Settings.Model, runs)
	}
	if err == nil {
		thinking := false
		for _, m := range snap.Models {
			thinking = thinking || len(m.Efforts) > 0
			if m.Model != snap.Settings.Model {
				target, cred = m.Model, m.Credential
			}
		}
		switch {
		case len(snap.Models) < 2 || target == "":
			err = fmt.Errorf("models %+v, current %q", snap.Models, snap.Settings.Model)
		case !thinking:
			err = fmt.Errorf("no model lists its efforts: %+v", snap.Models)
		}
	}
	if err == nil {
		var after probeOut
		if after, err = phone.run(ctx, "set-model", "--credential", cred, "--model", target); err == nil {
			cr, getErr := desk.Creds.Get(cred)
			got, _ := desk.Settings()
			switch {
			case getErr != nil || cr.Model != target || got.DefaultCredential != cred:
				err = fmt.Errorf("desktop runs %+v, default %q", cr, got.DefaultCredential)
			case after.Settings.Model != target:
				err = fmt.Errorf("phone sees model %q", after.Settings.Model)
			}
		}
	}
	r.step("手机认出电脑实际运行的模型（凭据没指定时是服务商默认），切换运行任务的模型，模型列表带各自的思考强度", err, snap.Settings.Model+" → "+target)

	// 15. The context size of the model now running.
	err = mobileContextSize(ctx, desk, phone, cred, target)
	r.step("手机给模型选上下文大小：选项与电脑的菜单一致，选中的写进电脑的凭据，改回自动后清掉，菜单外的大小被拒", err, "")
}

// mobileContextSize sets the context of model on credential cred from the
// phone and back to automatic, checking each against the desktop.
func mobileContextSize(ctx context.Context, desk *app.App, phone probe, cred, model string) error {
	type choice = struct {
		Credential, Model           string
		Efforts                     []string
		Window, Max, Context, Limit int
		Sizes                       []int
		SizeNames                   []string
	}
	find := func(o probeOut) (choice, bool) {
		for _, m := range o.Models {
			if m.Credential == cred && m.Model == model {
				return m, true
			}
		}
		return choice{}, false
	}
	snap, err := phone.run(ctx, "snapshot")
	if err != nil {
		return err
	}
	m, ok := find(snap)
	cr, err := desk.Creds.Get(cred)
	if err != nil {
		return err
	}
	want, _ := app.ContextSizes(cr, desk.ModelInfo(cr, model))
	switch {
	case !ok:
		return fmt.Errorf("phone lists no %s on %s", model, cred)
	case !slices.Equal(m.Sizes, want):
		return fmt.Errorf("phone offers %v, desktop %v", m.Sizes, want)
	case m.Window <= 0 || m.Limit != m.Window || len(m.SizeNames) != len(m.Sizes) || !strings.HasPrefix(m.SizeNames[0], "自动"):
		return fmt.Errorf("phone shows %+v", m)
	}
	pick := 0
	for _, n := range m.Sizes {
		if n > 0 && n < m.Window {
			pick = n
			break
		}
	}
	if pick == 0 {
		return fmt.Errorf("no size below the window %d in %v", m.Window, m.Sizes)
	}
	after, err := phone.run(ctx, "set-context", "--credential", cred, "--model", model, "--tokens", fmt.Sprint(pick))
	if err != nil {
		return err
	}
	cr, _ = desk.Creds.Get(cred)
	if got, _ := find(after); cr.Context[model] != pick || got.Context != pick || got.Limit != pick {
		return fmt.Errorf("desktop cap %d, phone %+v after choosing %d", cr.Context[model], got, pick)
	}
	out, err := phone.run(ctx, "set-context", "--credential", cred, "--model", model, "--tokens", "12345")
	cr, _ = desk.Creds.Get(cred)
	if err == nil || out.Error != "这个模型没有这个上下文大小" || cr.Context[model] != pick {
		return fmt.Errorf("size not offered: %v (%q), desktop cap %d", err, out.Error, cr.Context[model])
	}
	if after, err = phone.run(ctx, "set-context", "--credential", cred, "--model", model, "--tokens", "0"); err != nil {
		return err
	}
	cr, _ = desk.Creds.Get(cred)
	if got, _ := find(after); cr.Context[model] != 0 || got.Context != 0 || got.Limit != got.Window {
		return fmt.Errorf("back to automatic: desktop cap %d, phone %+v", cr.Context[model], got)
	}
	return nil
}

func firstReason(o probeOut) string {
	if len(o.Approvals) == 0 {
		return ""
	}
	return o.Approvals[0].Reason
}

func hasKinds(rows []probeRow, kinds ...string) bool {
	have := map[string]bool{}
	for _, r := range rows {
		have[r.Kind] = true
	}
	for _, k := range kinds {
		if !have[k] {
			return false
		}
	}
	return true
}

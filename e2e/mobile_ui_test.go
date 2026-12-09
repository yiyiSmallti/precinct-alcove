//go:build e2e

// End-to-end check of the iOS app itself (mobile/ios) against a real Alcove
// core: XCUITest taps through pairing, a new task, an approval and a
// follow-up in the iOS Simulator while this test plays the desktop and
// checks what reached it. Writes e2e/report/mobile-ui.md with screenshots
// in e2e/report/mobile-ui/.
//
// Needs ALCOVE_E2E_IOS_DEVICE (a simulator name, e.g. "iPhone 17 Pro"), a
// full Xcode (DEVELOPER_DIR or xcode-select) and the Index variables;
// skipped otherwise. ALCOVE_E2E_IOS_DRIVER=manual skips XCUITest and waits
// for someone to drive the app and write observed.json (mobile/README.md).
//
// Failure modes checked (the UI test lists the phone's half):
//  1. The app pairs but the desktop keeps no controller-only record, or the
//     safety numbers differ.
//  2. Allowing on the phone does not run the command on the desktop.
//  3. The task or its follow-up is missing from the desktop's records.
//  4. A project made in the app in a new folder is not on the desktop, or
//     its folder is not where the app browsed to.
//  5. Renaming or removing a project in the app does not reach the
//     desktop, or removing deletes the folder's files.
//  6. The model, reasoning effort and context size picked over the
//     composer, or compaction turned off in 设置, do not reach the desktop:
//     another model still runs tasks, the effort is not saved, or the
//     context is not capped on that model's credential.
//  7. The mode picked under the composer does not reach the desktop: the
//     new task is stored with another one.
//  8. A mode changed in the conversation does not reach the desktop, or
//     完全放行 is stored though the phone cancelled its confirmation.
//  9. A plan approved on the phone in plan mode leaves the desktop's task
//     in plan mode (its next prompt would put Index back in it).
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestMobileAppUI(t *testing.T) {
	device := os.Getenv("ALCOVE_E2E_IOS_DEVICE")
	if device == "" {
		t.Skip("set ALCOVE_E2E_IOS_DEVICE to a simulator name to run the iOS app e2e")
	}
	ctx := t.Context()
	r := &report{t: t, title: "手机端 iOS 应用界面对接真实 Alcove 核心 e2e", file: "mobile-ui.md"}
	defer r.write(fmt.Sprintf("Index · %s · %s/%s · %s", device, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	udid, err := simulatorUDID(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	reportDir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if reportDir == "" {
		reportDir = "report"
	}
	shots, _ := filepath.Abs(filepath.Join(reportDir, "mobile-ui"))
	os.RemoveAll(shots)
	if err := os.MkdirAll(shots, 0o755); err != nil {
		t.Fatal(err)
	}

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Pace = 15 * time.Millisecond
	// A reply in Markdown, as models write them: the app renders its
	// heading, list, inline code, code block and quote.
	model.Reply = func(done int) string {
		return fmt.Sprintf("done after %d tool calls\n\n## 做了什么\n\n- 在项目里写了 `approved-on-phone.txt`\n- 内容是 **from-the-app**\n\n```sh\ncat approved-on-phone.txt\n```\n\n> 这条命令在沙盒外运行，是你在手机上批准的。", done)
	}

	desk, deskShell := mobileDesk(t, ctx, "Studio-Mac", "127.0.0.1:0", "", model.URL)
	// Both projects in one folder: the app's new-project sheet offers it
	// as a place where projects are, and the new one is made there.
	root, _ := filepath.EvalSymlinks(shortTemp(t))
	wsDir := filepath.Join(root, "phone-ws")
	os.MkdirAll(wsDir, 0o755)
	const wsName = "手机遥控的项目"
	ws, err := desk.CreateWorkspace(ctx, wsName, wsDir)
	if err != nil {
		t.Fatal(err)
	}
	rmDir := filepath.Join(root, "to-remove")
	os.MkdirAll(rmDir, 0o755)
	os.WriteFile(filepath.Join(rmDir, "keep.txt"), []byte("留着"), 0o644)
	rmWS, err := desk.CreateWorkspace(ctx, removeName, rmDir)
	if err != nil {
		t.Fatal(err)
	}
	deskShell.Load()
	marker := filepath.Join(wsDir, "approved-on-phone.txt")
	model.SetScript([]fakemodel.ToolCall{{Name: "bash", Input: map[string]any{
		"command":             "echo from-the-app > " + marker,
		"description":         "write a marker",
		"sandbox_permissions": "danger-full-access",
		"justification":       "e2e: allowed in the iOS app",
	}}})
	// The task's permission tiers as the desktop stores them, in order;
	// once in plan mode the model hands over a plan (after the one bash
	// call of the first turn, so its second tool call overall).
	var modesMu sync.Mutex
	var modes []string
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go func() {
		planned := false
		for watchCtx.Err() == nil {
			if list, _ := desk.Tasks.List(ws.ID); len(list) == 1 {
				m := permission.Norm(list[0].Permission)
				modesMu.Lock()
				if len(modes) == 0 || modes[len(modes)-1] != m {
					modes = append(modes, m)
				}
				modesMu.Unlock()
				if m == permission.Plan && !planned {
					planned = true
					model.SetScript([]fakemodel.ToolCall{{Name: "bash", Input: map[string]any{"command": "true"}},
						{Name: "exit_plan_mode", Input: map[string]any{"plan": "## 改动\n\n1. 新建 `plan.txt`\n2. 写一行 **plan**"}}})
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
	code, _, err := desk.Mesh.GeneratePairingCode(10 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// A fresh install: no desktops remembered from an earlier run. The
	// simulator is booted first: xcodebuild shuts it down after a run, and
	// uninstall fails on a shut-down simulator, leaving the last run's
	// desktop for the app to open on instead of the pairing page.
	if out, err := exec.CommandContext(ctx, "xcrun", "simctl", "bootstatus", udid, "-b").CombinedOutput(); err != nil {
		t.Fatalf("booting %s: %v: %s", device, err, out)
	}
	if out, err := exec.CommandContext(ctx, "xcrun", "simctl", "uninstall", udid, "com.precinct.alcove.mobile").CombinedOutput(); err != nil {
		t.Fatalf("removing the app from %s: %v: %s", device, err, out)
	}
	var uiErr error
	uiStep := "XCUITest 在模拟器里走完配对、新建任务、批准、追问"
	uiDetail := "截图见 mobile-ui/，结果包 mobile-ui/mobile-ui.xcresult"
	if os.Getenv("ALCOVE_E2E_IOS_DRIVER") == "manual" {
		// Someone drives the app by hand (or with the simulator's input
		// tools) when XCUITest cannot run, e.g. an Xcode the OS refuses to
		// let start its test services. The desktop's checks below are the
		// same; observed.json comes from the driver.
		uiStep = "在模拟器里手动操作应用走完配对、新建任务、批准、追问"
		uiDetail = "截图和 observed.json 见 mobile-ui/"
		uiErr = holdForDriver(ctx, shots, code, wsName)
	} else {
		uiErr = runXCUITest(t, ctx, udid, shots, code, wsName, filepath.Base(root))
	}

	var observed struct {
		SafetyNumber       string `json:"safetyNumber"`
		HomeShowsWorkspace bool   `json:"homeShowsWorkspace"`
		ApprovalShown      bool   `json:"approvalShown"`
		ReplyShown         bool   `json:"replyShown"`
		FollowUpReplies    int    `json:"followUpReplies"`
		ModeNew            string `json:"modeNew"`
		FullAsked          bool   `json:"fullAsked"`
		ModeSwitchLine     string `json:"modeSwitchLine"`
		ModeAfterPlan      string `json:"modeAfterPlan"`
		ProjectCreated     string `json:"projectCreated"`
		ProjectRenamed     string `json:"projectRenamed"`
		ProjectRemoved     string `json:"projectRemoved"`
		Effort             string `json:"effort"`
		CompactionOff      bool   `json:"compactionOff"`
		Model              string `json:"model"`
		Context            int    `json:"context"`
	}
	raw, readErr := os.ReadFile(filepath.Join(shots, "observed.json"))
	if readErr == nil {
		readErr = json.Unmarshal(raw, &observed)
	}
	if uiErr == nil && readErr != nil {
		uiErr = fmt.Errorf("observed.json: %v", readErr)
	}
	r.step(uiStep, uiErr, uiDetail)

	// 1. The desktop's half of the pairing.
	err = nil
	var phoneName string
	peers, _ := desk.Mesh.Peers.List()
	switch {
	case len(peers) != 1:
		err = fmt.Errorf("desktop trusts %d devices", len(peers))
	case !peers[0].ControllerOnly:
		err = errors.New("phone not recorded as controller-only")
	case peers[0].SafetyNumber != observed.SafetyNumber:
		err = fmt.Errorf("safety number: desktop %s, app %q", peers[0].SafetyNumber, observed.SafetyNumber)
	default:
		phoneName = peers[0].DeviceName
	}
	r.step("应用里显示的安全码与电脑记录一致，电脑把它记为手机", err, fmt.Sprintf("%s · 安全码 %s", phoneName, observed.SafetyNumber))

	// 2. The command the phone allowed ran on the desktop.
	err = nil
	if _, statErr := os.Stat(marker); statErr != nil {
		err = fmt.Errorf("allowed command did not run: %v", statErr)
	} else if !observed.ApprovalShown || !observed.ReplyShown {
		err = fmt.Errorf("app saw approval %v, reply %v", observed.ApprovalShown, observed.ReplyShown)
	}
	r.step("在应用里点「允许一次」后，命令在电脑上执行，应用里看到回复", err, "")

	// 3. The task and its follow-up are the desktop's.
	err = nil
	detail := ""
	list, _ := desk.Tasks.List(ws.ID)
	if len(list) != 1 {
		err = fmt.Errorf("desktop has %d tasks", len(list))
	} else {
		var snap events.Snapshot
		loadErr := desk.Tasks.LoadTranscript(ws.ID, list[0].ID, &snap)
		users, replies := 0, 0
		for _, e := range snap.Entries {
			switch e.Kind {
			case "user":
				users++
			case "assistant":
				replies++
			}
		}
		detail = fmt.Sprintf("「%s」：%d 条用户消息、%d 条回复", list[0].Title, users, replies)
		switch {
		case loadErr != nil:
			err = fmt.Errorf("no saved transcript: %v", loadErr)
		case users != 3 || replies < 3:
			err = errors.New("follow-up missing from the desktop's transcript")
		case observed.FollowUpReplies < 2:
			err = fmt.Errorf("app showed %d replies", observed.FollowUpReplies)
		}
	}
	r.step("任务和追问都记在电脑上，转录与应用里一致", err, detail)

	// 3b. Its permission modes.
	stopWatch()
	modesMu.Lock()
	seen := append([]string(nil), modes...)
	modesMu.Unlock()
	err = nil
	switch {
	case len(seen) == 0 || seen[0] != permission.Ask || observed.ModeNew != permission.Ask:
		err = fmt.Errorf("new task stored as %v, app picked %q", seen, observed.ModeNew)
	case slices.Contains(seen, permission.Full) || !observed.FullAsked:
		err = fmt.Errorf("完全放行: stored %v, app asked %v", seen, observed.FullAsked)
	case !slices.Contains(seen, permission.Plan):
		err = fmt.Errorf("plan mode never stored: %v", seen)
	}
	r.step("在输入框下面选「确认每一步」新建任务、在对话里选完全放行时再确认（取消）、改成计划模式：电脑上的任务跟着变", err, fmt.Sprintf("电脑上依次存成 %v", seen))
	err = nil
	if list, _ := desk.Tasks.List(ws.ID); len(list) != 1 || permission.Norm(list[0].Permission) != permission.AcceptEdits {
		err = fmt.Errorf("desktop's task after the plan: %v", seen)
	} else if !strings.Contains(observed.ModeSwitchLine, "计划已批准") || observed.ModeAfterPlan != permission.AcceptEdits {
		err = fmt.Errorf("app showed line %q, mode %q", observed.ModeSwitchLine, observed.ModeAfterPlan)
	}
	r.step("计划模式下计划以问题到手机、按 Markdown 显示；在手机上批准「开始做，自动接受编辑」后任务切过去", err, "对话里「"+observed.ModeSwitchLine+"」，电脑上存成 accept-edits")

	// 4. The project made in a new folder.
	err = nil
	made := filepath.Join(root, newProject)
	all, _ := desk.Workspaces.All()
	var found string
	for _, w := range all {
		if w.Name == newProject {
			found = w.Dir
		}
	}
	if fi, statErr := os.Stat(made); statErr != nil || !fi.IsDir() {
		err = fmt.Errorf("folder %s not made: %v", made, statErr)
	} else if found != made {
		err = fmt.Errorf("project %q on %q, want %q", newProject, found, made)
	} else if observed.ProjectCreated != newProject {
		err = fmt.Errorf("app reported project %q", observed.ProjectCreated)
	}
	r.step("在应用里从「常用位置」进到项目所在的文件夹，新建文件夹作为项目", err, made)

	// 5. Renamed and removed; the removed one's files stay.
	err = nil
	renamedWS, _ := desk.Workspaces.Find(ws.ID)
	_, goneErr := desk.Workspaces.Find(rmWS.ID)
	_, keepErr := os.Stat(filepath.Join(rmDir, "keep.txt"))
	switch {
	case renamedWS == nil || renamedWS.Name != renamedName:
		err = fmt.Errorf("project not renamed on the desktop: %+v", renamedWS)
	case goneErr == nil:
		err = errors.New("removed project still on the desktop")
	case keepErr != nil:
		err = fmt.Errorf("removing the project deleted its files: %v", keepErr)
	case observed.ProjectRenamed != renamedName || observed.ProjectRemoved != removeName:
		err = fmt.Errorf("app reported renamed %q, removed %q", observed.ProjectRenamed, observed.ProjectRemoved)
	}
	r.step("在应用里给项目改名、移除项目：电脑同步，文件夹里的文件留着", err, wsName+" → "+renamedName+"；移除「"+removeName+"」")

	// 6. How the desktop runs.
	err = nil
	st, _ := desk.Settings()
	cr, getErr := desk.Creds.Get(st.DefaultCredential)
	switch {
	case observed.Model == "" || observed.Context <= 0:
		err = fmt.Errorf("app reported model %q, context %d", observed.Model, observed.Context)
	case getErr != nil || credentials.ModelOf(cr) != observed.Model:
		err = fmt.Errorf("desktop runs %q on %q (%v), app picked %q", credentials.ModelOf(cr), st.DefaultCredential, getErr, observed.Model)
	case cr.Context[observed.Model] != observed.Context:
		err = fmt.Errorf("desktop caps %s at %d, app picked %d", observed.Model, cr.Context[observed.Model], observed.Context)
	case st.ReasoningEffort != "high" || !st.Compaction.Off:
		err = fmt.Errorf("desktop effort %q, compaction %+v", st.ReasoningEffort, st.Compaction)
	case observed.Effort != "high" || !observed.CompactionOff:
		err = fmt.Errorf("app reported effort %q, compaction off %v", observed.Effort, observed.CompactionOff)
	}
	r.step("在输入框的模型面板里换模型、思考强度改为「高」、选上下文大小，在设置里关掉自动压缩：电脑上生效", err,
		fmt.Sprintf("%s · 高 · 上下文 %d", observed.Model, observed.Context))
}

// The projects the UI test makes, renames and removes.
const (
	newProject  = "手机建的项目"
	renamedName = "改名后的项目"
	removeName  = "待移除的项目"
)

// runXCUITest runs the app's UI test against the desktop this test plays.
func runXCUITest(t *testing.T, ctx context.Context, udid, shots, code, wsName, place string) error {
	project, _ := filepath.Abs("../mobile/ios/AlcoveMobile.xcodeproj")
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "xcodebuild", "test",
		"-project", project, "-scheme", "AlcoveMobile",
		"-destination", "platform=iOS Simulator,id="+udid,
		"-derivedDataPath", filepath.Join(shortTemp(t), "dd"),
		"-resultBundlePath", filepath.Join(shots, "mobile-ui.xcresult"),
		"-only-testing:AlcoveMobileUITests/PairAndApproveUITests")
	cmd.Env = append(os.Environ(),
		"TEST_RUNNER_ALCOVE_PAIR_CODE="+code,
		"TEST_RUNNER_ALCOVE_WORKSPACE="+wsName,
		"TEST_RUNNER_ALCOVE_PROMPT=在手机上发起的任务",
		"TEST_RUNNER_ALCOVE_PLAN_PROMPT=先出个方案再动手",
		"TEST_RUNNER_ALCOVE_REPLY=done after",
		"TEST_RUNNER_ALCOVE_PLACE="+place,
		"TEST_RUNNER_ALCOVE_NEW_PROJECT="+newProject,
		"TEST_RUNNER_ALCOVE_RENAMED="+renamedName,
		"TEST_RUNNER_ALCOVE_REMOVE="+removeName,
		"TEST_RUNNER_ALCOVE_UI_OUT="+shots)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	err := cmd.Run()
	os.WriteFile(filepath.Join(shots, "xcodebuild.log"), log.Bytes(), 0o644)
	if err != nil {
		t.Logf("xcodebuild: %v\n%s", err, tail(log.String(), 60))
	}
	return err
}

// holdForDriver keeps the desktop up for a hand-driven run: it writes the
// pairing code to pair-code.txt and waits for the driver's observed.json.
func holdForDriver(ctx context.Context, shots, code, wsName string) error {
	if err := os.WriteFile(filepath.Join(shots, "pair-code.txt"), []byte(code+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Printf("ALCOVE_E2E_IOS_DRIVER: pairing code in %s; open workspace %q; write observed.json there when done\n", filepath.Join(shots, "pair-code.txt"), wsName)
	deadline := time.Now().Add(30 * time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(shots, "observed.json")); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return errors.New("no observed.json from the driver within 30 minutes")
}

// simulatorUDID resolves an available simulator by name.
func simulatorUDID(ctx context.Context, name string) (string, error) {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "list", "devices", "available", "-j").Output()
	if err != nil {
		return "", fmt.Errorf("simctl: %v (needs a full Xcode: set DEVELOPER_DIR)", err)
	}
	var list struct {
		Devices map[string][]struct{ Name, UDID string } `json:"devices"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return "", err
	}
	for rt, ds := range list.Devices {
		if !strings.Contains(rt, "iOS") {
			continue
		}
		for _, d := range ds {
			if d.Name == name {
				return d.UDID, nil
			}
		}
	}
	return "", fmt.Errorf("no available iOS simulator named %q", name)
}

func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

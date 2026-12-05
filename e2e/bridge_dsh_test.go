//go:build e2e && dsh

// Failure modes: the plugin cannot start the workspace runtime, its bridge
// fails to authenticate, approval outcomes do not control writes, question
// answers fail to reach the model, or decisions are missing from the audit.
package e2e

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestBridge(t *testing.T) {
	work := shortTemp(t)
	ctx := t.Context()
	r := &report{t: t, title: "桥接 bundle e2e：审批卡与提问表单（SPEC 3.1）", file: "bridge.md"}
	defer r.write(fmt.Sprintf("@precinct/dsh · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	ans := &scriptedAnswerer{outcome: alrt.AllowedOnce}
	a := testApp(t, work, app.Config{AllowUnsigned: true, Answerer: ans, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}}})
	defer a.Close()
	var events []alrt.Event
	var evMu sync.Mutex
	a.OnEvent = func(_ string, e alrt.Event) {
		evMu.Lock()
		events = append(events, e)
		evMu.Unlock()
	}
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	needDSHPlugin(t, a)
	bridge := a.Bridge

	// Writes outside the workspace need escalation. The temp dir is writable
	// under workspace-write, so use a directory under the home directory.
	home, _ := os.UserHomeDir()
	outside, err := os.MkdirTemp(home, ".alcove-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(outside)

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e", "deepseek-v4-flash"); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(work, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(ctx, "桥接测试", ws)
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.OpenWorkspaceRuntime(ctx, w.ID, "dsh")
	r.step("通过 @precinct/dsh 拉起工作区运行时", err, "")
	if err != nil {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for !bridge.Attached(p.ID) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if !bridge.Attached(p.ID) {
		r.step("bundle 用一次性令牌回连并握手", errors.New("not attached after 10 s; stderr: "+p.Stderr(5)), "")
		return
	}
	r.step("bundle 用一次性令牌回连并握手", nil, "")

	// dsh offers escalation only for the exact command the sandbox just
	// denied, so the script runs it plainly first, then asks to escalate.
	// dsh's shell tool is bash on Unix and pwsh on Windows (Windows retest,
	// charter#9: there is no bash tool there).
	shellTool := "bash"
	if runtime.GOOS == "windows" {
		shellTool = "pwsh"
	}
	escalate := func(path string) []fakemodel.ToolCall {
		cmd := "touch " + path
		if runtime.GOOS == "windows" {
			cmd = "New-Item -ItemType File -Force -Path '" + path + "' | Out-Null"
		}
		return []fakemodel.ToolCall{
			{Name: shellTool, Input: map[string]any{"command": cmd, "description": "write outside the workspace"}},
			{Name: shellTool, Input: map[string]any{
				"command": cmd, "description": "write outside the workspace",
				"sandbox_permissions": "danger-full-access", "justification": "e2e: needs a write outside the workspace",
			}},
		}
	}
	run := fmt.Sprint(time.Now().UnixNano())

	// 1. Allowed.
	allowed := filepath.Join(outside, "allowed.txt")
	model.SetScript(escalate(allowed))
	err = turn(ctx, p, "allow-"+run)
	if err == nil {
		_, err = os.Stat(allowed)
	}
	if err != nil {
		evMu.Lock()
		t.Logf("tool results: %s\nstderr: %s", toolResults(events), p.Stderr(40))
		evMu.Unlock()
	}
	r.step("审批卡选\"允许一次\"：提权命令执行", err, approvalDetail(ans))

	// 2. Rejected.
	ans.mu.Lock()
	ans.outcome = alrt.Rejected
	ans.mu.Unlock()
	rejected := filepath.Join(outside, "rejected.txt")
	model.SetScript(escalate(rejected))
	err = turn(ctx, p, "reject-"+run)
	if err == nil {
		if _, serr := os.Stat(rejected); serr == nil {
			err = errors.New("command ran although rejected")
		}
	}
	r.step("审批卡选\"拒绝\"：命令不执行", err, "")

	// 3. Question form.
	model.SetScript([]fakemodel.ToolCall{{Name: "ask_user_question", Input: map[string]any{
		"questions": []any{map[string]any{"id": "color", "question": "Which colour?", "options": []any{
			map[string]any{"label": "Red (Recommended)"}, map[string]any{"label": "Blue"},
		}}},
	}}})
	err = turn(ctx, p, "ask-"+run)
	if err == nil {
		err = waitFor(func() bool {
			evMu.Lock()
			defer evMu.Unlock()
			return toolResultContains(events, "Blue")
		}, 5*time.Second)
	}
	detail := ""
	ans.mu.Lock()
	if len(ans.questions) > 0 && len(ans.questions[0].Questions) > 0 {
		detail = "问题：" + ans.questions[0].Questions[0].Question
	}
	ans.mu.Unlock()
	r.step("提问表单：回答经工具结果回到模型", err, detail)

	// 4. Every decision is on record.
	data, err := os.ReadFile(bridge.AuditLog)
	if err == nil {
		lines := strings.Count(strings.TrimSpace(string(data)), "\n") + 1
		if !strings.Contains(string(data), `"outcome":"allowed-once"`) || !strings.Contains(string(data), `"outcome":"rejected"`) || !strings.Contains(string(data), `"kind":"questions"`) {
			err = fmt.Errorf("audit log incomplete: %s", data)
		} else {
			detail = fmt.Sprintf("%d 条记录", lines)
		}
	}
	r.step("每个审批与回答都有本地记录", err, detail)

	// 5. A forged or reused token is refused.
	err = helloWith(bridge, "not-a-token")
	r.step("错误令牌被拒（-32012）", err, "")
}

func toolResults(events []alrt.Event) string {
	var out []string
	for _, e := range events {
		if strings.Contains(string(e.Params), `"tool/result"`) || strings.Contains(string(e.Params), `"approval/`) {
			out = append(out, string(e.Params))
		}
	}
	return strings.Join(out, "\n")
}

// helloWith dials the bridge endpoint and expects an unauthorized answer.
func helloWith(b *alrt.Bridge, token string) error {
	network := "unix"
	if runtime.GOOS == "windows" {
		return nil // dialing a pipe needs winio; covered on Windows by the bundle path
	}
	c, err := net.DialTimeout(network, b.Endpoint(), 2*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	fmt.Fprintf(c, `{"jsonrpc":"2.0","id":1,"method":"host.hello","params":{"protocol":"alcove-bridge/1","token":%q}}`+"\n", token)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return err
	}
	var m struct {
		Error *struct{ Code int } `json:"error"`
	}
	json.Unmarshal(line, &m)
	if m.Error == nil || m.Error.Code != -32012 {
		return fmt.Errorf("unexpected answer %s", line)
	}
	return nil
}

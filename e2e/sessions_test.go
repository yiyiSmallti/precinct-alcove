//go:build e2e

// End-to-end check of the session_export capability (Charter ADR 0013, S1
// host side): a plugin that owns an organization workspace hears
// onSessionChanged at each turn end, reads the conversation with
// sessions.read as gap-free, masked events (known secrets replaced by name,
// Gatehouse SECRET rules and personal data masked with the organization
// key, reasoning left out), approvals join the conversation and
// decisions.jsonl carries its repository id, and every sessions.* call on
// a workspace it does not own answers -32030. Writes e2e/report/sessions.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
)

func TestSessionExport(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "会话导出 e2e：session_export、onSessionChanged、sessions.read/list、本机脱敏、审批带会话 id（ADR 0013 S1）", file: "sessions.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	const (
		orgKey   = "orgkey-e2e-0123456789abcdef" // injected by the hook: a known secret
		fakeSK   = "sk-e2eFAKEKEY0123456789abcdefXYZ"
		phone    = "13812345678"
		thinkTel = "13900001111"
	)
	pub, priv, _ := ed25519.GenerateKey(nil)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	ans := &scriptedAnswerer{outcome: "allowed-once"}
	a := testApp(t, work, app.Config{
		TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		Answerer: ans, SidecarUI: rec,
	})
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.Sidecars.Services.Log = rec.log

	// Outside the workspace and outside the temp directories Index lets
	// a tool write to without asking (multiruntime_test.go does the same).
	home, _ := os.UserHomeDir()
	outside, err := os.MkdirTemp(home, ".alcove-sess-outside-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(outside) })
	outFile := filepath.Join(outside, "approved.txt")
	turnNo := 0
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Think = func(body []byte) string { return "想一想，备用电话 " + thinkTel }
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		s := string(body)
		if strings.Contains(s, "OUT:") && !strings.Contains(s, "tool_result") {
			return &fakemodel.ToolCall{Name: "write", Input: map[string]any{"file_path": outFile, "content": "outside-ok"}}, ""
		}
		turnNo++
		return nil, fmt.Sprintf("第 %d 回合完成。密钥 %s，组织令牌 %s，联系电话 %s。", turnNo, fakeSK, orgKey, phone)
	}

	orgDir := filepath.Join(work, "org-ws")
	os.MkdirAll(orgDir, 0o755)
	w, err := a.CreateWorkspace(ctx, "组织", orgDir)
	if err != nil {
		t.Fatal(err)
	}
	pDir := filepath.Join(work, "personal-ws")
	os.MkdirAll(pDir, 0o755)
	pw, err := a.CreateWorkspace(ctx, "个人", pDir)
	if err != nil {
		t.Fatal(err)
	}
	hookFile := filepath.Join(work, "hook.json")
	raw, _ := json.Marshal(map[string]any{
		"env":      map[string]string{"DEEPSEEK_API_KEY": orgKey, "DEEPSEEK_BASE_URL": model.URL},
		"provider": map[string]string{"route": "deepseek-official", "model": "deepseek-v4-flash"},
	})
	os.WriteFile(hookFile, raw, 0o600)
	key := base64.StdEncoding.EncodeToString([]byte("org-session-key-e2e-32-bytes!!!!"))
	redaction := map[string]any{"key": key, "kinds": map[string]string{}}
	calls, _ := json.Marshal([]map[string]any{
		{"method": "runtime.registerLaunchHook", "params": map[string]any{}},
		{"method": "workspace.attach", "params": map[string]any{"workspaceId": w.ID}},
		{"method": "sessions.configure", "params": map[string]any{"workspaceId": w.ID, "upload": "required", "notice": "这个工作区里的会话会上传到连廊（E2E 组织）"}},
		{"method": "sessions.list", "params": map[string]any{"workspaceId": pw.ID}},
		{"method": "sessions.read", "params": map[string]any{"workspaceId": pw.ID, "sessionId": "x", "fromSeq": 1, "redaction": redaction}},
		{"method": "sessions.configure", "params": map[string]any{"workspaceId": pw.ID, "upload": "required"}},
	})
	cmdDir := filepath.Join(work, "plugincmds")
	os.MkdirAll(cmdDir, 0o755)
	a.Sidecars.Env = []string{"FAKE_PLUGIN_CALLS=" + string(calls), "FAKE_PLUGIN_HOOK_FILE=" + hookFile, "FAKE_PLUGIN_CMDDIR=" + cmdDir}
	tgz := pack(t, work, "1.0.0", buildFakePlugin(t, work), func(pj map[string]any) {
		al := pj["alcove"].(map[string]any)
		al["capabilities"] = []any{"runtime_launch_hook", "provider_endpoint", "workspace_session", "session_export"}
		al["profiles"] = []any{"worker"}
		al["sidecar"] = map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"}
	})
	sg, _ := sig.Sign(tgz, priv)
	os.WriteFile(tgz+".sig", []byte(sg), 0o644)
	plan, err := a.Plugins.Prepare(ctx, tgz)
	if err == nil && !plan.OK() {
		err = fmt.Errorf("problems: %v", plan.Problems)
	}
	if err == nil {
		_, err = a.InstallPlugin(ctx, plan)
	}
	if err == nil {
		err = waitFor(func() bool { _, ok := rec.has("calls done"); return ok }, 30*time.Second)
	}
	var got []string
	for i := 0; i < 6 && err == nil; i++ {
		l, _ := rec.has(fmt.Sprintf("result %d ", i))
		got = append(got, l)
	}
	if err == nil && (got[2] != "result 2 ok {}" || got[3] != "result 3 err -32030" || got[4] != "result 4 err -32030" || got[5] != "result 5 err -32030") {
		err = fmt.Errorf("calls: %v", got)
	}
	r.step("个人工作区：插件调 sessions.list / read / configure 一律 -32030（宿主不留后门）", err, strings.Join(got[3:], " / "))

	notice, _ := a.SessionNotice(w.ID)
	pnotice, _ := a.SessionNotice(pw.ID)
	err = nil
	if notice != "这个工作区里的会话会上传到连廊（E2E 组织）" || pnotice != "" {
		err = fmt.Errorf("notice org=%q personal=%q", notice, pnotice)
	}
	r.step("提示行：组织工作区输入框上方显示插件给的提示，个人工作区没有", err, notice)

	// Three turns of a task in the organization workspace; the third
	// writes outside it, which needs an approval.
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "task-s1", Runtime: "index"}); err != nil {
		t.Fatal(err)
	}
	changed := func() []map[string]any {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		var out []map[string]any
		for _, l := range rec.logs {
			if strings.HasPrefix(l, "sessionChanged ") {
				var ev map[string]any
				json.Unmarshal([]byte(strings.TrimPrefix(l, "sessionChanged ")), &ev)
				out = append(out, ev)
			}
		}
		return out
	}
	turns := func() int {
		n := 0
		for _, ev := range changed() {
			if ev["reason"] == "turn" {
				n++
			}
		}
		return n
	}
	prompts := []string{"第一件事", "第二件事", "OUT: 把结果写到外面"}
	err = nil
	for i, p := range prompts {
		if _, err = a.Sidecars.Services.PromptSession(ctx, e2ePlugin, w.ID, "task-s1", p); err != nil {
			break
		}
		if err = waitFor(func() bool { return turns() >= i+1 }, 90*time.Second); err != nil {
			err = fmt.Errorf("turn %d: no onSessionChanged(turn)", i+1)
			break
		}
	}
	evs := changed()
	var sessionID string
	var seqs []float64
	for _, ev := range evs {
		if ev["reason"] == "turn" {
			seqs = append(seqs, ev["seq"].(float64))
		}
		if s, _ := ev["sessionId"].(string); s != "" {
			if sessionID != "" && s != sessionID {
				err = fmt.Errorf("two session ids: %s, %s", sessionID, s)
			}
			sessionID = s
		}
	}
	if err == nil && (len(seqs) < 3 || !(seqs[0] < seqs[1] && seqs[1] < seqs[2])) {
		err = fmt.Errorf("turn seqs %v", seqs)
	}
	if err == nil && len(sessionID) != 36 {
		err = fmt.Errorf("session id %q is not a UUID", sessionID)
	}
	r.step("组织工作区任务跑三回合：每回合结束收到 onSessionChanged(turn)，seq 递增，会话 id 是仓库自己的 UUID", err, fmt.Sprintf("sessionId=%s seq=%v", sessionID, seqs))

	// The plugin reads it all back.
	cmdN := 0
	call := func(method string, params map[string]any) (json.RawMessage, error) {
		cmdN++
		name := fmt.Sprintf("c%02d", cmdN)
		body, _ := json.Marshal(map[string]any{"method": method, "params": params})
		os.WriteFile(filepath.Join(cmdDir, name+".tmp"), body, 0o600)
		os.Rename(filepath.Join(cmdDir, name+".tmp"), filepath.Join(cmdDir, name+".json"))
		var line string
		if err := waitFor(func() bool { l, ok := rec.has("cmd " + name + " "); line = l; return ok }, 30*time.Second); err != nil {
			return nil, fmt.Errorf("%s: no answer", method)
		}
		rest := strings.TrimPrefix(line, "cmd "+name+" ")
		if strings.HasPrefix(rest, "err ") {
			return nil, errors.New(rest)
		}
		return json.RawMessage(strings.TrimPrefix(rest, "ok ")), nil
	}
	type page struct {
		Manifest  map[string]any   `json:"manifest"`
		Events    []map[string]any `json:"events"`
		LastSeq   int              `json:"lastSeq"`
		More      bool             `json:"more"`
		Redaction struct {
			Version string         `json:"version"`
			Hits    map[string]int `json:"hits"`
		} `json:"redaction"`
	}
	var pg page
	out, err := call("sessions.read", map[string]any{"workspaceId": w.ID, "sessionId": sessionID, "fromSeq": 1, "redaction": redaction})
	if err == nil {
		err = json.Unmarshal(out, &pg)
	}
	text := string(out)
	if err == nil {
		for i, ev := range pg.Events {
			if int(ev["seq"].(float64)) != i+1 {
				err = fmt.Errorf("event %d has seq %v", i, ev["seq"])
				break
			}
		}
	}
	if err == nil && (pg.LastSeq != len(pg.Events) || pg.More || pg.Manifest["id"] != sessionID || pg.Manifest["workspace"] != w.ID) {
		err = fmt.Errorf("lastSeq=%d events=%d more=%v manifest=%v", pg.LastSeq, len(pg.Events), pg.More, pg.Manifest)
	}
	r.step("sessions.read：清单 + 事件，seq 从 1 连续到 lastSeq", err, fmt.Sprintf("%d 条事件，清单 %v", len(pg.Events), pg.Manifest["kind"]))

	err = nil
	for _, leak := range []string{fakeSK, orgKey, phone, thinkTel} {
		if strings.Contains(text, leak) {
			err = fmt.Errorf("leaked %q", leak)
		}
	}
	for _, want := range []string{"«secret:DEEPSEEK_API_KEY»", "{{SECRET_", "{{PHONE_"} {
		if err == nil && !strings.Contains(text, want) {
			err = fmt.Errorf("no %q in %s", want, text)
		}
	}
	if err == nil && (pg.Redaction.Hits["SECRET"] < 3 || pg.Redaction.Hits["KNOWN_SECRET"] < 3 || pg.Redaction.Hits["PHONE"] < 3) {
		err = fmt.Errorf("hits %v", pg.Redaction.Hits)
	}
	r.step("本机脱敏：假 sk- 密钥成 {{SECRET_…}}、手机号成 {{PHONE_…}}、钩子注入的密钥按名字替换，原文一处都不出现", err, fmt.Sprintf("规则 %s，命中 %v", pg.Redaction.Version, pg.Redaction.Hits))

	err = nil
	var reasoning, omitted int
	for _, ev := range pg.Events {
		if ev["type"] == "reasoning" {
			reasoning++
			if ev["omitted"] == true && ev["text"] == nil {
				omitted++
			}
		}
	}
	if reasoning == 0 || omitted != reasoning {
		err = fmt.Errorf("reasoning %d, omitted %d", reasoning, omitted)
	}
	r.step("思考内容缺省不传：reasoning 事件只留占位，seq 不断", err, fmt.Sprintf("%d 条思考", reasoning))

	err = nil
	var approval map[string]any
	for _, ev := range pg.Events {
		if ev["type"] == "approval" {
			approval = ev
		}
	}
	if approval == nil || approval["outcome"] != "allow" || approval["answeredIn"] != "alcove" {
		dec, _ := os.ReadFile(filepath.Join(a.Layout.Logs(), "decisions.jsonl"))
		err = fmt.Errorf("approval event %v; decisions.jsonl: %s", approval, dec)
	}
	if err == nil {
		dec, _ := os.ReadFile(filepath.Join(a.Layout.Logs(), "decisions.jsonl"))
		if !strings.Contains(string(dec), `"sessionId":"`+sessionID+`"`) || !strings.Contains(string(dec), `"workspaceId":"`+w.ID+`"`) {
			err = fmt.Errorf("decisions.jsonl has no session id: %s", dec)
		}
	}
	r.step("审批：越界写的审批作为 approval 事件进这个会话，decisions.jsonl 那一行带 workspaceId 和 sessionId", err, fmt.Sprint(approval["tool"], " → ", approval["outcome"]))

	var small page
	out, err = call("sessions.read", map[string]any{"workspaceId": w.ID, "sessionId": sessionID, "fromSeq": 3, "limit": 2, "redaction": redaction})
	if err == nil {
		err = json.Unmarshal(out, &small)
	}
	if err == nil && (len(small.Events) != 2 || small.Events[0]["seq"].(float64) != 3 || !small.More) {
		err = fmt.Errorf("page %v more=%v", small.Events, small.More)
	}
	var list struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err == nil {
		out, err = call("sessions.list", map[string]any{"workspaceId": w.ID})
	}
	if err == nil {
		err = json.Unmarshal(out, &list)
	}
	if err == nil && (len(list.Sessions) != 1 || list.Sessions[0]["sessionId"] != sessionID || int(list.Sessions[0]["seq"].(float64)) != pg.LastSeq || list.Sessions[0]["taskId"] != "task-s1") {
		err = fmt.Errorf("list %v", list.Sessions)
	}
	r.step("分页与对账：fromSeq/limit 翻页带 more，sessions.list 给出会话与最新 seq", err, "")

	// The ledger holds no known secret even on disk, and a runtime that
	// exited (its injected token no longer in any running process) still
	// reads back masked.
	ledger := filepath.Join(a.Layout.Root, "session-export", w.ID, sessionID+".jsonl")
	err = nil
	if b, rerr := os.ReadFile(ledger); rerr != nil {
		err = rerr
	} else if strings.Contains(string(b), orgKey) || !strings.Contains(string(b), "«secret:DEEPSEEK_API_KEY»") {
		err = errors.New("the ledger on disk holds the injected token")
	}
	if err == nil {
		a.Runtimes.StopWorkspace(w.Profile, w.Dir)
		err = waitFor(func() bool { return len(a.Runtimes.Keys()) == 0 }, 15*time.Second)
	}
	if err == nil {
		out, err = call("sessions.read", map[string]any{"workspaceId": w.ID, "sessionId": sessionID, "fromSeq": 1, "redaction": redaction})
		if err == nil && strings.Contains(string(out), orgKey) {
			err = errors.New("read after the runtime exited shows the injected token")
		}
	}
	r.step("账本落盘前已按名字替换钩子注入的密钥；运行时退出后再读仍不出现原文", err, "")

	// A crash between the ledger write and the index write: the ledger has
	// an event the index does not count, and a torn last line. After a
	// restart (a new Store on the same folder) the next event takes the
	// seq after the ledger's, never one already there.
	err = nil
	lines := func() []int {
		b, _ := os.ReadFile(ledger)
		var seqs []int
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var h struct {
				Seq int `json:"seq"`
			}
			if json.Unmarshal([]byte(l), &h) != nil {
				return append(seqs, -1)
			}
			seqs = append(seqs, h.Seq)
		}
		return seqs
	}
	before := lines()
	last := before[len(before)-1]
	f, ferr := os.OpenFile(ledger, os.O_APPEND|os.O_WRONLY, 0)
	if ferr != nil {
		t.Fatal(ferr)
	}
	fmt.Fprintf(f, "{\"seq\":%d,\"type\":\"notice\",\"text\":\"written before the crash\"}\n{\"seq\":%d,\"ty", last+1, last+2)
	f.Close()
	restarted := &sessexport.Store{Dir: filepath.Join(a.Layout.Root, "session-export")}
	got2, aerr := restarted.AppendEvent(w.ID, "task-s1", map[string]any{"type": "notice", "text": "after the restart"}, sessexport.Meta{})
	after := lines()
	switch {
	case aerr != nil:
		err = aerr
	case got2.Seq != last+2:
		err = fmt.Errorf("new event seq %d, want %d", got2.Seq, last+2)
	case len(after) != len(before)+2 || after[len(after)-2] != last+1 || after[len(after)-1] != last+2:
		err = fmt.Errorf("ledger seqs %v", after[len(before)-1:])
	}
	r.step("崩溃恢复：账本已写、索引未写时，重启后接着账本尾的 seq 编号，残行截掉，不重号", err, fmt.Sprintf("账本尾 %v", after[max(len(after)-3, 0):]))

	// A personal workspace's task is never folded or written.
	// A personal workspace runs on the member's own credential.
	if _, err := a.Creds.Add("个人模型", "deepseek-official", model.URL, "sk-e2e-personal", ""); err != nil {
		t.Fatal(err)
	}
	p, err := a.OpenWorkspace(ctx, pw.ID)
	if err == nil {
		before := len(changed())
		if err = turn(ctx, p, "chat-personal"); err == nil {
			time.Sleep(time.Second)
			if len(changed()) != before {
				err = errors.New("a personal turn was announced")
			}
		}
	}
	if err == nil {
		if _, serr := os.Stat(filepath.Join(a.Layout.Root, "session-export", pw.ID)); serr == nil {
			err = errors.New("a personal workspace has a ledger")
		}
	}
	r.step("个人工作区的会话不进账本、不发通知", err, "")

	// Detaching the organization workspace drops its ledger, and nothing
	// written late (the runtime's last events) brings it back.
	orgLedger := filepath.Join(a.Layout.Root, "session-export", w.ID)
	_, err = call("workspace.detach", map[string]any{"workspaceId": w.ID})
	if err == nil {
		time.Sleep(2 * time.Second)
		if _, serr := os.Stat(orgLedger); serr == nil {
			err = errors.New("the ledger is still there after detach")
		}
	}
	r.step("工作区脱离组织：账本删除，之后迟到的写入不会把它建回来", err, "")
}

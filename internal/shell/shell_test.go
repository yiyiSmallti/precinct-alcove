package shell

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type memSecrets struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *memSecrets) Set(k string, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[k] = v
	return nil
}

func (s *memSecrets) Get(k string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.m[k]; ok {
		return v, nil
	}
	return nil, credentials.ErrNotFound
}

func (s *memSecrets) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, k)
	return nil
}

func newShell(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	index := filepath.Join(t.TempDir(), "index.js")
	if err := os.WriteFile(index, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// The window's computer has a person's name, as a Mac's does (「小林的Mac
	// mini」), not whatever the machine running the tests is called: the
	// screens show it in the sidebar's foot and on every bot.
	data := t.TempDir()
	raw := make([]byte, 16)
	rand.Read(raw)
	id, _ := json.Marshal(map[string]any{"id": hex.EncodeToString(raw), "createdAt": time.Now().UTC(), "device": "小林的Mac mini"})
	if err := os.WriteFile(filepath.Join(data, "identity.json"), id, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := app.New(app.Config{DataDir: data, AlcoveVersion: "0.1.0", IndexBin: index, Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	// Many tests act on the tasks' rows in the sidebar; that they are folded
	// until asked for is TestTasksFoldedUntilOpened's.
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.Interface.TasksOpen = true
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	s := New(a)
	// The bots' faces hold still, each in its mood's pose: a screen comes
	// out the same every run.
	s.faces.still = true
	// Runs before t.TempDir removes the data directory.
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	t.Cleanup(func() {
		// Loading the contacts opens the scheduler's log, in the background:
		// a short test would end while its folder is being made. Bounded, as
		// a test's own Post may never run what ends the loading.
		for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			s.mu.Lock()
			loading := s.bots.loading
			s.mu.Unlock()
			if !loading {
				return
			}
		}
	})
	s.Load()
	// loadContacts reads the board in the background, which opens the
	// scheduler's journal: let it finish before t.TempDir removes the data
	// directory, or RemoveAll races the write and fails.
	t.Cleanup(func() {
		for {
			s.mu.Lock()
			done := !s.bots.loading && !s.bots.again
			s.mu.Unlock()
			if done {
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	return s, ui.NewTester(s.View, 1100, 760)
}

// offSettings leaves the settings a shell with no workspace opens on: they
// put the sidebar away, and a test of the sidebar starts on 看板.
func offSettings(s *Shell) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page == PageSettings {
		s.page = PageTasks
	}
}

// until waits for cond, checked under the shell's lock, redrawing as it goes.
func until(t *testing.T, tt *ui.Tester, s *Shell, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; {
		s.mu.Lock()
		ok := cond()
		s.mu.Unlock()
		tt.Frame()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSettingsAddCredential(t *testing.T) {
	// The service's model listing, local.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[{"id":"deepseek-v4-pro","context_window":96000},{"id":"deepseek-v4-flash"}]}`))
	}))
	defer srv.Close()
	s, tt := newShell(t)
	tt.Frame()
	tt.Click("模型服务")
	tt.Frame()
	// No connected services yet: the page goes straight to the list of
	// services to add (the empty-state sentence was dropped in c894b82).
	if len(s.creds) != 0 || !tt.HasText("添加服务") {
		t.Fatalf("no service list to add from; texts: %v", tt.Texts())
	}
	if err := tt.Click("DeepSeek"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("连接 DeepSeek") {
		t.Fatalf("no form; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	s.form.label, s.form.key, s.form.baseURL = "DeepSeek 个人", "sk-test", srv.URL
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(s.creds) == 1 && s.settings.DefaultCredential != "" })
	if !tt.HasText("DeepSeek 个人") || !tt.HasText("默认") {
		t.Errorf("credential not listed as in use: %v", tt.Texts())
	}
	s.mu.Lock()
	cleared := s.form.key == ""
	s.mu.Unlock()
	if !cleared {
		t.Error("key left in the form")
	}
	// Saving opens the picker on the service's own list.
	until(t, tt, s, func() bool {
		m := s.picks[s.creds[0].ID]
		return m != nil && !m.fetching
	})
	if !tt.HasText("2 个可用 · 已选 2 个") {
		t.Errorf("picker not filled from the listing: %v", tt.Texts())
	}
	// And the service's line, behind the picker, counts the same list.
	if !tt.HasText("共 2 个模型 · 已选 2 个") {
		t.Errorf("the listing's total is not on the service's line: %v", tt.Texts())
	}
	// The window the listing states replaces the catalog's 1M for this
	// credential; the model it does not state one for keeps the catalog's.
	if !tt.HasText("96K · 思考：关闭/低/高/极限") || !tt.HasText("1M · 思考：关闭/低/高/极限") {
		t.Errorf("reported window not shown: %v", tt.Texts())
	}
}

// A local gateway that checks no key: the custom endpoint saves without
// one, nothing goes to the keychain, and the runtime still gets a key.
// A listed service keeps requiring its key, and the form says what is left.
func TestSettingsAddKeylessGateway(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1100, 1100) // the custom form runs past 760
	tt.Frame()
	tt.Click("模型服务")
	tt.Frame()
	if err := tt.Click("DeepSeek"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// A fresh form is not wrong yet: what is left shows once typing starts.
	if tt.HasText("还要填：名称、API 密钥") {
		t.Fatalf("an untouched form already lists what is missing: %v", tt.Texts())
	}
	s.mu.Lock()
	s.form.label = "DeepSeek 个人"
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("还要填：API 密钥") {
		t.Fatalf("listed service does not ask for its key: %v", tt.Texts())
	}
	for _, label := range []string{"换服务商", "自定义（兼容接口）"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	s.mu.Lock()
	s.form.label = "本地网关"
	s.mu.Unlock()
	tt.Frame()
	// That a local gateway may leave the key empty is now the key field's
	// placeholder, which the tester does not see; saving without a key is
	// checked below.
	if !tt.HasText("还要填：接口地址、模型") {
		t.Fatalf("custom form does not say what is left: %v", tt.Texts())
	}
	s.mu.Lock()
	s.form.label, s.form.baseURL, s.form.model = "本地网关", "http://127.0.0.1:3425/v1", "deepseek-flash"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(s.creds) == 1 })
	id := s.creds[0].ID
	if _, err := s.App.Creds.Secrets.Get("credential/" + id); !errors.Is(err, credentials.ErrNotFound) {
		t.Errorf("keychain entry for a keyless gateway: %v", err)
	}
	_, _, env, err := s.App.Creds.LaunchEnv(id)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := credentials.ProviderOf(credentials.Custom)
	if !slices.Contains(env, p.KeyEnv+"=alcove-no-key") {
		t.Errorf("runtime env has no key: %v", env)
	}
}

// openWorkspace makes a workspace page bound to runtime rt without starting
// dsh.
func openWorkspace(s *Shell, rt string) *wsView {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := workspace.Workspace{ID: "w1", Name: "项目 A", Dir: os.TempDir(), Profile: "ws-w1"}
	s.workspaces = append(s.workspaces, w)
	v := s.view("w1")
	v.runtimeID = rt
	s.byRuntime[rt] = "w1"
	s.focus("w1")
	return v
}

func TestConversationFromRuntimeEvents(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	// The recorded turn of the events package, under a task's session id:
	// the task shows up in the sidebar on its first event.
	const sid = "chat-0001"
	f, err := os.Open("../runtime/events/testdata/turn.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		method, params, _ := strings.Cut(sc.Text(), " ")
		params = strings.ReplaceAll(params, `"sessionId":"s1"`, `"sessionId":"`+sid+`"`)
		s.OnEvent("rt1", alrt.Event{Method: method, Params: json.RawMessage(params)})
	}
	tt.Frame()
	s.mu.Lock()
	tk := v.tasks[sid]
	s.mu.Unlock()
	if tk == nil {
		t.Fatalf("no task for the session; texts: %v", tt.Texts())
	}
	// The sidebar no longer lists sessions (IA v2): the task's own page
	// opens on it, named by the first message.
	s.mu.Lock()
	s.openTask(v, sid)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("do it") {
		t.Errorf("the task is not named by its first message: %v", tt.Texts())
	}
	// The two calls are over and the reply came after them: the turn's work
	// stays open under one line over the reply until the next turn starts,
	// the calls one line in it, which opens on a click; each step in it says
	// what it did, the command in its own words.
	if !tt.HasText("共 2 步") || tt.HasText("运行命令") || !tt.HasText("写了 hello.txt，step 1") {
		t.Errorf("finished steps not folded; texts: %v", tt.Texts())
	}
	clickLine(t, tt, "写了 hello.txt")
	tt.Frame()
	for _, want := range []string{"hello.txt", "step 1", "done after 2 tool calls"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q; texts: %v", want, tt.Texts())
		}
	}
	s.mu.Lock()
	n := len(tk.session.Entries)
	s.mu.Unlock()
	if n != 4 {
		t.Errorf("%d entries", n)
	}
	// Events of another runtime do not reach this workspace, and sessions
	// Alcove did not start are not listed.
	s.OnEvent("rt2", alrt.Event{Method: "session.status", Params: json.RawMessage(`{"sessionId":"` + sid + `","status":"running"}`)})
	s.OnEvent("rt1", alrt.Event{Method: "session.status", Params: json.RawMessage(`{"sessionId":"sub-1","status":"running"}`)})
	s.mu.Lock()
	running, n := tk.session.Running(), len(v.tasks)
	s.mu.Unlock()
	if running || n != 1 {
		t.Errorf("running=%v tasks=%d", running, n)
	}
	// The index and the transcript survive a restart.
	until(t, tt, s, func() bool {
		l, _ := s.App.Tasks.List("w1")
		return len(l) == 1 && l[0].Title == "do it"
	})
	until(t, tt, s, func() bool {
		var snap events.Snapshot
		return s.App.Tasks.LoadTranscript("w1", sid, &snap) == nil && len(snap.Entries) == 4
	})
	// A new window (after a restart) shows the task with its transcript.
	s2 := New(s.App)
	s2.Load()
	s2.mu.Lock()
	s2.workspaces = append(s2.workspaces, workspace.Workspace{ID: "w1", Name: "项目 A", Dir: os.TempDir()})
	s2.index["w1"], _ = s.App.Tasks.List("w1")
	v2 := s2.view("w1")
	n2 := 0
	if tk2 := v2.tasks[sid]; tk2 != nil {
		n2 = len(tk2.session.Entries)
	}
	s2.mu.Unlock()
	if n2 != 4 {
		t.Errorf("after restart: %d entries", n2)
	}
}

func TestApprovalCard(t *testing.T) {
	s, tt := newShell(t)
	openWorkspace(s, "rt1")
	got := make(chan string, 1)
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", ToolName: "bash",
			Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "要在工作区外写文件", "en": "Write outside"}})
		got <- out
	}()
	until(t, tt, s, func() bool { return len(s.views["w1"].approvals) == 1 })
	if !tt.HasText("要在工作区外写文件") {
		t.Fatalf("card missing: %v", tt.Texts())
	}
	if err := tt.Click("允许"); err != nil {
		t.Fatal(err)
	}
	if out := <-got; out != alrt.AllowedOnce {
		t.Errorf("outcome %q", out)
	}
	until(t, tt, s, func() bool { return len(s.views["w1"].approvals) == 0 })

	// A runtime with no window is denied, and an exiting runtime cancels
	// what it asked.
	if out, _ := s.Approve(context.Background(), "nobody", alrt.ApprovalRequest{}); out != alrt.Rejected {
		t.Errorf("unknown runtime: %q", out)
	}
	go func() {
		out, _ := s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{ToolName: "bash", Reason: "x"})
		got <- out
	}()
	until(t, tt, s, func() bool { return len(s.views["w1"].approvals) == 1 })
	s.OnExit(alrt.Key{}, "rt1", nil)
	if out := <-got; out != alrt.Cancelled {
		t.Errorf("after exit: %q", out)
	}
}

func TestQuestionForm(t *testing.T) {
	s, tt := newShell(t)
	openWorkspace(s, "rt1")
	var q alrt.Question
	json.Unmarshal([]byte(`{"id":"q1","question":"用哪个数据库？","options":[{"label":"Postgres"},{"label":"SQLite"}]}`), &q)
	got := make(chan []alrt.Answer, 1)
	go func() {
		ans, _ := s.AnswerQuestions(context.Background(), "rt1", alrt.QuestionRequest{RequestID: "r2", Questions: []alrt.Question{q}})
		got <- ans
	}()
	until(t, tt, s, func() bool { return len(s.views["w1"].questions) == 1 })
	if err := tt.Click("SQLite"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("提交"); err != nil {
		t.Fatal(err)
	}
	ans := <-got
	if len(ans) != 1 || ans[0].ID != "q1" || len(ans[0].Selected) != 1 || ans[0].Selected[0] != "SQLite" {
		t.Errorf("answers %+v", ans)
	}
}

var _ = events.User

func TestMultiSelectQuestion(t *testing.T) {
	s, tt := newShell(t)
	openWorkspace(s, "rt1")
	var q alrt.Question
	json.Unmarshal([]byte(`{"id":"q1","question":"要哪些功能？","multiSelect":true,"options":[{"label":"登录"},{"label":"搜索"},{"label":"导出"}]}`), &q)
	got := make(chan []alrt.Answer, 1)
	go func() {
		ans, _ := s.AnswerQuestions(context.Background(), "rt1", alrt.QuestionRequest{RequestID: "r3", Questions: []alrt.Question{q}})
		got <- ans
	}()
	until(t, tt, s, func() bool { return len(s.views["w1"].questions) == 1 })
	for _, l := range []string{"登录", "导出"} {
		if err := tt.Click(l); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if err := tt.Click("提交"); err != nil {
		t.Fatal(err)
	}
	ans := <-got
	if len(ans) != 1 || strings.Join(ans[0].Selected, ",") != "登录,导出" {
		t.Errorf("answers %+v", ans)
	}
}

func TestStartFailedRefusesTasks(t *testing.T) {
	s, _ := newShell(t)
	openWorkspace(s, "rt1")
	s.StartFailed(errors.New("listen: path too long"))
	s.mu.Lock()
	v := s.views["w1"]
	s.send(v, nil, "hi")
	n, msg, notice := len(v.tasks), v.err, s.notice
	s.mu.Unlock()
	if n != 0 || !strings.Contains(msg, "path too long") || notice == "" {
		t.Errorf("tasks=%d err=%q notice=%q", n, msg, notice)
	}
}

func TestExportDiagnostics(t *testing.T) {
	s, tt := newShell(t)
	out := filepath.Join(t.TempDir(), "diag.zip")
	s.SaveFile = func(string) (string, error) { return out, nil }
	if _, err := s.App.Creds.Add("k", "deepseek-official", "", "sk-shell-diag-123456", ""); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	s.mu.Unlock()
	tt.Frame()
	// The last group of a long page, below the fold of the app's own window:
	// it is scrolled to, as a person does.
	reveal(t, tt, "高级与诊断")
	if err := tt.Click("高级与诊断"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	reveal(t, tt, "导出诊断包…")
	if err := tt.Click("导出诊断包…"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return strings.HasPrefix(s.diagStatus, "已导出") })
	b, err := os.ReadFile(out)
	if err != nil || len(b) == 0 || bytes.Contains(b, []byte("sk-shell-diag-123456")) {
		t.Errorf("bundle %d bytes, err %v", len(b), err)
	}
}

// Enter in the composer sends the draft; Shift+Enter breaks the line.
func TestComposerEnterSends(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("第一行")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("第二行")
	tt.Frame()
	s.mu.Lock()
	draft, sent := v.draft, len(v.tasks)
	s.mu.Unlock()
	if draft != "第一行\n第二行" || sent != 0 {
		t.Fatalf("after Shift+Enter: draft %q, %d tasks", draft, sent)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s.mu.Lock()
	draft, sent = v.draft, len(v.tasks)
	s.mu.Unlock()
	if draft != "" || sent != 1 {
		t.Fatalf("after Enter: draft %q, %d tasks", draft, sent)
	}
}

// The run panel over the composer slides the thinking effort among the
// model's stops with the keys, saving each one reached.
func TestRunPanelEffort(t *testing.T) {
	s, tt := newShell(t)
	// Stored, as each save reloads the credentials.
	cr, err := s.App.Creds.Add("DeepSeek", "deepseek-official", "", "sk-test", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.creds = []credentials.Credential{*cr}
	s.mu.Unlock()
	openWorkspace(s, "rt1")
	tt.Frame()
	if err := tt.Click("模型与思考强度"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("调整思考强度"); err != nil {
		t.Fatal(err)
	}
	// A click on the track's middle picks its middle stop, 低; the arrows
	// then go on to 高 and 极限.
	tt.Frame()
	for i, want := range []string{"low", "high", "max"} {
		if i > 0 {
			tt.Key(0, ui.KeyRight)
		}
		tt.Frame()
		s.mu.Lock()
		got := s.settings.ReasoningEffort
		s.mu.Unlock()
		if got != want {
			t.Fatalf("effort %q, want %q ", got, want)
		}
	}
}

// The run panel's context size is a menu of the sizes the model takes; one
// chosen is stored on the credential.
func TestRunPanelContextSize(t *testing.T) {
	s, tt := newShell(t)
	cr, err := s.App.Creds.Add("DeepSeek", "deepseek-official", "", "sk-test", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.creds = []credentials.Credential{*cr}
	s.mu.Unlock()
	openWorkspace(s, "rt1")
	tt.Frame()
	for _, step := range []string{"模型与思考强度", "上下文上限", "128K"} {
		if err := tt.Click(step); err != nil {
			t.Fatalf("click %s: %v", step, err)
		}
		tt.Frame()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := s.App.Creds.Get(cr.ID)
		if err == nil && got.Context["deepseek-v4-pro"] == 128000 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("context %v, err %v", got.Context, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// While a task is running, the composer lets the user choose between queueing
// messages behind the active turn or sending immediately (steer on Index,
// stop-then-send on other runtimes), and shows queued items with promote/remove
// controls.
func TestRunningTaskQueueAndImmediateSend(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	const sid = "chat-run1"
	s.OnEvent("rt1", alrt.Event{
		Method: "session.event",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","event":{"type":"user/message","seq":1,"data":{"id":"u1","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"初始任务"}]}}}`),
	})
	s.OnEvent("rt1", alrt.Event{
		Method: "session.status",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","status":"running"}`),
	})
	s.mu.Lock()
	v.tasks[sid].meta.Runtime = alrt.KindIndex
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	s.openTask(v, sid)
	s.mu.Unlock()
	tt.Frame()

	// The running composer is the box and its send/stop alone: Enter queues,
	// and the old 排队 and 立即发送 buttons are gone with the queue's own
	// list above the box.
	for _, gone := range []string{"排队", "立即发送"} {
		if tt.HasText(gone) {
			t.Fatalf("%q is still in the composer; texts: %v", gone, tt.Texts())
		}
	}

	// Enter queues a message instead of replacing or losing it.
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("第一条排队")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	// Enter queues a second one the same way.
	tt.Type("第二条排队")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	s.mu.Lock()
	tk := v.tasks[sid]
	qlen := len(tk.queued)
	q0, q1 := "", ""
	if qlen == 2 {
		q0, q1 = tk.queued[0].text, tk.queued[1].text
	}
	s.mu.Unlock()
	if qlen != 2 || q0 != "第一条排队" || q1 != "第二条排队" {
		t.Fatalf("queued = %d (%q, %q), want 2", qlen, q0, q1)
	}
	if !tt.HasText("第一条排队") || !tt.HasText("第二条排队") {
		t.Fatalf("queued messages not rendered; texts: %v", tt.Texts())
	}

	// 撤回编辑 puts the first back in the box: it leaves the queue there to
	// be edited and sent again.
	if err := tt.Click("撤回编辑"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	qlen = len(tk.queued)
	remaining := ""
	if qlen == 1 {
		remaining = tk.queued[0].text
	}
	back := tk.input
	tk.input = ""
	s.mu.Unlock()
	if qlen != 1 || remaining != "第二条排队" || back != "第一条排队" {
		t.Fatalf("after 撤回编辑: queued = %d (%q), input %q; want 1 (第二条排队) and 第一条排队 back in the box", qlen, remaining, back)
	}

	// 插入 asks first, for a message put in cannot be taken back; the second
	// 插入 hands the queued message to the running turn at once: with no
	// workspace in App.Workspaces the async send fails and puts it back at
	// the front of the queue rather than losing it.
	if err := tt.Click("插入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("插入"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		return tk.err != "" && len(tk.queued) == 1 && tk.queued[0].text == "第二条排队"
	})
	s.mu.Lock()
	tk.err = ""
	s.mu.Unlock()

	// Cmd+Enter triggers immediate send (Index uses mid-turn steer); with no
	// workspace in App.Workspaces the async send reports an error, clears
	// steering, and preserves the text at the front of the queue so it is not lost.
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("马上插队")
	tt.Key(ui.Cmd, ui.KeyEnter)
	s.mu.Lock()
	inputAfter := tk.input
	s.mu.Unlock()
	if inputAfter != "" {
		t.Fatalf("Cmd+Enter did not clear input: %q", inputAfter)
	}
	until(t, tt, s, func() bool {
		return tk.err != "" && len(tk.steering) == 0 && len(tk.queued) == 2 && tk.queued[0].text == "马上插队"
	})
	// Drop the restored steer item so the queue returns to just 第二条排队 for
	// the following stop / completion checks.
	s.mu.Lock()
	tk.queued = tk.queued[1:]
	s.mu.Unlock()

	// While a steered message is in flight, the UI shows 即将插入, and clears
	// it as soon as the runtime emits the matching user/message event.
	s.mu.Lock()
	tk.err = ""
	tk.steering = append(tk.steering, "马上插队")
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("即将插入") || !tt.HasText("马上插队") {
		t.Fatalf("expected steering indicator in UI; texts: %v", tt.Texts())
	}
	s.OnEvent("rt1", alrt.Event{
		Method: "session.event",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","event":{"type":"user/message","seq":2,"data":{"id":"u2","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"马上插队"}]}}}`),
	})
	tt.Frame()
	s.mu.Lock()
	stLen := len(tk.steering)
	s.mu.Unlock()
	if stLen != 0 || tt.HasText("即将插入") {
		t.Fatalf("steering not cleared after user/message: stLen=%d", stLen)
	}

	// Stopping the turn keeps queued messages intact (not auto-dispatched).
	s.mu.Lock()
	tk.stopping = true
	s.mu.Unlock()
	s.OnEvent("rt1", alrt.Event{
		Method: "session.status",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","status":"idle"}`),
	})
	tt.Frame()
	s.mu.Lock()
	qlen = len(tk.queued)
	s.mu.Unlock()
	if qlen != 1 {
		t.Fatalf("stop should preserve queued messages, got %d", qlen)
	}

	// Completing a turn normally auto-drains the next queued message; when
	// async local dispatch fails (no workspace in App.Workspaces), the message
	// is restored to the front of the queue rather than lost.
	s.OnEvent("rt1", alrt.Event{
		Method: "session.status",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","status":"running"}`),
	})
	tt.Frame()
	s.OnEvent("rt1", alrt.Event{
		Method: "session.event",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","event":{"type":"turn/end","seq":3,"data":{"reason":{"kind":"completed"}}}}`),
	})
	s.OnEvent("rt1", alrt.Event{
		Method: "session.status",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","status":"idle"}`),
	})
	until(t, tt, s, func() bool {
		return tk.err != "" && len(tk.queued) == 1 && tk.queued[0].text == "第二条排队"
	})

	// Non-Index runtimes stop the active turn and dispatch pendingImmediate
	// once the session becomes idle; consecutive immediate sends while
	// stopping coalesce without issuing a second cancel, and runtime exit
	// recovers pendingImmediate back into the actionable queue.
	s.mu.Lock()
	tk.meta.Runtime = "codex"
	tk.queued = nil
	tk.err = ""
	s.mu.Unlock()
	s.OnEvent("rt1", alrt.Event{
		Method: "session.status",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","status":"running"}`),
	})
	tt.Frame()
	s.mu.Lock()
	tk.stopping = true
	s.sendImmediately(v, tk, "第一次立即")
	s.sendImmediately(v, tk, "第二次立即")
	pending := tk.pendingImmediate
	qlen = len(tk.queued)
	q0 = ""
	if qlen == 1 {
		q0 = tk.queued[0].text
	}
	s.mu.Unlock()
	if pending != "第二次立即" || qlen != 1 || q0 != "第一次立即" {
		t.Fatalf("coalesced immediate: pending=%q queued=%d (%q)", pending, qlen, q0)
	}
	tt.Frame()
	if !tt.HasText("即将发送") {
		t.Fatalf("expected 即将发送 indicator for non-Index immediate send; texts: %v", tt.Texts())
	}
	// Runtime exit recovers pendingImmediate into the queue instead of leaving
	// it stuck.
	s.mu.Lock()
	tk.runtimeID = "rt1"
	s.onExitLocal(alrt.Key{Kind: "codex"}, "rt1", errors.New("boom"))
	pending = tk.pendingImmediate
	qlen = len(tk.queued)
	q0 = ""
	if qlen > 0 {
		q0 = tk.queued[0].text
	}
	s.mu.Unlock()
	if pending != "" || qlen != 2 || q0 != "第二次立即" {
		t.Fatalf("after runtime exit: pending=%q queued=%d head=%q", pending, qlen, q0)
	}
}

// Remote runtime events delivered via OnMeshNotification must apply the same
// steering acknowledgement and queue/pendingImmediate transitions as local tasks.
func TestRemoteRunningTaskQueueTransitions(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	const (
		devID = "dev-remote"
		sid   = "chat-rem1"
	)
	s.mu.Lock()
	s.remote.activeID = devID
	tk := s.addTask(v, tasks.Task{ID: sid, Title: "远程任务", Runtime: alrt.KindIndex})
	tk.session.Status = "running"
	tk.steering = []string{"远程插队"}
	tk.queued = []queuedMsg{{id: "q1", text: "远程排队"}}
	s.mu.Unlock()

	push := func(method, params string) {
		raw, _ := json.Marshal(mesh.EventPush{
			WorkspaceID: v.ws.ID,
			Event:       alrt.Event{Method: method, Params: json.RawMessage(params)},
		})
		s.OnMeshNotification(mesh.RemoteNotification{
			DeviceID: devID,
			Method:   mesh.NotifyEvent,
			Params:   raw,
		})
		tt.Frame()
	}

	// Remote user/message clears the steering indicator.
	push("session.event", `{"sessionId":"`+sid+`","event":{"type":"user/message","seq":1,"data":{"id":"u1","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"远程插队"}]}}}`)
	s.mu.Lock()
	stLen := len(tk.steering)
	s.mu.Unlock()
	if stLen != 0 {
		t.Fatalf("remote steering not cleared: %d", stLen)
	}

	// Normal remote turn completion attempts to dispatch the queued message;
	// because no remote client is attached in this test, remoteSend restores it
	// to the queue with a disconnected notice instead of losing it.
	push("session.event", `{"sessionId":"`+sid+`","event":{"type":"turn/end","seq":2,"data":{"reason":{"kind":"completed"}}}}`)
	push("session.status", `{"sessionId":"`+sid+`","status":"idle"}`)
	s.mu.Lock()
	qlen, notice := len(tk.queued), s.notice
	s.mu.Unlock()
	if qlen != 1 || notice == "" {
		t.Fatalf("remote queued message should restore on disconnected error: qlen=%d notice=%q", qlen, notice)
	}

	// Non-Index remote pendingImmediate transitions to idle and restores to
	// queue on disconnected remoteSend.
	s.mu.Lock()
	tk.queued = nil
	s.notice = ""
	tk.session.Status = "running"
	tk.pendingImmediate = "远程打断发送"
	s.mu.Unlock()
	push("session.status", `{"sessionId":"`+sid+`","status":"idle"}`)
	s.mu.Lock()
	pending := tk.pendingImmediate
	qlen = len(tk.queued)
	s.mu.Unlock()
	if pending != "" || qlen != 1 {
		t.Fatalf("remote pendingImmediate not handled on idle: pending=%q qlen=%d", pending, qlen)
	}

	// Remote runtime exit recovers pendingImmediate back into the queue.
	s.mu.Lock()
	tk.queued = nil
	tk.runtimeID = "rt-rem"
	tk.session.Status = "running"
	tk.pendingImmediate = "远程退出恢复"
	s.mu.Unlock()
	exitRaw, _ := json.Marshal(mesh.RuntimeExitPush{
		RuntimeID: "rt-rem",
		Key:       alrt.Key{Profile: v.ws.Profile, Kind: "codex"},
	})
	s.OnMeshNotification(mesh.RemoteNotification{
		DeviceID: devID,
		Method:   mesh.NotifyRuntimeExit,
		Params:   exitRaw,
	})
	tt.Frame()
	s.mu.Lock()
	pending = tk.pendingImmediate
	qlen = len(tk.queued)
	qhead := ""
	if qlen > 0 {
		qhead = tk.queued[0].text
	}
	s.mu.Unlock()
	if pending != "" || qlen != 1 || qhead != "远程退出恢复" {
		t.Fatalf("remote runtime exit did not recover pendingImmediate: pending=%q qlen=%d head=%q", pending, qlen, qhead)
	}

	// Switching away from a remote device saves its queued messages, and
	// switching back restores them onto the new mirrored taskView.
	s.mu.Lock()
	s.remote.local = &localSnapshot{
		views:     map[string]*wsView{},
		byRuntime: map[string]string{},
		index:     map[string][]tasks.Task{},
	}
	s.restoreLocalLocked()
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: devID}, &mesh.Snapshot{
		Workspaces: []workspace.Workspace{v.ws},
		Tasks:      map[string][]tasks.Task{v.ws.ID: {tk.meta}},
	})
	restored := s.views[v.ws.ID].tasks[sid].queued
	s.mu.Unlock()
	if len(restored) != 1 || restored[0].text != "远程退出恢复" {
		t.Fatalf("remote queue not restored after device switch: %+v", restored)
	}

	// Local task auto-dispatch while mirroring a remote device must stay local
	// (never hit remoteSend / set remote disconnect notice).
	s.mu.Lock()
	s.notice = ""
	localV := &wsView{ws: v.ws, tasks: map[string]*taskView{}, runtimeID: "rt-local"}
	localTk := s.addTask(localV, tasks.Task{ID: "chat-loc1", Title: "本地任务", Runtime: alrt.KindIndex})
	localTk.session.Status = "running"
	localTk.queued = []queuedMsg{{id: "lq1", text: "本地排队"}}
	s.remote.local = &localSnapshot{
		views:     map[string]*wsView{localV.ws.ID: localV},
		byRuntime: map[string]string{"rt-local": localV.ws.ID},
		index:     map[string][]tasks.Task{},
	}
	s.views = map[string]*wsView{}
	s.byRuntime = map[string]string{}
	s.mu.Unlock()
	s.OnEvent("rt-local", alrt.Event{
		Method: "session.status",
		Params: json.RawMessage(`{"sessionId":"chat-loc1","status":"idle"}`),
	})
	tt.Frame()
	s.mu.Lock()
	gotNotice := s.notice
	s.mu.Unlock()
	if gotNotice != "" {
		t.Fatalf("local auto-dispatch leaked into remoteSend: notice=%q", gotNotice)
	}
}

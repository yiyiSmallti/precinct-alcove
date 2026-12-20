package shell

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// fakeACP is a gemini that speaks ACP: 「问」 in a message has it ask for
// permission first, 「等」 keeps the turn going until it is cancelled. Run
// without --acp it is the terminal program, which notes its arguments.
const fakeACP = `#!NODE
const fs = require('fs'), args = process.argv.slice(2)
if (args.includes('--version')) { console.log(process.env.TEST_ACP_VERSION || 'dev'); process.exit(0) }
if (!args.includes('--acp')) { fs.writeFileSync(process.env.TEST_ACP_ARGS, JSON.stringify(args)); setInterval(() => {}, 1000) }
else {
const send = x => console.log(JSON.stringify({jsonrpc:"2.0",...x}))
const say = text => send({method:'session/update',params:{sessionId:'native',update:{sessionUpdate:'agent_message_chunk',content:{type:'text',text}}}})
let prompt
const end = stopReason => send({id:prompt,result:{stopReason}})
require('readline').createInterface({input:process.stdin}).on('line',line=>{
 const {id,method,params,result}=JSON.parse(line)
 if(method==='initialize')send({id,result:{protocolVersion:1,agentCapabilities:{loadSession:true}}})
 else if(method==='session/new')send({id,result:{sessionId:'native'}})
 else if(method==='session/load')send({id,result:{}})
 else if(method==='session/cancel')end('cancelled')
 else if(method==='session/prompt'){
  prompt=id
  const text=params.prompt[0].text
  if(text.includes('等'))return
  if(text.includes('问')){
   const options=[{optionId:'ok',kind:'allow_once'},{optionId:'ever',kind:'allow_always'},{optionId:'no',kind:'reject_once'}]
   send({method:'session/update',params:{sessionId:'native',update:{sessionUpdate:'tool_call',toolCallId:'t',title:'运行命令',status:'pending'}}})
   send({id:'ask',method:'session/request_permission',params:{sessionId:'native',toolCall:{toolCallId:'t',title:'运行命令',rawInput:{command:'make test'}},options:text.includes('长期')?options.slice(1,2):options}})
   return
  }
  say('收到：'+text); end('end_turn')
 }else if(id==='ask'&&result){say('选择 '+(result.outcome.optionId||result.outcome.outcome)); end('end_turn')}
})
}
`

// openFakeACP opens a gemini session in a workspace of its own with text as
// its first message.
func openFakeACP(t *testing.T, version, text string) (s *Shell, tt *ui.Tester, v *wsView, tk *taskView, argsFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a local script with shebang")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	s, tt = newShell(t)
	t.Cleanup(s.HangUpTerminals)
	dir := t.TempDir()
	cmd := filepath.Join(dir, "gemini")
	if err := os.WriteFile(cmd, []byte(strings.Replace(fakeACP, "NODE", node, 1)), 0o700); err != nil {
		t.Fatal(err)
	}
	argsFile = filepath.Join(dir, "args.json")
	if err := s.App.AgentSettings().Save("gemini", agents.LaunchOptions{Preferences: agents.Preferences{Path: cmd, Surface: "chat"},
		Env: []string{"TEST_ACP_VERSION=" + version, "TEST_ACP_ARGS=" + argsFile}}); err != nil {
		t.Fatal(err)
	}
	w, err := s.App.CreateWorkspace(t.Context(), "ACP 手机", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	defer s.mu.Unlock()
	v = s.view(w.ID)
	tk = s.newTerminal(v, "gemini", false, text)
	if tk == nil {
		t.Fatal(v.err)
	}
	return
}

func lastText(s *Shell, tk *taskView) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tk.session.Entries[len(tk.session.Entries)-1].Text
}

func (s *Shell) remoteInfo(t *testing.T, id string) mesh.TerminalSessionInfo {
	t.Helper()
	for _, info := range s.RemoteTerminalInfos() {
		if info.SessionID == id {
			return info
		}
	}
	t.Fatal("手机上看不到这个会话")
	return mesh.TerminalSessionInfo{}
}

// A phone sees an ACP session as it is, reads it, sends to it, stops it,
// and opens it again.
func TestACPFromPhone(t *testing.T) {
	s, tt, v, tk, _ := openFakeACP(t, "", "你好")
	id := tk.meta.ID
	said := func(text string) func() bool {
		return func() bool {
			list := tk.session.Entries
			return !tk.session.Running() && len(list) > 0 && strings.Contains(list[len(list)-1].Text, text)
		}
	}
	until(t, tt, s, said("收到：你好"))
	info := s.remoteInfo(t, id)
	if !info.Alive || !info.Ready || info.Status == "exited" || info.NeedsTerminal {
		t.Fatalf("%+v", info)
	}
	if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, id, "来自手机"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, said("收到：来自手机"))
	snap, ok := s.RemoteTerminalSnapshot(v.ws.ID, id)
	if !ok || len(snap.Entries) != 4 {
		t.Fatal(ok, snap.Entries)
	}
	if err := s.RemoteTerminalInput(v.ws.ID, id, []byte("x")); err == nil {
		t.Fatal("没有终端画面却收下了按键")
	}

	if stopped, _ := s.RemoteTerminalStop(t.Context(), v.ws.ID, id); stopped {
		t.Fatal("没在回复也说停了")
	}
	if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, id, "等"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, id, "插话"); err == nil {
		t.Fatal("回复途中的消息丢了却没有说")
	}
	until(t, tt, s, func() bool { return len(tk.session.Entries) == 5 })
	if got := s.remoteInfo(t, id).Status; got != "running" {
		t.Fatal(got)
	}
	if stopped, err := s.RemoteTerminalStop(t.Context(), v.ws.ID, id); err != nil || !stopped {
		t.Fatal(stopped, err)
	}
	until(t, tt, s, said("已停止"))

	s.mu.Lock()
	s.hangUp(v, tk)
	s.mu.Unlock()
	if info := s.remoteInfo(t, id); info.Alive || info.Status != "exited" {
		t.Fatalf("%+v", info)
	}
	if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, id, "在吗"); err == nil {
		t.Fatal("断开的会话收下了消息")
	}
	if err := s.RemoteTerminalResume(t.Context(), v.ws.ID, id); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return tk.term.alive() && !tk.term.launching })
	if info := s.remoteInfo(t, id); !info.Alive || !info.Ready {
		t.Fatalf("%+v", info)
	}
}

// A permission request is in 待处理, and the phone answers it, yes or no;
// once answered it is gone everywhere.
func TestACPPermissionFromPhone(t *testing.T) {
	s, tt, v, tk, _ := openFakeACP(t, "", "问一下")
	answer := func(reqID, outcome string) error {
		b, _ := json.Marshal(mesh.ApprovalAnswerRequest{RequestID: reqID, Outcome: outcome})
		_, err := s.App.HandleRemoteRequest(t.Context(), mesh.TrustedPeer{DeviceName: "测试手机", Role: mesh.RoleFull}, mesh.MethodApprovalAnswer, b)
		return err
	}
	ask := func() string {
		until(t, tt, s, func() bool { return tk.term.acp != nil && len(tk.term.acp.asks) == 1 })
		s.mu.Lock()
		defer s.mu.Unlock()
		return tk.term.acp.asks[0].id
	}
	for i, c := range []struct{ outcome, want string }{{alrt.AllowedOnce, "选择 ok"}, {alrt.Rejected, "选择 no"}} {
		if i > 0 {
			if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, tk.meta.ID, "再问"); err != nil {
				t.Fatal(err)
			}
		}
		id := ask()
		if info := s.remoteInfo(t, tk.meta.ID); info.Status != "waiting" || info.NeedsTerminal {
			t.Fatalf("%+v", info)
		}
		if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, tk.meta.ID, "别的"); err == nil {
			t.Fatal("等授权时收下了消息")
		}
		s.mu.Lock()
		entries := s.inboxEntries()
		s.mu.Unlock()
		if len(entries) != 1 || entries[0].kind != kindApproval || !strings.Contains(entries[0].title, "运行命令") || entries[0].sum != "make test" {
			t.Fatalf("待处理 %+v", entries)
		}
		if err := answer(id, c.outcome); err != nil {
			t.Fatal(err)
		}
		until(t, tt, s, func() bool {
			list := tk.session.Entries
			return !tk.session.Running() && list[len(list)-1].Text == c.want
		})
		s.mu.Lock()
		left := s.inboxEntries()
		s.mu.Unlock()
		if len(left) != 0 {
			t.Fatalf("答过的请求还在 %s %s", left[0].key, left[0].title)
		}
		if answer(id, c.outcome) == nil {
			t.Fatal("答过的请求还能再答")
		}
	}

	// Answered here, the phone's copy goes too.
	if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, tk.meta.ID, "问第三次"); err != nil {
		t.Fatal(err)
	}
	id := ask()
	s.mu.Lock()
	a := tk.term.acp
	s.withLocalState(func() { s.acpAnswer(v, tk, a, a.asks[0], "ever") })
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !tk.session.Running() })
	if got := lastText(s, tk); got != "选择 ever" || answer(id, alrt.AllowedOnce) == nil {
		t.Fatal(got)
	}

	// Stopped while it asks: nothing is left to answer.
	if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, tk.meta.ID, "问了又停"); err != nil {
		t.Fatal(err)
	}
	id = ask()
	if stopped, _ := s.RemoteTerminalStop(t.Context(), v.ws.ID, tk.meta.ID); !stopped {
		t.Fatal("没停下")
	}
	until(t, tt, s, func() bool { return !tk.session.Running() && len(tk.term.acp.asks) == 0 })
	if answer(id, alrt.AllowedOnce) == nil {
		t.Fatal("停下后还能授权")
	}

	// 始终允许 alone is no 允许一次: a phone's yes must not become it.
	if err := s.RemoteTerminalSend(t.Context(), v.ws.ID, tk.meta.ID, "问长期"); err != nil {
		t.Fatal(err)
	}
	id = ask()
	if info := s.remoteInfo(t, tk.meta.ID); !info.NeedsTerminal || !strings.Contains(info.Why, "电脑") || answer(id, alrt.AllowedOnce) == nil {
		t.Fatalf("%+v", info)
	}
}

// 待处理 answers a request with the agent's own options.
func TestACPPermissionOnInbox(t *testing.T) {
	s, tt, _, tk, _ := openFakeACP(t, "", "问一下")
	until(t, tt, s, func() bool { return tk.term.acp != nil && len(tk.term.acp.asks) == 1 })
	s.mu.Lock()
	entries := s.inboxEntries()
	s.mu.Unlock()
	if len(entries) != 1 {
		t.Fatal(entries)
	}
	card := ui.NewTester(func(c *ui.Context) {
		s.mu.Lock()
		defer s.mu.Unlock()
		entries[0].body(c, useTheme(c, s.settings.Appearance))
	}, 600, 400)
	if !card.HasText("请求权限 · 运行命令") {
		t.Fatal(card.Texts())
	}
	if err := card.Click("拒绝一次"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !tk.session.Running() })
	if got := lastText(s, tk); got != "选择 no" {
		t.Fatal(got)
	}
}

// Review comments go to an ACP session as a message, and stay unsent with
// the reason while it cannot take one.
func TestACPReview(t *testing.T) {
	s, tt, v, tk, _ := openFakeACP(t, "", "你好")
	until(t, tt, s, func() bool { return !tk.session.Running() && len(tk.session.Entries) == 2 })
	s.mu.Lock()
	d := &diffState{ws: v.ws.ID, taskID: tk.meta.ID, comments: []review.Comment{{File: "a.go", From: 3, To: 3, Text: "这里少了判断"}}}
	tk.session.Status = "running"
	s.sendReview(d)
	if d.reviewErr == "" || d.comments[0].Sent() {
		s.mu.Unlock()
		t.Fatal("正在回复时当作已发")
	}
	tk.session.Status = "idle"
	s.sendReview(d)
	err, sent := d.reviewErr, d.comments[0].Sent()
	s.mu.Unlock()
	if err != "" || !sent {
		t.Fatal(err, sent)
	}
	until(t, tt, s, func() bool {
		list := tk.session.Entries
		return !tk.session.Running() && len(list) == 4 && strings.Contains(list[3].Text, "这里少了判断")
	})
}

// A gemini too old for ACP starts in the terminal with the message, and
// says why; a conversation held over ACP waits for the update.
func TestACPTooOldFallsBack(t *testing.T) {
	s, tt, v, tk, argsFile := openFakeACP(t, "0.40.0", "整理文档")
	until(t, tt, s, func() bool { return tk.term.term != nil || tk.term.err != "" })
	s.mu.Lock()
	view, note := tk.meta.Terminal.View, tk.term.unreadable
	s.mu.Unlock()
	if view != viewTerminal || !strings.Contains(note, "0.68.0") || !strings.Contains(note, "0.40.0") {
		t.Fatal(view, note, tk.term.err)
	}
	var args string
	until(t, tt, s, func() bool { b, _ := os.ReadFile(argsFile); args = string(b); return args != "" })
	if !strings.Contains(args, "整理文档") {
		t.Fatal(args)
	}
	inv, err := s.App.AgentSettings().Resolve(t.Context(), "gemini", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.acpOrTerminal(t.Context(), "gemini", inv, true); err == nil || !strings.Contains(err.Error(), "更新") {
		t.Fatal(err)
	}
	_ = v
}

func TestAutoUpdateTries(t *testing.T) {
	now := time.Now()
	last := autoTry{"2.0.0", now}
	if !(autoTry{}).due("2.0.0", now) || last.due("2.0.0", now.Add(time.Hour)) || !last.due("2.0.1", now.Add(time.Hour)) || !last.due("2.0.0", now.Add(25*time.Hour)) {
		t.Fatal("重试时机不对")
	}
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	st := agents.Status{Path: "gemini"}
	s.agents.report = &agents.Report{Agents: []agents.Status{st}}
	s.autoUpdateAgent()
	if s.agents.autoTimer {
		t.Fatal("没人开启也定时检查")
	}
	s.agents.report.Agents[0].Pref.AutoUpdate = true
	s.autoUpdateAgent()
	if !s.agents.autoTimer {
		t.Fatal("开着的应用不会再检查")
	}
	s.agents.detecting = true // a look that never answers
	s.autoUpdateTick()
	if !s.agents.autoTimer {
		t.Fatal("一次检查卡住就不再检查")
	}
}

func TestAgentOfKind(t *testing.T) {
	for kind, want := range map[string]string{"claude-code": "claude", "claude-code-native": "claude", "codex-native": "codex", "codex": "codex"} {
		if got := agentOfKind(kind); got != want {
			t.Error(kind, got)
		}
	}
}

// An agent is in use by a task run with its command too, not only by its
// terminal sessions: an update then would change the files under it.
func TestAgentInUseByTask(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := &events.Session{Status: "running"}
	s.views["w"] = &wsView{tasks: map[string]*taskView{"t": {meta: tasks.Task{ID: "t", Runtime: "codex-native"}, session: sess}}}
	if !s.agentInUse("codex") || s.agentInUse("claude") {
		t.Fatal("没认出本机执行者正在用的 Agent")
	}
	sess.Status = "idle"
	if s.agentInUse("codex") {
		t.Fatal("空闲的任务也算在用")
	}
}

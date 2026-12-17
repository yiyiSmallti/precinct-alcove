package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/acp"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestACPTimeline(t *testing.T) {
	tk := &taskView{term: &termState{conv: termsess.NewConversation("gemini")}, session: &events.Session{}}
	a := &acpState{}
	for _, text := range []string{"流", "式"} {
		a.apply(tk, acp.Update{SessionUpdate: "agent_message_chunk", Content: []byte(`{"type":"text","text":"` + text + `"}`)})
	}
	a.apply(tk, acp.Update{SessionUpdate: "tool_call", Tool: acp.Tool{ToolCallID: "x", Title: "检查"}})
	a.apply(tk, acp.Update{SessionUpdate: "tool_call_update", Tool: acp.Tool{ToolCallID: "x", Status: "failed", RawOutput: []byte(`"失败"`)}})
	for _, st := range []string{"pending", "completed"} {
		u := acp.Update{SessionUpdate: "plan"}
		u.Entries = append(u.Entries, struct{ Content, Status, Priority string }{"构建", st, "high"})
		a.apply(tk, u)
	}
	a.finish(tk)
	list := tk.session.Entries
	if len(list) != 3 || list[0].Text != "流式" || list[0].Streaming || list[1].ToolName != "检查" || list[1].Result != "失败" || !list[1].IsError || !strings.Contains(list[2].Text, "已完成") {
		t.Fatal(list)
	}
}

func TestACPDesktop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a local script with shebang")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	s, tt := newShell(t)
	t.Cleanup(s.HangUpTerminals)
	dir := t.TempDir()
	cmd := filepath.Join(dir, "fake agent")
	script := `#!/usr/bin/env node
const send = x => console.log(JSON.stringify({jsonrpc:"2.0",...x}))
let prompt
require('readline').createInterface({input:process.stdin}).on('line',line=>{
 const {id,method,params,result}=JSON.parse(line)
 if(method==='initialize')send({id,result:{protocolVersion:1,agentCapabilities:{loadSession:true,promptCapabilities:{embeddedContext:true}}}})
 else if(method==='session/new')send({id,result:{sessionId:'native-test'}})
 else if(method==='session/load')send({id,result:{}})
 else if(method==='session/prompt'){
 if(params.prompt[1]?.resource?.text!=="attachment")process.exit(3)
 prompt=id
 send({id:'check',method:'session/request_permission',params:{sessionId:'native-test',toolCall:{toolCallId:'t',title:'检查文件'},options:[{optionId:'ok',kind:'allow_once'}]}})
 }else if(result?.outcome?.optionId==='ok'){
 send({method:'session/update',params:{sessionId:'native-test',update:{sessionUpdate:'agent_message_chunk',content:{type:'text',text:process.env.TEST_ACP_VALUE}}}})
 send({id:prompt,result:{stopReason:'end_turn'}})
 }
})
`
	script = strings.Replace(script, "/usr/bin/env node", node, 1)
	if err = os.WriteFile(cmd, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err = s.App.AgentSettings().Save("gemini", agents.LaunchOptions{Preferences: agents.Preferences{Path: cmd, Surface: "chat"}, Env: []string{"TEST_ACP_VALUE=测试成功"}}); err != nil {
		t.Fatal(err)
	}
	w, err := s.App.CreateWorkspace(t.Context(), "ACP 测试", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	v := s.view(w.ID)
	if v == nil {
		s.mu.Unlock()
		t.Fatal("未加载工作区")
	}
	attachment := filepath.Join(dir, "file.txt")
	if err = os.WriteFile(attachment, []byte("attachment"), 0600); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	v.draftRuntime = draftTerminal + "gemini"
	text := "测试请求"
	composerAttach[&text] = []string{attachment}
	if !s.sendFirstACPFiles(v, &text, text) {
		s.mu.Unlock()
		t.Fatal("没有转交新会话附件")
	}
	tk := v.tasks[v.current]
	s.mu.Unlock()
	until(t, tt, s, func() bool { return v.waiting(tk) || tk.term.err != "" })
	if !tt.HasText("请求权限 · 检查文件") {
		t.Fatal(tk.term.err, tt.Texts())
	}
	if err = tt.Click("允许一次"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !tk.session.Running() })
	s.mu.Lock()
	ok := len(tk.session.Entries) == 2 && tk.session.Entries[1].Text == "测试成功"
	s.hangUp(v, tk)
	meta := tk.meta
	s.mu.Unlock()
	if !ok || meta.Terminal.AgentSession != "native-test" || meta.Terminal.View != viewACP {
		t.Fatal(meta)
	}
	s.saves.pending.Wait()
	snap, ok := s.App.LoadTerminalConversation(meta.ID)
	if !ok || len(snap.Entries) != 2 {
		t.Fatal(snap)
	}
	s.mu.Lock()
	s.launchTerminal(v, tk, true, false, "")
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !tk.term.launching })
	s.mu.Lock()
	defer s.mu.Unlock()
	if !tk.term.alive() || len(tk.session.Entries) != 2 || tk.meta.Runtime != tasks.RuntimeTerminal {
		t.Fatal(tk.term.err)
	}
}

func TestAgentAutoUpdatePolicy(t *testing.T) {
	agent, _ := agents.Get("gemini")
	a := agents.Status{Agent: agent, Path: "gemini", Managed: true, HasManager: true, Version: "1.0.0", Latest: "2.0.0"}
	if canAutoUpdate(a) {
		t.Fatal("auto update must be opt-in")
	}
	a.Pref.AutoUpdate = true
	if !canAutoUpdate(a) {
		t.Fatal("outdated managed CLI skipped")
	}
	a.Pref.Disabled = true
	if canAutoUpdate(a) {
		t.Fatal("disabled CLI updated")
	}
	a.Pref.Disabled = false
	a.Pref.Path = "my-command"
	if canAutoUpdate(a) {
		t.Fatal("custom CLI updated")
	}
	a.Pref.Path = ""
	a.Managed = false
	if canAutoUpdate(a) {
		t.Fatal("unmanaged CLI updated")
	}
}

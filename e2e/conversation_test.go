//go:build e2e

// ADR 0010 I3 (Charter): the main Session talks with the person first. With
// only @precinct/daily installed, the person's own messages reach the main
// Session as plain messages and its answer goes back where each came from:
// the Alcove conversation view and their bound Feishu private chat. A
// question that needs the web is answered from a web search; a file attached
// in the conversation view is read; asking her to change a file opens a task
// instead of an edit (she has no tool to write or run anything, nor has her
// subagent). An organisation's WeCom message, brought by the org link to the
// organisation's bot, still arrives as a candidate card.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - the answer only seems to come back: the model answers with plain text
//     (never orchestrator_reply), so the text in the view or in Feishu can
//     only have come from the conversation's answer path;
//   - the message still came as a card and the model happened to answer: the
//     model is asked to find the conversation header, and a card for the
//     person's own message fails the step;
//   - the web answer made up: the title the model cites is the one the stand-in
//     search provider returned, which nothing else knows;
//   - the attachment only named: the answer quotes a line of the file, read
//     with the read tool from the copy the plugin kept;
//   - the main Session could still edit: the tools it is offered are checked
//     for write, edit and bash, and the task's acknowledgement must arrive;
//   - the org bot converses too: the WeCom message must reach a model as a
//     candidate card, never under a conversation header.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/conversation.md.
package e2e

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// searchTitle is what only the stand-in search provider knows.
const searchTitle = "Precinct 0.9 发布说明（e2e 搜索结果）"

func TestConversation(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	r := &report{t: t, title: "ADR 0010 I3：主会话对话优先——Alcove 与飞书直接回答、联网、附件、改文件开任务、组织企微仍走候选卡", file: "conversation.md"}
	defer deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	bot := &convModel{}
	model.Respond = bot.respond

	// The web search provider: one result only it knows.
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("content-type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"results": []any{map[string]any{
			"url": "https://example.com/precinct-0.9", "title": searchTitle, "highlights": []string{"0.9 版加入了主会话对话。"}}}})
	}))
	defer search.Close()

	pub, priv, _ := ed25519.GenerateKey(nil)
	view := &inboxView{items: map[string]map[string]any{}}
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	dataDir := cfg.DataDir
	events, sent := filepath.Join(work, "lark-events.ndjson"), filepath.Join(work, "lark-sent.log")
	os.WriteFile(events, nil, 0o644)
	cli := filepath.Join(work, "lark-cli")
	if err := os.WriteFile(cli, []byte(fakeLark), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = rec
	cfg.Inbox = view.post
	a := testApp(t, work, cfg)
	defer a.Close()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Backoff = 100 * time.Millisecond
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+dataDir, "PRECINCT_DAILY_IDLE_AFTER=60s", "LARK_EVENTS="+events, "LARK_SENT="+sent)
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-daily", ""); err != nil {
		t.Fatal(err)
	}
	settings, err := a.Settings()
	if err == nil {
		err = a.Creds.SetSearchKey("exa", t.Name())
	}
	if err == nil {
		settings.WebSearch = app.WebSearch{Kind: "exa", BaseURL: search.URL}
		err = a.SaveSettings(settings)
	}
	if err != nil {
		t.Fatal(err)
	}

	err = installSigned(ctx, a, priv, src, work)
	if err == nil {
		err = waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second)
	}
	r.step("安装 daily 并握手", err, "")
	if err != nil {
		return
	}
	page := func(id string) string { return rec.raw(dailyPlugin + "#" + id) }
	larkSent := func() string { b, _ := os.ReadFile(sent); return string(b) }
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			logs := strings.Join(rec.logs, "\n")
			rec.mu.Unlock()
			t.Logf("sidecar log:\n%s\ninbox: %s\nlark sent:\n%s\nmodel notes: %s", logs, strings.Join(view.texts(), " | "), larkSent(), strings.Join(bot.notes(), " | "))
		}
	}()
	action := func(contribution, act string, values map[string]any) error {
		payload, _ := json.Marshal(map[string]any{"values": values})
		return a.Sidecars.UIAction(ctx, dailyPlugin, contribution, act, payload)
	}

	// 1. A sentence in Alcove gets an answer in Alcove, written as the turn's
	// closing text.
	err = a.Sidecars.InboxInput(ctx, dailyPlugin, "c-1", "你好，今天周几？", time.Now())
	if err == nil {
		err = waitFor(func() bool { return view.has("收到：你好，今天周几？") }, 90*time.Second)
	}
	if err == nil {
		err = bot.problem()
	}
	r.step("Alcove 对话里说一句：主会话收到的是带「[Alcove · 时间 · trigger_id]」标题的原话，不是候选卡；回合结束的正文回到对话视图", err, "")
	if err != nil {
		return
	}
	tools := bot.toolsOfConversation()
	switch {
	case !strings.Contains(tools, " read ") || !strings.Contains(tools, " subagent "):
		err = fmt.Errorf("the main Session was not offered read and subagent: %s", tools)
	case strings.Contains(tools, " write ") || strings.Contains(tools, " edit ") || strings.Contains(tools, " bash "):
		err = fmt.Errorf("the main Session could change files or run commands: %s", tools)
	case !strings.Contains(tools, " web_search ") || !strings.Contains(tools, " web_fetch "):
		err = fmt.Errorf("the main Session was not offered the web tools: %s", tools)
	}
	r.step("主会话的工具：有 read、subagent、web_search、web_fetch，没有 write、edit、bash（子 agent 继承同一张表）", err, strings.TrimSpace(tools))
	if err != nil {
		return
	}

	// 2. Feishu: bound by the pairing code, then a sentence there gets its
	// answer there.
	err = action("channels", "lark", map[string]any{"on": true, "mirror": false, "cli": cli})
	var code string
	if err == nil {
		err = waitFor(func() bool { return strings.Contains(page("channels"), "已连接") }, 30*time.Second)
	}
	if err == nil {
		code = strings.TrimPrefix(firstMatch(page("channels"), `绑定码 \d{6}`), "绑定码 ")
		if code == "" {
			err = fmt.Errorf("no pairing code: %s", page("channels"))
		}
	}
	larkEvent := func(id, sender, text string) {
		b, _ := json.Marshal(map[string]any{"message_id": id, "chat_id": "oc_e2e", "chat_type": "p2p", "sender_id": sender, "sender_type": "user",
			"content": text, "create_time": fmt.Sprint(time.Now().UnixMilli())})
		f, _ := os.OpenFile(events, os.O_APPEND|os.O_WRONLY, 0o644)
		f.Write(append(b, '\n'))
		f.Close()
	}
	if err == nil {
		larkEvent("om_1", "ou_me", code)
		err = waitFor(func() bool { return strings.Contains(page("channels"), "已绑定") }, 20*time.Second)
	}
	if err == nil {
		larkEvent("om_2", "ou_me", "飞书里问一句：在吗")
		err = waitFor(func() bool {
			return strings.Contains(larkSent(), "--message-id om_2") && strings.Contains(larkSent(), "收到：飞书里问一句：在吗")
		}, 90*time.Second)
	}
	if err == nil {
		err = bot.problem()
	}
	if err == nil && view.has("收到：飞书里问一句：在吗") {
		err = fmt.Errorf("the Feishu answer went to the Alcove view too")
	}
	r.step("飞书私聊绑定后说一句：主会话收到「[飞书 · …]」原话，回答回到飞书那条消息下，不进 Alcove 对话视图", err, "")
	if err != nil {
		return
	}

	// 3. A question for the web.
	err = a.Sidecars.InboxInput(ctx, dailyPlugin, "c-2", "帮我查一下 Precinct 0.9 发布了什么", time.Now())
	if err == nil {
		err = waitFor(func() bool { return view.has("查到了：" + searchTitle) }, 90*time.Second)
	}
	if err == nil {
		err = bot.problem()
	}
	r.step("问一个要联网的问题：主会话调用 web_search，回答引用了搜索服务返回的标题和链接", err, "")
	if err != nil {
		return
	}

	// 4. An attachment, copied by the plugin and read by the main Session.
	note := filepath.Join(work, "会议纪要.txt")
	os.WriteFile(note, []byte("第三项：周五前交预算表 ATTACH-42\n"), 0o644)
	err = a.Sidecars.InboxInputFiles(ctx, dailyPlugin, "c-3", "看下附件里第三项是什么", time.Now(),
		[]sidecar.InboxFile{{Path: note, Name: "会议纪要.txt", Size: 40}})
	if err == nil {
		err = waitFor(func() bool { return view.has("附件里写着：第三项：周五前交预算表 ATTACH-42") }, 90*time.Second)
	}
	if err == nil {
		err = bot.problem()
	}
	kept := filepath.Join(dataDir, "bot", "attachments", "c-3", "会议纪要.txt")
	if err == nil {
		if _, serr := os.Stat(kept); serr != nil {
			err = fmt.Errorf("the plugin kept no copy: %v", serr)
		}
	}
	r.step("对话里带一个附件：插件把文件存进 bot 工作区 attachments/，主会话用 read 读这份副本并据此回答", err, kept)
	if err != nil {
		return
	}
	// Names that clash, or look like a copy in progress, keep every file.
	var files []sidecar.InboxFile
	for i, name := range []string{"report.txt.part", "report.txt", "3-report.txt", "report.txt"} {
		dir := filepath.Join(work, fmt.Sprint("src", i))
		os.MkdirAll(dir, 0o755)
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(fmt.Sprint("content-", i)), 0o644)
		files = append(files, sidecar.InboxFile{Path: p, Name: name, Size: 9})
	}
	err = a.Sidecars.InboxInputFiles(ctx, dailyPlugin, "c-3b", "四个文件，名字有重的", time.Now(), files)
	var listed []string
	if err == nil {
		entries, _ := os.ReadDir(filepath.Join(dataDir, "bot", "attachments", "c-3b"))
		got := map[string]bool{}
		for _, e := range entries {
			b, _ := os.ReadFile(filepath.Join(dataDir, "bot", "attachments", "c-3b", e.Name()))
			got[string(b)] = true
			listed = append(listed, e.Name())
		}
		if len(entries) != 4 || len(got) != 4 {
			err = fmt.Errorf("kept %v with %d distinct contents", listed, len(got))
		}
	}
	if err == nil {
		err = waitFor(func() bool { return view.has("附件里写着：1: content-0") }, 90*time.Second)
	}
	r.step("附件重名（report.txt 两个、3-report.txt、report.txt.part）：四份都留下，内容各不相同，互不覆盖", err, strings.Join(listed, "、"))
	if err != nil {
		return
	}

	// 5. Asking her to change a file opens a task.
	err = a.Sidecars.InboxInput(ctx, dailyPlugin, "c-4", "把 README 的标题改一下", time.Now())
	if err == nil {
		err = waitFor(func() bool { return view.has("好，我开个任务去改 README 的标题。") }, 90*time.Second)
	}
	if err == nil {
		err = waitFor(func() bool { return bot.ticket() != "" }, 30*time.Second)
	}
	if err == nil {
		err = bot.problem()
	}
	r.step("让她改文件：主会话不自己改（没有写工具），用 orchestrator_route 开任务，确认语回到对话视图", err, "ticket "+bot.ticket())
	if err != nil {
		return
	}

	// 6. The organisation's WeCom message, through the org link to the org bot.
	cloister, err := dialOrg(filepath.Join(dataDir, "bot-org", "org-link.json"))
	if err == nil {
		defer cloister.close()
		_, err = cloister.call("org.primary", map[string]any{"active": true})
	}
	if err == nil {
		_, err = cloister.call("org.deliver", map[string]any{"turn_id": "turn-wecom-1", "trigger": map[string]any{
			"id": "wecom-msg-1", "source": "wecom", "threads": []any{map[string]any{"source": "wecom", "id": "member:zhangsan"}},
			"actor": map[string]any{"source": "wecom", "id": "zhangsan", "name": "张三"}, "human": true, "addressed": "direct",
			"at": time.Now().UTC().Format(time.RFC3339Nano), "text": "组织里问一句：周会几点？",
			"channel": map[string]any{"source": "wecom", "thread": "member:zhangsan", "address": map[string]string{"member": "zhangsan"}}}})
	}
	if err == nil {
		err = waitFor(func() bool { return bot.sawCard("wecom-msg-1") }, 90*time.Second)
	}
	if err == nil && bot.sawConversation("wecom-msg-1") {
		err = fmt.Errorf("the WeCom message came as a conversation")
	}
	if err == nil {
		err = waitFor(func() bool { return strings.Contains(cloister.sent(), "组织消息照常处理：周会几点") }, 60*time.Second)
	}
	r.step("组织企微消息经 org 链路进组织 bot：模型收到的是 kind candidate 的候选卡片，不是对话；回复经 org.send 回企微", err, "")
}

// convModel scripts the main Sessions for TestConversation and keeps what it
// saw.
type convModel struct {
	mu        sync.Mutex
	tools     string          // the tool names of the first conversation request, space-separated
	cards     map[string]bool // candidate cards seen, by trigger id
	convs     map[string]bool // conversation messages seen, by trigger id
	ticketID  string
	problems  []string
	notesList []string
}

var (
	attachmentPath = regexp.MustCompile(`(?m)^- .+ — (/.+)$`)
	searchTitleRe  = regexp.MustCompile(`"title\\?":\\?"([^"\\]+)`)
)

func (m *convModel) note(format string, args ...any) {
	m.notesList = append(m.notesList, fmt.Sprintf(format, args...))
}

func (m *convModel) notes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.notesList...)
}

// problem is the first thing the model saw that it should not have.
func (m *convModel) problem() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.problems) > 0 {
		return fmt.Errorf("%s", m.problems[0])
	}
	return nil
}

func (m *convModel) toolsOfConversation() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tools
}

func (m *convModel) ticket() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ticketID
}

func (m *convModel) sawCard(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cards[id]
}

func (m *convModel) sawConversation(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.convs[id]
}

func (m *convModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cards == nil {
		m.cards, m.convs = map[string]bool{}, map[string]bool{}
	}
	var req struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, "好"
	}
	var cur dailyCandidate
	var result string
	calls := 0
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				if c, ok := candidateCard(b.Text); ok && c.TriggerID != cur.TriggerID {
					cur, calls, result = c, 0, ""
					if c.Kind == "conversation" {
						m.convs[c.TriggerID] = true
					} else {
						m.cards[c.TriggerID] = true
					}
				}
			case "tool_use":
				calls++
			case "tool_result":
				result = string(b.Content)
				if b.IsError {
					m.note("tool error: %s", b.Content)
				}
				if mm := ticketIDRe.FindStringSubmatch(result); mm != nil && m.ticketID == "" {
					m.ticketID = mm[1]
				}
			}
		}
	}
	if cur.TriggerID == "" {
		return nil, "好"
	}
	if cur.Kind == "conversation" && m.tools == "" {
		names := make([]string, 0, len(req.Tools))
		for _, tl := range req.Tools {
			names = append(names, tl.Name)
		}
		m.tools = " " + strings.Join(names, " ") + " "
	}
	// The person's own messages must come as a conversation; others' as cards.
	own := strings.HasPrefix(cur.TriggerID, "chat-") || strings.HasPrefix(cur.TriggerID, "lark-")
	if own && cur.Kind != "conversation" {
		m.problems = append(m.problems, fmt.Sprintf("%s came as a %s, not a conversation", cur.TriggerID, cur.Kind))
		return nil, "好"
	}
	text := cur.Text
	switch {
	case !own:
		switch calls {
		case 0:
			return &fakemodel.ToolCall{Name: "orchestrator_reply", Input: map[string]any{"trigger_id": cur.TriggerID, "purpose": "answer",
				"text": "组织消息照常处理：" + strings.TrimPrefix(text, "组织里问一句：")}}, ""
		case 1:
			return &fakemodel.ToolCall{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{
				"kind": "ignore", "trigger_id": cur.TriggerID, "reason": "已回复"}}}}, ""
		}
		return nil, "好"
	case strings.Contains(text, "查一下"):
		if calls == 0 {
			return &fakemodel.ToolCall{Name: "web_search", Input: map[string]any{"queries": []string{"Precinct 0.9 发布"}}}, ""
		}
		title := ""
		if mm := searchTitleRe.FindStringSubmatch(result); mm != nil {
			title = mm[1]
		}
		return nil, "查到了：" + title + "（[来源](https://example.com/precinct-0.9)）"
	case strings.Contains(text, "附件"):
		mm := attachmentPath.FindStringSubmatch(text)
		if mm == nil {
			m.problems = append(m.problems, "the attachment is not listed: "+text)
			return nil, "没看到附件"
		}
		if calls == 0 {
			return &fakemodel.ToolCall{Name: "read", Input: map[string]any{"path": mm[1]}}, ""
		}
		line := ""
		for _, b := range messageBlocks(json.RawMessage(result)) {
			line += b.Text
		}
		if line == "" {
			json.Unmarshal([]byte(result), &line)
		}
		if i := strings.Index(line, "第三项"); i >= 0 {
			line = line[i:]
		}
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			line = line[:i]
		}
		return nil, "附件里写着：" + strings.TrimSpace(line)
	case strings.Contains(text, "改一下"):
		if calls == 0 {
			return &fakemodel.ToolCall{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{
				"kind": "accept", "trigger_id": cur.TriggerID, "title": "改 README 的标题", "worktree_name": "readme-title",
				"acknowledgement": "好，我开个任务去改 README 的标题。"}}}}, ""
		}
		return nil, ""
	}
	return nil, "收到：" + text
}

// cloisterLink is a stand-in for the cloister sidecar's end of the org link.
type cloisterLink struct {
	nc     net.Conn
	mu     sync.Mutex
	next   int
	wait   map[int]chan json.RawMessage
	sends  []string
	closed chan struct{}
}

// dialOrg opens the org link the daily sidecar published, as cloister does.
func dialOrg(file string) (*cloisterLink, error) {
	var link struct{ Protocol, Endpoint, Token string }
	err := waitFor(func() bool {
		b, err := os.ReadFile(file)
		return err == nil && json.Unmarshal(b, &link) == nil && link.Endpoint != ""
	}, 30*time.Second)
	if err != nil {
		return nil, fmt.Errorf("no org link at %s", file)
	}
	nc, err := net.Dial("unix", link.Endpoint)
	if err != nil {
		return nil, err
	}
	o := &cloisterLink{nc: nc, wait: map[int]chan json.RawMessage{}, closed: make(chan struct{})}
	go o.serve()
	if _, err := o.call("org.hello", map[string]any{"protocol": link.Protocol, "token": link.Token}); err != nil {
		nc.Close()
		return nil, err
	}
	return o, nil
}

func (o *cloisterLink) close() { o.nc.Close(); <-o.closed }

func (o *cloisterLink) sent() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.sends, "\n")
}

func (o *cloisterLink) write(v any) {
	b, _ := json.Marshal(v)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.nc.Write(append(b, '\n'))
}

// call sends a request and waits for its answer.
func (o *cloisterLink) call(method string, params any) (json.RawMessage, error) {
	o.mu.Lock()
	o.next++
	id := o.next
	ch := make(chan json.RawMessage, 1)
	o.wait[id] = ch
	o.mu.Unlock()
	o.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	select {
	case raw := <-ch:
		var res struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(raw, &res)
		if res.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, res.Error.Message)
		}
		return res.Result, nil
	case <-time.After(30 * time.Second):
		return nil, fmt.Errorf("%s: no answer", method)
	}
}

// serve answers what the daily sidecar asks: replies to send, turns done and
// an empty replica.
func (o *cloisterLink) serve() {
	defer close(o.closed)
	sc := bufio.NewScanner(o.nc)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		line := append([]byte(nil), sc.Bytes()...)
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		if msg.Method == "" {
			var id int
			json.Unmarshal(msg.ID, &id)
			o.mu.Lock()
			ch := o.wait[id]
			delete(o.wait, id)
			o.mu.Unlock()
			if ch != nil {
				ch <- line
			}
			continue
		}
		var result any = map[string]any{}
		switch msg.Method {
		case "org.send":
			o.mu.Lock()
			o.sends = append(o.sends, string(msg.Params))
			o.mu.Unlock()
		case "org.replica.pull":
			result = map[string]any{"changes": []any{}, "last_seq": 0}
		case "org.replica.log.pull":
			result = map[string]any{"events": []any{}, "length": 0}
		case "org.replica.log.push":
			result = map[string]any{"ok": true}
		}
		if len(msg.ID) > 0 {
			o.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		}
	}
}

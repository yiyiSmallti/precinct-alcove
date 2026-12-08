//go:build e2e

// ADR 0010 I4 (Charter): the assistant's memory in four layers. With only
// @precinct/daily installed and the Index runtime behind it:
//
//   - the person says 「记住我周三下午不开会」; when they later ask something
//     related, the runtime context of the request (the system reminder after
//     the history) carries that memory, and an unrelated question's does not;
//   - pinned on the 记忆 page (an edit there), it rides along with every
//     request under 常记;
//   - asked about 「上个月我们聊的那个报价」, the main Session finds the
//     original words with history_search;
//   - 「忘掉这一天」 on the 记忆 page: afterwards the search finds nothing, the
//     next request has neither the day's conversation nor its memories, and
//     neither has the context a fresh Index runtime restores after a kill.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - the memory only seems to be in context because it is in the history:
//     the check reads the system reminder block alone, and the unrelated
//     question's reminder must not have it (picked by topic, not dumped);
//   - the search answer made up: the model answers only from the tool result,
//     which must carry the words said earlier and a ref;
//   - forgetting only hides the page: the search result, every block of the
//     next model request and of the request after a runtime kill are checked
//     for the day's words;
//   - the restart only seems to restore: the Index process is killed and the
//     next request must come from a new process.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/memory.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

const (
	wedMemory  = "我周三下午不开会"
	quoteWords = "报价是 38 万，编号 QUOTE-77"
	forgotten  = "（这段已按主人要求忘掉）"
)

func TestMemory(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	r := &report{t: t, title: "ADR 0010 I4：记忆四层——记住的事进运行时上下文、常记、往事检索、忘掉这一天", file: "memory.md"}
	defer deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	bot := &memModel{reminders: map[string]string{}, bodies: map[string][]string{}, results: map[string]string{}, failed: map[string]bool{}}
	model.Respond = bot.respond

	pub, priv, _ := ed25519.GenerateKey(nil)
	view := &inboxView{items: map[string]map[string]any{}}
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	dataDir := cfg.DataDir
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
	exportDir := filepath.Join(work, "export")
	if err := os.MkdirAll(exportDir, 0o700); err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+dataDir, "PRECINCT_DAILY_IDLE_AFTER=60s", "PRECINCT_DAILY_EXPORT_DIR="+exportDir)
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-daily", ""); err != nil {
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
	page := func() string { return rec.raw(dailyPlugin + "#memory") }
	action := func(act string, values map[string]any) error {
		payload, _ := json.Marshal(map[string]any{"values": values})
		return a.Sidecars.UIAction(ctx, dailyPlugin, "memory", act, payload)
	}
	n := 0
	say := func(text, answer string) error {
		n++
		err := a.Sidecars.InboxInput(ctx, dailyPlugin, fmt.Sprintf("m-%d", n), text, time.Now())
		if err == nil {
			err = waitFor(func() bool { return view.has(answer) }, 90*time.Second)
		}
		if err == nil {
			err = bot.problem()
		}
		return err
	}
	trigger := func() string { return fmt.Sprintf("chat-m-%d", n) }
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			logs := strings.Join(rec.logs, "\n")
			rec.mu.Unlock()
			t.Logf("sidecar log:\n%s\ninbox: %s\nmodel notes: %s\nmemory page: %s", logs, strings.Join(view.texts(), " | "), strings.Join(bot.notes(), " | "), page())
		}
	}()

	// 1. 「记住」: the main Session writes the memory; the page shows it.
	err = say("记住我周三下午不开会", "记住了："+wedMemory)
	if err == nil {
		err = waitFor(func() bool {
			return strings.Contains(page(), wedMemory) && strings.Contains(page(), "在 Alcove 对话里说的")
		}, 30*time.Second)
	}
	r.step("主人说「记住我周三下午不开会」：主会话调用 memory_write，记忆页出现这条，来源是 Alcove 对话", err, "")
	if err != nil {
		return
	}

	// 2. A related question later: the memory is in the runtime context.
	err = say("下周三下午能约个会吗", "你说过周三下午不开会")
	related := bot.reminder(trigger())
	if err == nil && !(strings.Contains(related, "## 可能相关的记忆") && strings.Contains(related, wedMemory)) {
		err = fmt.Errorf("the related memory is not in the runtime context: %s", related)
	}
	r.step("之后问相关的事（「下周三下午能约个会吗」）：请求的运行时上下文（历史之后的 system-reminder）里「可能相关的记忆」有这条，回答据此给出", err, clip(memoryPart(related), 300))
	if err != nil {
		return
	}
	err = say("今天天气怎么样", "收到：今天天气怎么样")
	unrelated := bot.reminder(trigger())
	switch {
	case err != nil:
	case strings.Contains(unrelated, wedMemory):
		err = fmt.Errorf("an unrelated question got the memory too: %s", unrelated)
	case !strings.Contains(unrelated, "## 今天 "+time.Now().Format(time.DateOnly)):
		err = fmt.Errorf("the runtime context has no 今天 block: %s", unrelated)
	}
	r.step("问无关的事：运行时上下文里没有这条（按话题挑，不是全塞），但有「今天」一块（日期、日程、待办）", err, clip(memoryPart(unrelated), 200))
	if err != nil {
		return
	}

	// 3. Pinned on the page (an edit): it rides along with every request.
	id := firstMatch(page(), `save:mem-[0-9a-f-]+`)
	if id == "" {
		err = fmt.Errorf("no editable memory on the page")
	} else {
		id = strings.TrimPrefix(id, "save:")
		err = action("save:"+id, map[string]any{"label:" + id: "周三下午", "text:" + id: wedMemory + "（固定）", "pin:" + id: true})
	}
	if err == nil {
		err = waitFor(func() bool {
			p := page()
			return strings.Contains(p, "📌 周三下午") && strings.Contains(p, wedMemory+"（固定）") && !strings.Contains(p, id)
		}, 30*time.Second)
	}
	if err == nil {
		err = say("随便聊聊，今天心情不错", "收到：随便聊聊，今天心情不错")
	}
	pinned := bot.reminder(trigger())
	if err == nil && !(strings.Contains(pinned, "## 常记") && strings.Contains(pinned, wedMemory+"（固定）")) {
		err = fmt.Errorf("the pinned memory is not in the runtime context: %s", pinned)
	}
	r.step("在记忆页把这条改成「……（固定）」并打开常记：引擎写新的一条、旧的忘掉（页面上换了 id），之后无关的请求也在「常记」里带着它", err, clip(memoryPart(pinned), 200))
	if err != nil {
		return
	}

	// 3b. 导出: one Markdown file with the memories, 关于我 and the diary.
	var exported string
	err = action("export", map[string]any{})
	if err == nil {
		err = waitFor(func() bool {
			files, _ := filepath.Glob(filepath.Join(exportDir, "*.md"))
			if len(files) == 0 {
				return false
			}
			b, _ := os.ReadFile(files[0])
			exported = string(b)
			return strings.Contains(page(), "上次导出："+files[0])
		}, 30*time.Second)
	}
	if err == nil && !(strings.Contains(exported, "## 常记\n\n- **周三下午**："+wedMemory+"（固定）") && strings.Contains(exported, "## 关于我") &&
		strings.Contains(exported, "### "+time.Now().Format(time.DateOnly))) {
		err = fmt.Errorf("the export lacks the pinned memory or the diary: %s", exported)
	}
	r.step("记忆页「导出」：下载文件夹里多一个 Markdown 文件，有常记（这条）、记忆、关于我和日记（今天），页面写明导出到哪", err, clip(strings.Join(strings.Fields(exported), " "), 200))
	if err != nil {
		return
	}

	// 4. The quote, then 「上个月我们聊的那个报价」 through history_search.
	err = say(quoteWords, "好的，记下了")
	if err == nil {
		err = say("上个月我们聊的那个报价是多少", "找到了：")
	}
	found := bot.result(trigger())
	if err == nil && !(strings.Contains(found, quoteWords) && strings.Contains(found, `"ref"`)) {
		err = fmt.Errorf("history_search did not return the original words: %s", found)
	}
	if err == nil && !view.has("QUOTE-77") {
		err = fmt.Errorf("the answer does not quote the search")
	}
	r.step("问「上个月我们聊的那个报价」：主会话用 history_search（关键词「报价」、since 40 天前），结果带原话和 ref，回答引用原话", err, clip(found, 240))
	if err != nil {
		return
	}
	today := time.Now().Format(time.DateOnly)
	err = waitFor(func() bool {
		return strings.Contains(page(), "📔 "+today) && strings.Contains(page(), "forget-day:"+today)
	}, 30*time.Second)
	r.step("记忆页的「日记」列出今天（还没整理成摘要时显示消息条数），带「忘掉这一天」", err, "")
	if err != nil {
		return
	}

	// 5. 「忘掉这一天」.
	log := mainLog(dataDir)
	err = action("forget-day:"+today, map[string]any{})
	if err == nil {
		err = waitFor(func() bool {
			p := page()
			return !strings.Contains(p, "📔 "+today) && !strings.Contains(p, wedMemory)
		}, 30*time.Second)
	}
	if err == nil {
		err = waitFor(func() bool {
			b, _ := os.ReadFile(mainLog(dataDir))
			return strings.Contains(string(b), `"context/forget"`)
		}, 60*time.Second)
	}
	r.step("点「忘掉这一天」：记忆页里今天的日记和今天记下的记忆都没了；主会话日志追加 context/forget", err, log)
	if err != nil {
		return
	}
	err = say("再查一下那个报价", "没找到那个报价")
	after := bot.body(trigger())
	gone := bot.result(trigger())
	switch {
	case err != nil:
	case !bot.searched(trigger()):
		err = fmt.Errorf("history_search did not answer after the forget: %s", gone)
	case strings.Contains(gone, "QUOTE-77"):
		err = fmt.Errorf("the search still finds the forgotten day: %s", gone)
	case strings.Contains(after, "QUOTE-77") || strings.Contains(after, "周三下午不开会"):
		err = fmt.Errorf("the next request still has the forgotten day")
	case !strings.Contains(after, forgotten):
		err = fmt.Errorf("the next request has no placeholder for the forgotten day")
	}
	r.step("忘掉之后再查：history_search 查不到；这一轮发给模型的每个请求（历史、运行时上下文）里都没有那天的原话和记忆，只有一行「这段已按主人要求忘掉」", err, clip(gone, 160))
	if err != nil {
		return
	}

	// 6. Kill the Index runtime: what a new one restores has no trace of the day.
	pids := indexPIDs(filepath.Join(dataDir, "bot"))
	for _, pid := range pids {
		syscall.Kill(pid, syscall.SIGKILL)
	}
	if len(pids) == 0 {
		err = fmt.Errorf("no Index runtime process for the bot")
	}
	if err == nil {
		err = waitFor(func() bool {
			return len(indexPIDs(filepath.Join(dataDir, "bot"))) == 0 || !samePIDs(indexPIDs(filepath.Join(dataDir, "bot")), pids)
		}, 20*time.Second)
	}
	if err == nil {
		err = say("你好", "收到：你好")
	}
	restored := bot.body(trigger())
	fresh := indexPIDs(filepath.Join(dataDir, "bot"))
	switch {
	case err != nil:
	case samePIDs(fresh, pids) || len(fresh) == 0:
		err = fmt.Errorf("no new Index runtime answered (before %v, now %v)", pids, fresh)
	case strings.Contains(restored, "QUOTE-77") || strings.Contains(restored, "周三下午不开会"):
		err = fmt.Errorf("the restored context brought the forgotten day back")
	case !strings.Contains(restored, forgotten):
		err = fmt.Errorf("the restored context has no placeholder")
	}
	r.step("强杀 Index 运行时后再说一句：新进程恢复出的上下文里同样没有那一天", err, fmt.Sprintf("进程 %v → %v", pids, fresh))
}

// memoryPart is the part of a runtime context the daily engine adds.
func memoryPart(ctx string) string {
	if i := strings.Index(ctx, "# 你记得的事"); i >= 0 {
		ctx = strings.TrimSuffix(strings.TrimSpace(ctx[i:]), "</system-reminder>")
	}
	return strings.Join(strings.Fields(ctx), " ")
}

// mainLog is the daily main Session's Index log.
func mainLog(dataDir string) string {
	files, _ := filepath.Glob(filepath.Join(dataDir, "bot", ".alcove-index", "sessions", "orchestrator-*", "events.jsonl"))
	if len(files) == 0 {
		return ""
	}
	return files[0]
}

// indexPIDs are the Index runtime processes whose home is under bot.
func indexPIDs(bot string) []int {
	out, _ := exec.Command("ps", "-axo", "pid=,command=").Output()
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.Contains(line, "bin.js") || !strings.Contains(line, bot) {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func samePIDs(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// memModel scripts the main Session for TestMemory and keeps, by trigger id,
// the runtime context it was given first, the whole request it answered last
// and the last tool result.
type memModel struct {
	mu        sync.Mutex
	reminders map[string]string
	bodies    map[string][]string
	results   map[string]string
	failed    map[string]bool
	problems  []string
	notesList []string
}

var reminderRe = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

func (m *memModel) reminder(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reminders[id]
}

// body is every request the model got for the trigger, joined: forgotten
// words must be in none of them.
func (m *memModel) body(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.bodies[id], "\n")
}

// searched is whether the trigger's last tool result was a history_search
// answer (not an error): an empty one then means nothing was found.
func (m *memModel) searched(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	var r struct {
		Hits *[]json.RawMessage `json:"hits"`
	}
	return !m.failed[id] && json.Unmarshal([]byte(m.results[id]), &r) == nil && r.Hits != nil
}

func (m *memModel) result(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.results[id]
}

func (m *memModel) notes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.notesList...)
}

func (m *memModel) problem() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.problems) > 0 {
		return fmt.Errorf("%s", m.problems[0])
	}
	return nil
}

func (m *memModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, "好"
	}
	var cur dailyCandidate
	var result, reminder string
	calls, failed := 0, false
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				if strings.HasPrefix(b.Text, "<system-reminder>") {
					reminder = b.Text
					continue
				}
				if c, ok := candidateCard(b.Text); ok && c.TriggerID != cur.TriggerID {
					cur, calls, result, failed = c, 0, "", false
				}
			case "tool_use":
				calls++
			case "tool_result":
				result, failed = blockText(b.Content), b.IsError
				if b.IsError {
					m.notesList = append(m.notesList, "tool error: "+result)
				}
			}
		}
	}
	if cur.TriggerID == "" || cur.Kind != "conversation" {
		return nil, "好"
	}
	id := cur.TriggerID
	if _, ok := m.reminders[id]; !ok {
		m.reminders[id] = reminder
	}
	m.bodies[id] = append(m.bodies[id], string(body))
	if result != "" {
		m.results[id], m.failed[id] = result, failed
	}
	text := cur.Text
	switch {
	case strings.HasPrefix(text, "记住"):
		if calls == 0 {
			return &fakemodel.ToolCall{Name: "memory_write", Input: map[string]any{"label": "周三下午", "text": wedMemory, "trigger_id": id}}, ""
		}
		return nil, "记住了：" + wedMemory
	case strings.Contains(text, "约个会"):
		if strings.Contains(reminder, wedMemory) {
			return nil, "你说过周三下午不开会，换个时间吧"
		}
		return nil, "可以"
	case strings.HasPrefix(text, "报价是"):
		return nil, "好的，记下了"
	case strings.Contains(text, "报价"):
		if calls == 0 {
			return &fakemodel.ToolCall{Name: "history_search", Input: map[string]any{"query": "报价",
				"since": time.Now().AddDate(0, 0, -40).Format(time.DateOnly)}}, ""
		}
		var r struct {
			Hits []struct{ Text string } `json:"hits"`
		}
		json.Unmarshal([]byte(result), &r)
		for _, h := range r.Hits {
			if strings.Contains(h.Text, "QUOTE-77") && !strings.Contains(h.Text, "找到了") {
				return nil, "找到了：" + strings.TrimSpace(h.Text[strings.Index(h.Text, "报价是"):])
			}
		}
		return nil, "没找到那个报价"
	}
	return nil, "收到：" + text
}

// blockText is a tool result's text, whether its content is a string or
// text blocks.
func blockText(content json.RawMessage) string {
	var parts []string
	for _, b := range messageBlocks(content) {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	if len(parts) == 0 {
		return string(content)
	}
	return strings.Join(parts, "\n")
}

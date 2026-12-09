//go:build e2e

// ADR 0010 I5 (Charter): 首次整理. An old user upgrades: the daily bot's
// main Session log already holds 40 days of conversation in the shape the
// assistant wrote it (Feishu headers, tool calls with long results, old
// compaction/summary events without bounds, a day forgotten), about two and a
// half times the main Session's budget, and no checkpoint. With only
// @precinct/daily installed and the Index runtime behind it:
//
//   - the person's first message is answered at once, from the summary so far
//     and the latest part (mechanical truncation), within the budget;
//   - the conversation view shows the progress (「正在整理以前的对话（第 n / N
//     天）」) and moves while the days are summarized in the background;
//   - a message during the run is answered too;
//   - every day ends up summarized: the 记忆 page's diary has each day with
//     what was said, the forgotten day stays out of the diary, the summaries
//     and the summary model's input;
//   - the history index has the old days (history_search finds a word said
//     weeks ago) and not the forgotten one;
//   - once done, the view says so and the next request is within the budget.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - the first answer only seems prompt because the run had already ended:
//     the summary model is slowed down, and the log must show days still to
//     go when the answer arrives;
//   - "within budget" measured on a request that dropped the history wholesale:
//     the request must begin with the summary message, which after the run has
//     the days' sections;
//   - progress shown but not real: the numbers on the view are checked against
//     the first-run checkpoints in the log;
//   - the diary filled from one summary at the end (days collapsed to a line):
//     each covered day's diary text must name that day's topics;
//   - the search finding the words in the live context, not the index: the
//     word searched for is from a day long out of the context.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/backfill.md.
package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

const (
	bfDays      = 40
	bfForgotten = 12
	// The main Session's budget: min(window, 128K) × 0.8 (ADR 0010 2.2).
	bfBudget = 102400
)

func bfTopic(d, i int) string { return fmt.Sprintf("TOPIC-d%02d-%d", d, i) }

// bfCalendar is the local day of each old day: day 1 is 40 days ago, day 40
// yesterday.
func bfCalendar() []time.Time {
	now := time.Now()
	out := make([]time.Time, bfDays)
	for i := range out {
		out[i] = time.Date(now.Year(), now.Month(), now.Day()-bfDays+i, 9, 0, 0, 0, time.Local)
	}
	return out
}

// bfWriteLog writes the old main Session log at path and returns its size.
func bfWriteLog(path string) (int, error) {
	days := bfCalendar()
	var b bytes.Buffer
	seq, turn := 0, 0
	at := func(d, minutes int) string {
		return days[d-1].Add(time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339Nano)
	}
	push := func(typ, t string, data any) {
		seq++
		line, _ := json.Marshal(map[string]any{"type": typ, "seq": seq, "time": t, "data": data})
		b.Write(line)
		b.WriteByte('\n')
	}
	text := func(s string) []map[string]any { return []map[string]any{{"type": "text", "text": s}} }
	push("session/agent", at(1, 0), map[string]any{"systemPrompt": "old daily dispatch prompt", "tools": []string{"orchestrator_reply"}})
	push("session/title", at(1, 0), map[string]any{"title": "主会话"})
	for d := 1; d <= bfDays; d++ {
		from := seq + 1
		for i := 1; i <= 3; i++ {
			t := at(d, i*90)
			lt, _ := time.Parse(time.RFC3339Nano, t)
			stamp := lt.Local().Format("01-02 15:04")
			turn++
			push("user/message", t, map[string]any{"id": fmt.Sprintf("old-%d-%d", d, i), "role": "user", "source": map[string]any{"kind": "plugin"},
				"content": text(fmt.Sprintf("[飞书 · %s · trigger_id lark-old-%d-%d]\n第 %d 天第 %d 件事 %s：", stamp, d, i, d, i, bfTopic(d, i)) + strings.Repeat("帮我看看这份周报的数字对不对，", 40))})
			step := 1
			if i == 2 {
				push("assistant/message", t, map[string]any{"turn": turn, "step": 1, "usage": map[string]any{"inputTokens": 900, "outputTokens": 20},
					"message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "tool-call", "id": fmt.Sprintf("c-%d", d), "name": "read", "arguments": `{"file_path":"weekly.md"}`}}}})
				push("tool/result", t, map[string]any{"message": map[string]any{"role": "tool", "toolCallId": fmt.Sprintf("c-%d", d), "toolName": "read", "isError": false,
					"content": text(fmt.Sprintf("周报 %s 原文：", bfTopic(d, i)) + strings.Repeat("本周完成指标若干，", 400))}})
				step = 2
			}
			push("assistant/message", t, map[string]any{"turn": turn, "step": step, "usage": map[string]any{"inputTokens": 1000, "outputTokens": 200},
				"message": map[string]any{"role": "assistant", "content": text(fmt.Sprintf("看过了，%s 这件事", bfTopic(d, i)) + strings.Repeat("数字大体没问题，", 60))}})
			push("turn/end", t, map[string]any{"reason": map[string]any{"kind": "completed"}})
		}
		if d%10 == 0 {
			push("compaction/summary", at(d, 400), map[string]any{"compactionId": fmt.Sprintf("old-%d", d), "turn": turn, "summary": text("old summary without bounds")})
		}
		if d == bfForgotten {
			start := time.Date(days[d-1].Year(), days[d-1].Month(), days[d-1].Day(), 0, 0, 0, 0, time.Local)
			push("context/forget", at(d, 600), map[string]any{"day": days[d-1].Format(time.DateOnly), "fromSeq": from, "toSeq": seq, "at": at(d, 600),
				"start": start.UTC().Format(time.RFC3339Nano), "end": start.AddDate(0, 0, 1).UTC().Format(time.RFC3339Nano)})
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return 0, err
	}
	return b.Len(), os.WriteFile(path, b.Bytes(), 0o600)
}

// bfMasterLog is where the daily engine's main Session logs, for a bot
// directory: orchestrator-<key(cwd)> under the Index home (daily-tools
// src/core/ids.ts key: sha256 of the JSON array [cwd], 32 hex digits).
func bfMasterLog(bot string) (string, error) {
	real, err := filepath.EvalSymlinks(bot)
	if err != nil {
		return "", err
	}
	var arr bytes.Buffer
	enc := json.NewEncoder(&arr)
	enc.SetEscapeHTML(false)
	if err := enc.Encode([]string{real}); err != nil {
		return "", err
	}
	sum := sha256.Sum256(bytes.TrimSpace(arr.Bytes()))
	return filepath.Join(bot, ".alcove-index", "sessions", "orchestrator-"+hex.EncodeToString(sum[:])[:32], "events.jsonl"), nil
}

func TestBackfill(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	r := &report{t: t, title: "ADR 0010 I5：首次整理——几十天的老日志按天回填摘要和索引，整理期间照常回答", file: "backfill.md"}
	defer deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)

	dataDir := cfg.DataDir
	bot := filepath.Join(dataDir, "bot")
	if err := os.MkdirAll(bot, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath, err := bfMasterLog(bot)
	size := 0
	if err == nil {
		size, err = bfWriteLog(logPath)
	}
	r.step("升级前的数据目录：主会话日志 40 天（飞书抬头、工具调用和长结果、旧版无边界的 compaction/summary、第 12 天已忘掉），没有检查点", err,
		fmt.Sprintf("%d 字节，约 %d token（字节 ÷ 3），主会话预算 %d", size, size/3, bfBudget))
	if err != nil {
		return
	}
	if size/3 < bfBudget*2 {
		r.step("日志远超预算", fmt.Errorf("only %d tokens", size/3), "")
		return
	}

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	bm := &bfModel{memModel: memModel{reminders: map[string]string{}, bodies: map[string][]string{}, results: map[string]string{}, failed: map[string]bool{}}, delay: 400 * time.Millisecond}
	model.Respond = bm.respond

	pub, priv, _ := ed25519.GenerateKey(nil)
	view := &inboxView{items: map[string]map[string]any{}}
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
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
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+dataDir, "PRECINCT_DAILY_IDLE_AFTER=60s")
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-daily", ""); err != nil {
		t.Fatal(err)
	}
	err = installSigned(ctx, a, priv, src, work)
	if err == nil {
		err = waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second)
	}
	r.step("安装新版 daily 并握手（原地升级，bot 目录和日志留用）", err, "")
	if err != nil {
		return
	}
	page := func() string { return rec.raw(dailyPlugin + "#memory") }
	n := 0
	say := func(text, answer string) error {
		n++
		err := a.Sidecars.InboxInput(ctx, dailyPlugin, fmt.Sprintf("m-%d", n), text, time.Now())
		if err == nil {
			err = waitFor(func() bool { return view.has(answer) }, 90*time.Second)
		}
		if err == nil {
			err = bm.problem()
		}
		return err
	}
	trigger := func() string { return fmt.Sprintf("chat-m-%d", n) }
	firstRun := func() []bfCheckpoint { return bfCheckpoints(logPath) }
	progress := func() string {
		for _, s := range view.texts() {
			if strings.Contains(s, "以前的对话") {
				return s
			}
		}
		return ""
	}
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			logs := strings.Join(rec.logs, "\n")
			rec.mu.Unlock()
			t.Logf("sidecar log:\n%s\ninbox: %s\nmodel notes: %s", logs, strings.Join(view.texts(), " | "), strings.Join(bm.notes(), " | "))
		}
	}()

	// 1. The first message after the upgrade.
	err = say("你好，在吗", "收到：你好，在吗")
	done := len(firstRun())
	first := bm.last(trigger())
	head := firstSummary(first)
	switch {
	case err != nil:
	case done >= bfDays-3:
		err = fmt.Errorf("the run was already over when the answer came (%d days)", done)
	case !strings.Contains(head, "[之前对话的摘要") || !regexp.MustCompile(`以前的对话正在按天整理（已整理 \d+ / \d+ 天）`).MatchString(head):
		err = fmt.Errorf("the request does not begin with the summary and the note: %s", clip(head, 200))
	case len(first)/3 >= bfBudget:
		err = fmt.Errorf("the request is over the budget: %d tokens", len(first)/3)
	case strings.Contains(first, bfTopic(1, 1)) || strings.Contains(first, bfTopic(2, 1)):
		err = fmt.Errorf("the request still has the oldest days")
	}
	r.step("升级后第一句话立刻得到回答：请求以摘要消息开头（写明「以前的对话正在按天整理」、用 history_search 找），在预算内，不带最早几天的原文", err,
		fmt.Sprintf("回答时日志里已整理 %d 天；请求约 %d token", done, len(first)/3))
	if err != nil {
		return
	}

	// 2. The progress on the conversation view, moving.
	var seen []string
	err = waitFor(func() bool {
		p := progress()
		if p != "" && (len(seen) == 0 || seen[len(seen)-1] != p) {
			seen = append(seen, p)
		}
		return len(seen) >= 2 && strings.HasPrefix(seen[len(seen)-1], "正在整理以前的对话（第 ")
	}, 60*time.Second)
	if err == nil {
		cps := firstRun()
		m := regexp.MustCompile(`第 (\d+) / (\d+) 天`).FindStringSubmatch(seen[len(seen)-1])
		if m == nil || len(cps) == 0 || m[2] != fmt.Sprint(cps[len(cps)-1].Total) {
			err = fmt.Errorf("the view's numbers do not match the log: %q vs %d checkpoints", seen[len(seen)-1], len(cps))
		}
	}
	r.step("对话视图里有一条随进度更新的「正在整理以前的对话（第 n / N 天）」，总天数与日志里首次整理的检查点一致", err, strings.Join(seen, " → "))
	if err != nil {
		return
	}

	// 3. A message during the run.
	err = say("整理到哪了", "收到：整理到哪了")
	during := len(firstRun())
	mid := bm.last(trigger())
	switch {
	case err != nil:
	case during >= firstRunTotal(logPath):
		err = fmt.Errorf("the run was over before the second answer")
	case len(mid)/3 >= bfBudget:
		err = fmt.Errorf("the request is over the budget: %d tokens", len(mid)/3)
	case !strings.Contains(firstSummary(mid), "### "):
		err = fmt.Errorf("the summary has no day yet: %s", clip(firstSummary(mid), 200))
	}
	r.step("整理期间再说一句，照常回答；这时的摘要已有整理完的天", err, fmt.Sprintf("回答时已整理 %d / %d 天；请求约 %d token", during, firstRunTotal(logPath), len(mid)/3))
	if err != nil {
		return
	}

	// 4. The end of the run.
	err = waitFor(func() bool { return strings.HasPrefix(progress(), "以前的对话整理好了") }, 120*time.Second)
	cps := firstRun()
	if err == nil && (len(cps) == 0 || cps[len(cps)-1].Done != cps[len(cps)-1].Total || !strings.Contains(progress(), fmt.Sprintf("%d 天", cps[len(cps)-1].Total))) {
		err = fmt.Errorf("the view says done but the log has %d checkpoints", len(cps))
	}
	r.step("整理完：对话视图那一条变成「以前的对话整理好了：N 天……」，日志里每天一个首次整理的检查点、N 个", err, progress())
	if err != nil {
		return
	}
	days := bfCalendar()
	forgotten := days[bfForgotten-1].Format(time.DateOnly)
	covered := map[string]bool{}
	for _, c := range cps {
		covered[c.Day] = true
	}
	// The days the run must take, from the fixture rather than from what the
	// run wrote: the old days in calendar order from the first, the forgotten
	// one possibly left out (it has nothing to summarize), each exactly once;
	// only the latest days may be left, and those must still be verbatim in
	// the context (checked after the run, step 6).
	var expected []string
	for d := 1; d <= bfDays; d++ {
		expected = append(expected, days[d-1].Format(time.DateOnly))
	}
	err = nil
	k := 0
	for i, c := range cps {
		if k < len(expected) && expected[k] == forgotten && c.Day != forgotten {
			k++
		}
		if k >= len(expected) || c.Day != expected[k] || c.Done != i+1 {
			err = fmt.Errorf("checkpoint %d is %s (%d/%d), expected %s", i+1, c.Day, c.Done, c.Total, expected[min(k, len(expected)-1)])
			break
		}
		k++
	}
	var left []int
	for d := 1; d <= bfDays; d++ {
		if !covered[days[d-1].Format(time.DateOnly)] && d != bfForgotten {
			left = append(left, d)
		}
	}
	if err == nil && (len(left) > 4 || (len(left) > 0 && left[len(left)-1] != bfDays) || (len(left) > 0 && left[len(left)-1]-left[0] != len(left)-1)) {
		err = fmt.Errorf("days not taken are not just the latest ones: %v", left)
	}
	r.step("整理的天和旧日志对得上：从最早一天起按日历逐天、每天一个检查点、不重不漏；没整理的只有保留区里最近的几天", err,
		fmt.Sprintf("%d 个检查点；没整理的天 %v", len(cps), left))
	if err != nil {
		return
	}
	var missing []string
	err = waitFor(func() bool {
		p := page()
		missing = missing[:0]
		for d := 1; d <= bfDays; d++ {
			day := days[d-1].Format(time.DateOnly)
			if d == bfForgotten || !covered[day] {
				continue
			}
			if !strings.Contains(p, "📔 "+day) || !strings.Contains(p, bfTopic(d, 1)) {
				missing = append(missing, day)
			}
		}
		return len(missing) == 0 && !strings.Contains(p, "📔 "+forgotten)
	}, 30*time.Second)
	if err != nil {
		err = fmt.Errorf("diary days missing or without their topics: %v (forgotten shown: %v)", missing, strings.Contains(page(), "📔 "+forgotten))
	}
	r.step("记忆页的日记：每个整理过的天都有一条、写着那天聊的事；忘掉的那天没有", err, fmt.Sprintf("整理过 %d 天（含忘掉的那天）", len(cps)))
	if err != nil {
		return
	}
	leaked := bm.summaryLeak(bfTopic(bfForgotten, 1))
	if !leaked {
		for _, c := range cps {
			if strings.Contains(c.Summary, "### "+forgotten[5:]) || strings.Contains(c.Summary, bfTopic(bfForgotten, 1)) {
				leaked = true
			}
		}
	}
	err = nil
	if leaked {
		err = fmt.Errorf("the forgotten day reached the summary model or a summary")
	}
	r.step("忘掉的那天没发给写摘要的模型，也不在任何摘要里", err, "")
	if err != nil {
		return
	}

	// 5. The history index has the old days.
	err = say("找一下 "+bfTopic(3, 2)+" 那件事", "找到了：")
	found := oldHits(bm.result(trigger()), bfTopic(3, 2))
	if err == nil && len(found) == 0 {
		err = fmt.Errorf("history_search did not find the old words: %s", bm.result(trigger()))
	}
	r.step("问 37 天前说过的「"+bfTopic(3, 2)+"」：history_search 在往事索引里找到那天的原话（带 ref）", err, clip(strings.Join(found, " | "), 200))
	if err != nil {
		return
	}
	err = say("找一下 "+bfTopic(bfForgotten, 2)+" 那件事", "没找到")
	gone := bm.result(trigger())
	if err == nil && (!bm.searched(trigger()) || len(oldHits(gone, bfTopic(bfForgotten, 2))) > 0) {
		err = fmt.Errorf("the forgotten day is in the index: %s", gone)
	}
	r.step("问忘掉的那天说过的话：history_search 只找到这句提问本身，找不到那天的原话", err, clip(gone, 160))
	if err != nil {
		return
	}

	// 6. After the run: the context is within the budget.
	err = say("整理完了吗", "收到：整理完了吗")
	last := bm.last(trigger())
	switch {
	case err != nil:
	case len(last)/3 >= bfBudget:
		err = fmt.Errorf("the request is over the budget: %d tokens", len(last)/3)
	case !strings.Contains(firstSummary(last), "[之前对话的摘要") || strings.Contains(firstSummary(last), "以前的对话正在按天整理") || strings.Contains(firstSummary(last), "## 还在整理"):
		err = fmt.Errorf("the request does not begin with the finished summary: %s", clip(firstSummary(last), 200))
	case !strings.Contains(firstSummary(last), cps[len(cps)-1].Summary):
		err = fmt.Errorf("the summary message is not the run's last summary: %s", clip(firstSummary(last), 200))
	}
	if err == nil {
		for _, d := range left {
			if !strings.Contains(last, bfTopic(d, 3)) {
				err = fmt.Errorf("day %d was neither summarized nor kept verbatim", d)
				break
			}
		}
	}
	r.step("整理完后再说一句：请求以最后一天整理完的摘要开头（没有整理中的说明），没整理的最近几天原文还在，整个请求在预算内", err,
		fmt.Sprintf("请求约 %d token（预算 %d）；原文留着的天 %v", len(last)/3, bfBudget, left))
}

// oldHits are the history_search hits with word that are not the question
// asking for it, each as `ref: text`.
func oldHits(result, word string) []string {
	var r struct {
		Hits []struct{ Ref, Text string } `json:"hits"`
	}
	json.Unmarshal([]byte(result), &r)
	var out []string
	for _, h := range r.Hits {
		if strings.Contains(h.Text, word) && !strings.Contains(h.Text, "找一下") {
			out = append(out, h.Ref+": "+h.Text)
		}
	}
	return out
}

type bfCheckpoint struct {
	Day         string
	Done, Total int
	Summary     string
}

// bfCheckpoints are the main Session's first-run checkpoints, in order.
func bfCheckpoints(path string) []bfCheckpoint {
	raw, _ := os.ReadFile(path)
	var out []bfCheckpoint
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, `"context/checkpoint"`) || !strings.Contains(line, `"first-run"`) {
			continue
		}
		var ev struct {
			Data struct {
				Summary  string `json:"summary"`
				Backfill struct {
					Day   string `json:"day"`
					Done  int    `json:"done"`
					Total int    `json:"total"`
				} `json:"backfill"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil {
			out = append(out, bfCheckpoint{Day: ev.Data.Backfill.Day, Done: ev.Data.Backfill.Done, Total: ev.Data.Backfill.Total, Summary: ev.Data.Summary})
		}
	}
	return out
}

// firstRunTotal is the number of days the first run takes, from its first
// compaction/start.
func firstRunTotal(path string) int {
	raw, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, `"compaction/start"`) || !strings.Contains(line, `"first-run"`) {
			continue
		}
		var ev struct {
			Data struct {
				Backfill struct{ Total int } `json:"backfill"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil {
			return ev.Data.Backfill.Total
		}
	}
	return 0
}

// firstSummary is the text of the first user message of a request: the
// summary message when the context was compacted.
func firstSummary(body string) string {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal([]byte(body), &req) != nil {
		return ""
	}
	for _, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		for _, b := range messageBlocks(m.Content) {
			if b.Type == "text" {
				return b.Text
			}
		}
	}
	return ""
}

// bfModel is TestMemory's scripted main Session, plus the summary model of
// the first run: it writes each day's summary the way a model would (the day
// in full, the days before one line each), after delay, and keeps every
// summary request's input. A search for 「找一下 X」 calls history_search.
type bfModel struct {
	memModel
	delay    time.Duration
	smu      sync.Mutex
	inputs   []string
	lastBody map[string]string
}

var (
	bfDayRe     = regexp.MustCompile(`这一段是 (\d{4}-\d{2}-\d{2})`)
	bfTopicRe   = regexp.MustCompile(`TOPIC-[\w-]+`)
	bfHeadingRe = regexp.MustCompile(`^### (\d{2}-\d{2})`)
)

func (m *bfModel) summaryLeak(word string) bool {
	m.smu.Lock()
	defer m.smu.Unlock()
	for _, in := range m.inputs {
		if strings.Contains(in, word) {
			return true
		}
	}
	return false
}

func (m *bfModel) last(id string) string {
	m.smu.Lock()
	defer m.smu.Unlock()
	return m.lastBody[id]
}

func (m *bfModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		System json.RawMessage   `json:"system"`
		Tools  []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(body, &req) != nil {
		return nil, "好"
	}
	var system, user string
	for _, b := range messageBlocks(req.System) {
		system += b.Text
	}
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			if b.Type == "text" && (msg.Role == "system" || msg.Role == "developer") {
				system += b.Text
			} else if b.Type == "text" && msg.Role == "user" && user == "" {
				user = b.Text
			}
		}
	}
	if len(req.Tools) == 0 && strings.Contains(system, "滚动摘要") {
		m.smu.Lock()
		m.inputs = append(m.inputs, user)
		m.smu.Unlock()
		time.Sleep(m.delay)
		return nil, bfSummary(system, user)
	}
	// The trigger of this request, as memModel tells it.
	call, text := m.memModel.respond(body)
	var cur dailyCandidate
	for _, msg := range req.Messages {
		if msg.Role != "user" {
			continue
		}
		for _, b := range messageBlocks(msg.Content) {
			if c, ok := candidateCard(b.Text); ok && b.Type == "text" {
				cur = c
			}
		}
	}
	if cur.Kind != "conversation" {
		return call, text
	}
	m.smu.Lock()
	if m.lastBody == nil {
		m.lastBody = map[string]string{}
	}
	m.lastBody[cur.TriggerID] = string(body)
	m.smu.Unlock()
	if q, ok := strings.CutPrefix(cur.Text, "找一下 "); ok {
		word := strings.Fields(q)[0]
		m.mu.Lock()
		result := m.results[cur.TriggerID]
		m.mu.Unlock()
		if result == "" {
			return &fakemodel.ToolCall{Name: "history_search", Input: map[string]any{"query": word, "since": time.Now().AddDate(0, 0, -60).Format(time.DateOnly)}}, ""
		}
		var r struct {
			Hits []struct{ Text string } `json:"hits"`
		}
		json.Unmarshal([]byte(result), &r)
		for _, h := range r.Hits {
			if strings.Contains(h.Text, word) && !strings.Contains(h.Text, "找一下") {
				return nil, "找到了：" + clip(h.Text, 80)
			}
		}
		return nil, "没找到 " + word
	}
	return call, text
}

// bfSummary writes the first-run summary for the day named in the system
// prompt: that day's section with its topics, then the earlier days of the
// previous summary, one line each.
func bfSummary(system, request string) string {
	m := bfDayRe.FindStringSubmatch(system)
	if m == nil {
		return "## 在办\n- 无\n## 已定\n- 无\n## 经过\n### " + time.Now().Format("01-02") + "\n- 聊了几句\n## 去哪找原文\n- history_search"
	}
	md := m[1][5:]
	previous := ""
	if i := strings.Index(request, "上一份摘要：\n\n"); i >= 0 {
		previous = request[i+len("上一份摘要：\n\n"):]
		if j := strings.Index(previous, "\n\n---\n\n"); j >= 0 {
			previous = previous[:j]
		}
	}
	type older struct{ md, line string }
	var olds []older
	inDay := false
	for _, line := range strings.Split(previous, "\n") {
		if h := bfHeadingRe.FindStringSubmatch(line); h != nil {
			olds = append(olds, older{md: h[1]})
			inDay = true
			continue
		}
		if strings.HasPrefix(line, "## ") {
			inDay = false
		} else if inDay && strings.HasPrefix(line, "- ") && olds[len(olds)-1].line == "" {
			olds[len(olds)-1].line = line
		}
	}
	part := request
	if i := strings.LastIndex(request, "需要并进摘要的对话"); i >= 0 {
		part = request[i:]
	}
	var topics []string
	seen := map[string]bool{}
	for _, w := range bfTopicRe.FindAllString(part, -1) {
		if !seen[w] {
			seen[w] = true
			topics = append(topics, w)
		}
	}
	out := []string{"## 在办", "- 无", "## 已定", "- " + md + " 定下的事", "## 经过", "### " + md, "- 聊了 " + strings.Join(topics, "、")}
	kept := 0
	for _, o := range olds {
		if o.md == md || kept >= 29 {
			continue
		}
		kept++
		line := o.line
		if line == "" {
			line = "- 无"
		}
		out = append(out, "### "+o.md, line)
	}
	return strings.Join(append(out, "## 去哪找原文", "- history_search"), "\n")
}

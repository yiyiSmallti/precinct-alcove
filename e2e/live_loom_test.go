//go:build darwin && e2e && live

// Loom with a real model: the app, the daily plugin and Index as in the
// other tests, the model behind LIVE_MODEL_URL (LIVE_MODEL, LIVE_MODEL_KEY).
// The owner has three skills of their own (several files each); a bot made
// from them came out the way 阿桂 did on 12-16 (a name, its skills reduced
// to SKILL.md). The owner tells Loom to redo it, answers its questions and
// confirms each spec. Ways this can fail:
//  1. Loom goes round and round (reading, compacting) instead of asking or
//     writing a spec; or it stops with the spin notice.
//  2. The redone bot.json leaves the triggers, tools, hands or signature
//     unset, or carries a field Alcove does not know.
//  3. A skill in the draft lacks a file its source has.
//  4. The trial does not pass, or the add-contact page is not reached.
//
// Writes $LIVE_OUT/live-loom.md and copies Loom's session events beside it.
// Not run in CI: it needs a model, and Loom's brain reads this computer's
// home folder as the owner's.
package e2e

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestLiveLoomRedo(t *testing.T) {
	out, url := os.Getenv("LIVE_OUT"), os.Getenv("LIVE_MODEL_URL")
	if out == "" || url == "" {
		t.Skip("set LIVE_OUT and LIVE_MODEL_URL (an OpenAI-compatible endpoint, e.g. a local Magpie gateway)")
	}
	model := os.Getenv("LIVE_MODEL")
	if model == "" {
		model = "auto/deepseek-v4.1-flash"
	}
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		t.Helper()
		must(os.MkdirAll(filepath.Dir(p), 0o755))
		must(os.WriteFile(p, []byte(s), 0o644))
	}
	var log []string
	note := func(format string, args ...any) {
		line := fmt.Sprintf("%s  ", time.Now().Format("15:04:05")) + fmt.Sprintf(format, args...)
		log = append(log, line)
		t.Log(line)
	}

	// The owner's Codex skills.
	t.Setenv("CODEX_HOME", filepath.Join(work, "codex"))
	skills := filepath.Join(work, "codex", "skills")
	owner := map[string]map[string]string{
		"weekly-report": {
			"SKILL.md":               "---\nname: weekly-report\ndescription: 把一周的待办和纪要整理成周报\n---\n\n# 周报\n\n照 [周报模板](templates/weekly.md) 写，措辞按 [写法](references/style.md)。数字用 `scripts/count.sh` 统计。\n",
			"references/style.md":    "# 写法\n\n- 先结论后过程。\n- 每条一句话。\n",
			"templates/weekly.md":    "# 第 N 周周报\n\n## 完成\n\n## 进行中\n\n## 下周\n",
			"scripts/count.sh":       "#!/bin/sh\ngrep -c '^- ' \"$1\"\n",
			"references/examples.md": "# 往期周报\n\n- 第 49 周：上线登录页。\n",
		},
		"meeting-minutes": {
			"SKILL.md":               "---\nname: meeting-minutes\ndescription: 会议纪要整理\n---\n\n# 会议纪要\n\n按 [格式](references/format.md) 整理，决议和待办单列。\n",
			"references/format.md":   "# 格式\n\n时间、参会人、决议、待办（负责人、期限）。\n",
			"templates/minutes.md":   "# 会议纪要\n\n## 决议\n\n## 待办\n",
			"references/glossary.md": "# 术语\n\n- OKR：目标与关键结果。\n",
		},
		"okr-review": {
			"SKILL.md":              "---\nname: okr-review\ndescription: OKR 进度复盘\n---\n\n# OKR 复盘\n\n按 [打分规则](references/scoring.md) 给每个 KR 打分。\n",
			"references/scoring.md": "# 打分\n\n0–1 分，0.7 算达成。\n",
			"templates/review.md":   "# OKR 复盘\n\n| KR | 分数 | 说明 |\n",
		},
	}
	for name, files := range owner {
		for rel, body := range files {
			write(filepath.Join(skills, name, filepath.FromSlash(rel)), body)
		}
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	cfg := testHost(t, work)
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = rec
	cfg.Inbox = (&inboxView{items: map[string]map[string]any{}}).post
	cfg.Secrets = &memSecrets{m: map[string][]byte{}}
	cfg.MeshListenAddr = "-"
	cfg.BotRetry = time.Second
	cfg.TrialWait, cfg.TrialQuiet = 180*time.Second, 10*time.Second
	cfg.ScratchDir = filepath.Join(work, "scratch")
	a := testApp(t, work, cfg)
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir)
	must(a.Start(ctx))
	defer a.Close()
	home := a.Identity.ID

	cred, err := a.Creds.AddCustom("live", url, "openai-completions", os.Getenv("LIVE_MODEL_KEY"), model)
	must(err)
	st, err := a.Settings()
	must(err)
	st.DefaultCredential = cred.ID
	must(a.SaveSettings(st))

	// Made the way 阿桂 came out on 12-16: a name, and its skills' SKILL.md
	// only.
	b, err := a.Bots.Put(bots.Def{ID: "weekly", Name: "周报助手", Version: 1, Source: bots.SourceSelf, Home: home},
		"你是周报助手，帮主人写周报。")
	must(err)
	for name, files := range owner {
		write(filepath.Join(b.Dir, "skills", name, "SKILL.md"), files["SKILL.md"])
	}
	must(installSigned(ctx, a, priv, src, work))
	must(waitFor(func() bool { s, ok := a.Sidecars.Status(dailyPlugin); return ok && s.State == sidecar.Running }, 60*time.Second))
	must(waitFor(a.Sidecars.HasBotsBrain, 20*time.Second))

	conv := func() []bots.Message {
		c, _ := a.BotConversation(home, "maker")
		return c.Messages
	}
	say := func(text string) {
		note("主人 → Loom：%s", text)
		_, err := a.SendToBot(ctx, "", "maker", text)
		must(err)
	}

	start := time.Now()
	say("重新做一下周报助手 很多东西你都没配置好")
	seen, asks, specs := 0, 0, 0
	var firstAsk, firstSpec time.Duration
	answers := []string{
		fmt.Sprintf("周报助手每周五下午 5 点（Asia/Shanghai）把我这周的待办和会议纪要整理成周报，发在我们的对话里；对话里也能随时叫它。签名写「每周五把待办和纪要整理成周报」。"+
			"技能只用我放在 %s 下面的 weekly-report、meeting-minutes、okr-review 这三个，原版整个带上，一个文件都别少；别的技能一个都不要。", skills),
		"其他的你按写周报的习惯定，写规格书给我看。",
	}
	deadline := time.Now().Add(35 * time.Minute)
	lastActivity := time.Now()
	nudged := false
	stage := ""
	for time.Now().Before(deadline) {
		msgs := conv()
		for _, m := range msgs[min(seen, len(msgs)):] {
			if m.From != "bot" {
				continue
			}
			lastActivity = time.Now()
			text := m.Text
			note("Loom（%s）：%s", m.Kind, clip(strings.ReplaceAll(text, "\n", " ⏎ "), 600))
			switch {
			case strings.Contains(text, "规格书：「"):
				specs++
				if firstSpec == 0 {
					firstSpec = time.Since(start)
				}
				// Each spec revision wants its own 按这个做.
				if specs <= 4 {
					say(bots.ConfirmWords)
				}
			case m.Kind == "question":
				asks++
				if firstAsk == 0 {
					firstAsk = time.Since(start)
				}
				if asks <= len(answers) {
					say(answers[asks-1])
				} else {
					say("你定吧，按我前面说的写规格书。")
				}
			}
		}
		seen = len(msgs)
		if s, err := a.Workshop.State("weekly"); err == nil {
			tag := s.Stage
			if s.Check != nil {
				tag += fmt.Sprintf("（检查通过=%v，%d 个错误）", s.Check.OK, len(s.Check.Errors))
			}
			if tag != stage {
				stage = tag
				note("草稿阶段：%s", tag)
			}
			// A failed trial round is Loom's to fix and run again.
			if s.Stage == bots.StageProposed {
				break
			}
		}
		if !nudged && time.Since(lastActivity) > 8*time.Minute && specs == 0 && asks == 0 {
			nudged = true
			note("8 分钟没有提问也没有规格书")
		}
		time.Sleep(3 * time.Second)
	}

	// Loom's session events.
	var events []string
	filepath.WalkDir(work, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && e.Name() == "events.jsonl" {
			if raw, _ := os.ReadFile(p); strings.Contains(string(raw), "专门帮主人做新的 bot") {
				events = append(events, p)
			}
		}
		return nil
	})
	type turnStat struct {
		turn, calls, compactions int
		end                      string
		tools                    map[string]int
	}
	var turns []*turnStat
	var cur *turnStat
	for _, p := range events {
		f, _ := os.Open(p)
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
		for sc.Scan() {
			var e struct {
				Type string          `json:"type"`
				Data json.RawMessage `json:"data"`
			}
			if json.Unmarshal(sc.Bytes(), &e) != nil {
				continue
			}
			switch e.Type {
			case "user/message":
				if cur == nil {
					cur = &turnStat{turn: len(turns) + 1, tools: map[string]int{}}
					turns = append(turns, cur)
				}
			case "tool/call":
				var d struct{ Name, Arguments string }
				json.Unmarshal(e.Data, &d)
				if cur != nil {
					cur.calls++
					key := d.Name
					if d.Name == "bot_make" {
						var op struct{ Op string }
						json.Unmarshal([]byte(d.Arguments), &op)
						key += ":" + op.Op
					}
					cur.tools[key]++
				}
			case "compaction/start":
				if cur != nil {
					cur.compactions++
				}
			case "turn/end":
				if cur != nil {
					cur.end = clip(string(e.Data), 200)
					cur = nil
				}
			}
		}
		f.Close()
		os.MkdirAll(out, 0o755)
		raw, _ := os.ReadFile(p)
		os.WriteFile(filepath.Join(out, "loom-live-events.jsonl"), raw, 0o644)
	}

	var rep strings.Builder
	fmt.Fprintf(&rep, "# Loom 真实模型重做 bot：周报助手（%s）\n\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(&rep, "模型 %s；Alcove、Index、daily 都是这次的构建；数据目录在临时目录（隔离，不碰主人的 Alcove）。\n\n", model)
	fmt.Fprintf(&rep, "- 第一次提问：%v；第一份规格书：%v；提问 %d 次，规格书 %d 份\n", firstAsk.Round(time.Second), firstSpec.Round(time.Second), asks, specs)
	fmt.Fprintf(&rep, "\n## 每个回合\n\n| 回合 | 工具调用 | 压缩 | 用了哪些 | 结束 |\n| --- | --- | --- | --- | --- |\n")
	for _, ts := range turns {
		var keys []string
		for k, n := range ts.tools {
			keys = append(keys, fmt.Sprintf("%s×%d", k, n))
		}
		sort.Strings(keys)
		fmt.Fprintf(&rep, "| %d | %d | %d | %s | `%s` |\n", ts.turn, ts.calls, ts.compactions, strings.Join(keys, " "), strings.ReplaceAll(ts.end, "|", "/"))
	}
	fmt.Fprintf(&rep, "\n## 草稿的技能和来源比对\n\n")
	draft := a.Workshop.Dir("weekly")
	for _, name := range []string{"meeting-minutes", "okr-review", "weekly-report"} {
		missing, total := bots.MissingFromSource(filepath.Join(skills, name), filepath.Join(draft, "skills", name))
		fmt.Fprintf(&rep, "- %s：来源 %d 个文件，草稿缺 %d 个 %v\n", name, total, len(missing), missing)
	}
	if s, err := a.Workshop.State("weekly"); err == nil {
		check, _ := json.MarshalIndent(s.Check, "", "  ")
		fmt.Fprintf(&rep, "\n草稿阶段：%s\n\n检查：\n\n```json\n%s\n```\n", s.Stage, check)
	}
	bj, _ := os.ReadFile(filepath.Join(draft, "bot.json"))
	fmt.Fprintf(&rep, "\n## 草稿 bot.json\n\n```json\n%s\n```\n", bj)
	fmt.Fprintf(&rep, "\n## 对话\n\n```\n%s\n```\n", strings.Join(log, "\n"))
	os.MkdirAll(out, 0o755)
	must(os.WriteFile(filepath.Join(out, "live-loom.md"), []byte(rep.String()), 0o644))

	// 1.
	first := firstAsk
	if first == 0 || firstSpec != 0 && firstSpec < first {
		first = firstSpec
	}
	if first == 0 || first > 10*time.Minute {
		t.Errorf("no question or spec in 10 minutes (ask %v, spec %v)", firstAsk, firstSpec)
	}
	for _, ts := range turns {
		if ts.compactions >= 3 || strings.Contains(ts.end, "原地打转") {
			t.Errorf("turn %d: %d compactions, end %s", ts.turn, ts.compactions, ts.end)
		}
	}
	// 2.
	var d bots.Def
	if err := json.Unmarshal(bj, &d); err != nil || d.Signature == "" || len(d.Triggers) == 0 || len(d.Tools) == 0 {
		t.Errorf("bot.json: %v %s", err, bj)
	}
	if unknown := bots.UnknownFields(bj); len(unknown) > 0 {
		t.Errorf("bot.json has %v", unknown)
	}
	// 3.
	for name := range owner {
		if missing, _ := bots.MissingFromSource(filepath.Join(skills, name), filepath.Join(draft, "skills", name)); len(missing) > 0 {
			t.Errorf("skills/%s lacks %v", name, missing)
		}
	}
	// 4.
	if s, err := a.Workshop.State("weekly"); err != nil || s.Stage != bots.StageProposed {
		t.Errorf("draft %s, %v", s.Stage, err)
	}
}
